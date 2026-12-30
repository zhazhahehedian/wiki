package mcpprobe

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
)

const endpoint = "http://127.0.0.1:8080/mcp"

type loopbackTransport struct {
	ctx  context.Context
	base http.RoundTripper
}

func loopback(ctx context.Context, base http.RoundTripper) mcp.Transport {
	return &mcp.StreamableClientTransport{
		Endpoint: endpoint, MaxRetries: -1, MaxEventSize: maxOutput, DisableStandaloneSSE: true,
		HTTPClient: &http.Client{
			Transport: loopbackTransport{ctx, base}, Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

type boundedBody struct {
	io.Reader
	close func() error
}

func (b boundedBody) Close() error { return b.close() }

func (t loopbackTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.String() != endpoint || (req.Host != "" && req.Host != req.URL.Host) || t.ctx.Err() != nil {
		return nil, errProbe
	}
	// Session cleanup in the SDK may use a detached context. Keep those
	// requests and response body reads within the original deadline too.
	ctx, cancel := context.WithCancel(req.Context())
	stop := context.AfterFunc(t.ctx, cancel)
	release := func() { stop(); cancel() }
	resp, err := t.base.RoundTrip(req.Clone(ctx))
	if err != nil {
		release()
		return nil, errProbe
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || resp.ContentLength > maxOutput {
		release()
		resp.Body.Close()
		return nil, errProbe
	}
	body := resp.Body
	resp.Body = boundedBody{io.LimitReader(body, maxOutput), func() error { release(); return body.Close() }}
	return resp, nil
}

func command(root, runtime, entrypoint string) (*exec.Cmd, error) {
	if !mcpnode.ValidEntry(runtime, entrypoint) {
		return nil, errProbe
	}
	// /app is mounted read-only. Reject symlinks at every component.
	path := filepath.Join(root, filepath.FromSlash(entrypoint))
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path || !filepath.IsAbs(path) {
		return nil, errProbe
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errProbe
	}
	var cmd *exec.Cmd
	switch runtime {
	case "binary":
		cmd = exec.Command(path)
	case "python", "node":
		bin := "node"
		if runtime == "python" {
			bin = "python3"
		}
		for _, dir := range []string{"/usr/local/bin", "/usr/bin"} {
			exe := filepath.Join(dir, bin)
			if _, err := os.Stat(exe); err == nil {
				cmd = exec.Command(exe, path)
				break
			}
		}
	}
	if cmd == nil {
		return nil, errProbe
	}
	cmd.Dir = root
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/tmp", "LANG=C.UTF-8", "PYTHONDONTWRITEBYTECODE=1", "PYTHONUNBUFFERED=1"}
	// Stderr is intentionally left nil (the null device).
	return cmd, nil
}

func runStdio(ctx context.Context, root, runtime, entrypoint string, req request) ([]byte, error) {
	cmd, err := command(root, runtime, entrypoint)
	if err != nil {
		return nil, errProbe
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, errProbe
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errProbe
	}
	defer stdout.Close()
	kill := isolateProcess(cmd)
	if ctx.Err() != nil || cmd.Start() != nil {
		return nil, errProbe
	}
	// A server can ignore EOF or hold pipes open via a descendant. Own
	// shutdown explicitly so no SDK grace period extends the hard deadline.
	closeChild := sync.OnceFunc(func() {
		kill()
		stdin.Close()
		stdout.Close()
	})
	stop := context.AfterFunc(ctx, closeChild)
	defer func() { stop(); closeChild(); cmd.Wait() }()
	return exchange(ctx, &mcp.IOTransport{
		Reader: boundedBody{io.LimitReader(stdout, 2*maxOutput), stdout.Close},
		Writer: stdin, MaxLineLength: maxOutput,
	}, req)
}
