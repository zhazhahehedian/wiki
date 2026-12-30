package mcpprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
)

func TestWarehouseStdio(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "warehouse")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "./testdata/warehouse")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if err := build.Run(); err != nil {
		t.Fatal(err)
	}
	call := func(input string, wantErr bool) []byte {
		t.Helper()
		var out bytes.Buffer
		err := run(t.Context(), root, "stdio", "binary", "warehouse", strings.NewReader(input), &out)
		if (err != nil) != wantErr || (wantErr && out.Len() != 0) {
			t.Fatalf("unexpected probe result: error=%v, output bytes=%d", err, out.Len())
		}
		return out.Bytes()
	}
	checkWarehouse(t, call)
}

func TestExampleRuntimes(t *testing.T) {
	for _, tc := range []struct{ runtime, interpreter, script string }{
		{"python", "python3", "server.py"}, {"node", "node", "server.cjs"},
	} {
		t.Run(tc.runtime, func(t *testing.T) {
			root, err := filepath.Abs(filepath.Join("..", "..", "..", "deploy", "mcp-runner", "examples", tc.runtime))
			if err != nil {
				t.Fatal(err)
			}
			entry := filepath.Join(root, tc.script)
			if _, err := os.Stat(entry); os.IsNotExist(err) {
				t.Skip("deployment examples not in backend build context")
			}
			if _, err := command(root, tc.runtime, tc.script); err == nil {
				checkWarehouse(t, func(input string, wantErr bool) []byte {
					var out bytes.Buffer
					err := run(t.Context(), root, "stdio", tc.runtime, tc.script, strings.NewReader(input), &out)
					if (err != nil) != wantErr || (wantErr && out.Len() != 0) {
						t.Fatalf("stdio result: %v", err)
					}
					return out.Bytes()
				})
				return
			}
			// Local SDK smoke checks may have a user-installed interpreter.
			// The production probe deliberately never searches the user's PATH.
			exe, err := exec.LookPath(tc.interpreter)
			if err != nil {
				t.Skip("interpreter not installed")
			}
			checkWarehouse(t, func(input string, wantErr bool) []byte {
				ctx, cancel := context.WithTimeout(t.Context(), timeout)
				defer cancel()
				req, err := readRequest(strings.NewReader(input))
				if err != nil {
					t.Fatal(err)
				}
				cmd := exec.CommandContext(ctx, exe, entry)
				cmd.Env = []string{"LANG=C.UTF-8", "PYTHONDONTWRITEBYTECODE=1"}
				data, err := exchange(ctx, &mcp.CommandTransport{Command: cmd, MaxLineLength: maxOutput}, req)
				if (err != nil) != wantErr || (wantErr && len(data) != 0) {
					t.Fatalf("SDK result: %v", err)
				}
				return data
			})
		})
	}
}

func TestStalledStdioIsReaped(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux container check")
	}
	root := t.TempDir()
	script := `import os, time, sys
with open("pid","w") as file:
    file.write(str(os.getpid()))
print("private failure",file=sys.stderr)
time.sleep(30)
`
	if err := os.WriteFile(filepath.Join(root, "server.py"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := command(root, "python", "server.py"); err != nil {
		t.Skip("system python3 unavailable")
	}
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := run(ctx, root, "stdio", "python", "server.py", strings.NewReader("{}"), &out)
	if !errors.Is(err, context.DeadlineExceeded) || out.Len() != 0 || time.Since(start) > 2*time.Second {
		t.Fatal("deadline or output isolation failed", err)
	}
	pid, err := os.ReadFile(filepath.Join(root, "pid"))
	if err != nil || len(pid) == 0 {
		t.Fatal("fixture did not start", err)
	}
	if _, err := os.Stat(filepath.Join("/proc", string(pid))); !os.IsNotExist(err) {
		t.Fatal("stdio child not reaped")
	}
}

func checkWarehouse(t *testing.T, call func(input string, wantErr bool) []byte) {
	t.Helper()
	var result mcpnode.Result
	if json.Unmarshal(call("{}", false), &result) != nil || len(result.Tools) != 2 {
		t.Fatal("wrong tool list")
	}
	var schema any
	if err := json.Unmarshal([]byte(`{"type":"object","properties":{"sku":{"type":"string","enum":["A","B"]}},"required":["sku"],"additionalProperties":false}`), &schema); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"location", "stock"} {
		def := result.Tools[i]
		var got any
		if def.Name != name || json.Unmarshal(def.InputSchema, &got) != nil || !reflect.DeepEqual(got, schema) {
			t.Fatal("warehouse contract changed", name)
		}
	}
	if string(call(`{"name":"stock","arguments":{"sku":"A"}}`, false)) != `{"text":"库存 16"}` ||
		string(call(`{"arguments":{"sku":"B"},"name":"location"}`, false)) != `{"text":"库位 B-02"}` {
		t.Fatal("incorrect warehouse result")
	}
	call(`{"name":"stock","arguments":{"sku":"C"}}`, true)
	call(`{"name":"missing","arguments":{}}`, true)
}

func TestRunInputAndCommand(t *testing.T) {
	for _, input := range []string{"", "null", "[]", "{}{}", `{"name":"x"}`, `{"name":"x","arguments":null}`,
		`{"arguments":{}}`, `{"name":"x","name":"y","arguments":{}}`, `{"name":"x","arguments":[]}`,
		`{"URL":"http://example.test"}`, `{"name":"bad name","arguments":{}}`, strings.Repeat(" ", maxInput) + "{}"} {
		if _, err := readRequest(strings.NewReader(input)); err == nil {
			t.Error("invalid input accepted")
		}
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "server"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("server", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"", ".", "./server", "x/../server", "../server", "/server", "link", "server\\file"} {
		if _, err := command(root, "binary", entry); err == nil {
			t.Error("unsafe path accepted", entry)
		}
	}
	if _, err := command(root, "sh", "server"); err == nil {
		t.Fatal("unexpected runtime")
	}
	t.Setenv("SECRET_FIXTURE", "hidden")
	cmd, err := command(root, "binary", "server")
	if err != nil || strings.Contains(strings.Join(cmd.Env, " "), "SECRET_FIXTURE") || len(cmd.Args) != 1 || cmd.Args[0] != filepath.Join(root, "server") {
		t.Fatal("untrusted environment or command")
	}
	r, w := io.Pipe()
	defer w.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := Run(ctx, "stdio", "binary", "server", r, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("blocked stdin outlived deadline", err)
	}
}

// Dial a private test listener while retaining the exact production URL and
// Host. No machine-wide port reservation or external DNS lookup is involved.
func localHTTP(t *testing.T, h http.Handler) http.RoundTripper {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "127.0.0.1:8080" {
			t.Error("unexpected dial destination")
			return nil, errProbe
		}
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
}

func TestStreamableHTTP(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, &mcp.ServerOptions{PageSize: 1})
	for _, name := range []string{"stock", "bad", "secret"} {
		server.AddTool(&mcp.Tool{Name: name, Description: "untrusted description", InputSchema: map[string]any{"type": "object"}},
			func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				text := "Bearer private-fixture"
				if name == "stock" && string(req.Params.Arguments) == `{"sku":9007199254740993}` {
					text = "not rounded"
				}
				return &mcp.CallToolResult{IsError: name == "bad", Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
			})
	}
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	base := localHTTP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/mcp" || r.Host != "127.0.0.1:8080" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected HTTP target or credential")
		}
		h.ServeHTTP(w, r)
	}))
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	data, err := exchange(ctx, loopback(ctx, base), request{})
	var res mcpnode.Result
	if err != nil || json.Unmarshal(data, &res) != nil || len(res.Tools) != 3 || bytes.Contains(data, []byte("description")) {
		t.Fatal("wrong paginated list", err)
	}
	for _, name := range []string{"stock", "bad", "secret"} {
		b, err := exchange(ctx, loopback(ctx, base), request{name: name, arguments: json.RawMessage(`{"sku":9007199254740993}`)})
		if name == "stock" {
			if err != nil || string(b) != `{"text":"not rounded"}` {
				t.Error("argument precision lost", err)
			}
		} else if err != errProbe || len(b) != 0 {
			t.Error("unsafe tool response exposed")
		}
	}
}

func TestRejectUntrustedHTTP(t *testing.T) {
	for _, mode := range []string{"redirect", "large", "raw", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			base := localHTTP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/mcp" {
					t.Error("followed redirect")
				}
				io.Copy(io.Discard, r.Body)
				switch mode {
				case "redirect":
					http.Redirect(w, r, "/secret", http.StatusTemporaryRedirect)
				case "large":
					w.Header().Set("Content-Length", fmt.Sprint(maxOutput+1))
				case "raw":
					http.Error(w, "private error body", http.StatusInternalServerError)
				case "timeout":
					<-r.Context().Done()
				}
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
			defer cancel()
			data, err := exchange(ctx, loopback(ctx, base), request{})
			if len(data) != 0 || err != errProbe {
				t.Fatal("invalid response exposed")
			}
		})
	}
}

func TestLimits(t *testing.T) {
	for _, value := range []string{"token=fixture", "client_secret: fixture", "Bearer fixture", "sk-0123456789abcdef"} {
		got, err := textResult(&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: value}}})
		if len(got) != 0 || err != errProbe {
			t.Fatal("credential-looking output escaped")
		}
	}
	if got, err := textResult(&mcp.CallToolResult{StructuredContent: map[string]any{"password": "fixture"}}); len(got) != 0 || err != errProbe {
		t.Fatal("credential-looking structured output escaped")
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	for i := range maxTools + 1 {
		server.AddTool(&mcp.Tool{Name: fmt.Sprint("tool", i), InputSchema: map[string]any{"type": "object"}},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return nil, errProbe })
	}
	base := localHTTP(t, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	if data, err := exchange(ctx, loopback(ctx, base), request{}); err != errProbe || len(data) != 0 {
		t.Error("oversized catalog accepted")
	}
	data, err := textResult(&mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Repeat("料", 5000)}}})
	var result struct{ Text string }
	if err != nil || json.Unmarshal(data, &result) != nil || utf8.RuneCountInString(result.Text) != 4000 || !strings.HasSuffix(result.Text, "…") {
		t.Fatal("incorrect response limit")
	}
}
