package mcprunner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zenith-wang/it-wiki/backend/internal/mcpdocker"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
)

const runnerToken = "fixture-only-token-for-local-testing"

func runnerSpec() mcpnode.Spec {
	return mcpnode.Spec{ID: "6f661854-63f1-4194-b346-8c91cc2131a8", SHA256: strings.Repeat("d", 64),
		Runtime: "python", Entrypoint: "src/main.py", Transport: "stdio", Revision: 1}
}

type stubEngine struct {
	mu    sync.Mutex
	ops   []string
	probe func(context.Context, mcpdocker.Spec, []byte) ([]byte, error)
	disk  *mcpdocker.Engine
}

// Exercise the real persistent revision checks, while faking every operation
// that would talk to a Docker daemon.
func (e *stubEngine) Fence(ctx context.Context, id string, revision int64, action string) error {
	return e.disk.Fence(ctx, id, revision, action)
}

func testDisk(t *testing.T, dir string) *mcpdocker.Engine {
	t.Helper()
	probe := filepath.Join(dir, "probe")
	if os.WriteFile(probe, []byte("fixture"), 0755) != nil || os.Chmod(probe, 0755) != nil {
		t.Fatal("unable to initialize probe fixture")
	}
	disk, err := mcpdocker.New(mcpdocker.Config{Root: filepath.Join(dir, "state"), ProbePath: probe, PythonImage: "local/python"})
	if err != nil {
		t.Fatal(err)
	}
	return disk
}

func (e *stubEngine) record(op string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ops = append(e.ops, op)
}
func (e *stubEngine) history() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.ops)
}
func (e *stubEngine) Deploy(_ context.Context, s mcpdocker.Spec, body io.Reader) error {
	raw, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	e.record("deploy " + s.Entrypoint + " " + string(raw))
	return nil
}
func (e *stubEngine) Start(context.Context, mcpdocker.Spec) error { e.record("start"); return nil }
func (e *stubEngine) Stop(context.Context, string) error          { e.record("stop"); return nil }
func (e *stubEngine) Remove(context.Context, string) error        { e.record("remove"); return nil }
func (e *stubEngine) Running(context.Context, string) (bool, error) {
	e.record("status")
	return true, nil
}
func (e *stubEngine) Probe(ctx context.Context, s mcpdocker.Spec, in []byte) ([]byte, error) {
	e.record("probe " + string(in))
	return e.probe(ctx, s, in)
}

func tlsNode(t *testing.T, e *stubEngine) (*httptest.Server, *mcpnode.Client) {
	t.Helper()
	if e.disk == nil {
		e.disk = testDisk(t, t.TempDir())
	}
	s := httptest.NewTLSServer(NewHandler(e, runnerToken))
	t.Cleanup(s.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	client, err := mcpnode.NewClient(s.URL, runnerToken, ca)
	if err != nil {
		t.Fatal(err)
	}
	return s, client
}

func TestRunnerAuthenticationAndSpecBoundary(t *testing.T) {
	engine := &stubEngine{}
	server, c := tlsNode(t, engine)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	wrong, err := mcpnode.NewClient(server.URL, strings.Repeat("b", 32), ca)
	if err != nil {
		t.Fatal(err)
	}
	s := runnerSpec()
	if _, err = wrong.Request(t.Context(), "status", s, nil); !errors.Is(err, mcpnode.ErrUnavailable) {
		t.Fatal("incorrect token accepted", err)
	}
	// Bypass the client's checks too. A valid bearer must not be enough to
	// send a traversal, unsupported runtime or ambiguous credentials.
	request := func(s mcpnode.Spec, duplicate bool, want int) {
		t.Helper()
		data, _ := json.Marshal(s)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/v1/status", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+runnerToken)
		if duplicate {
			req.Header.Add("Authorization", "Bearer "+runnerToken)
		}
		req.Header.Set("X-Mcp-Spec", base64.RawURLEncoding.EncodeToString(data))
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("got %d, want %d", resp.StatusCode, want)
		}
	}
	request(s, true, http.StatusForbidden)
	for _, mutate := range []func(*mcpnode.Spec){
		func(s *mcpnode.Spec) { s.Entrypoint = "../main.py" },
		func(s *mcpnode.Spec) { s.Runtime = "sh" },
		func(s *mcpnode.Spec) { s.ID = "--all" },
		func(s *mcpnode.Spec) { s.Transport = "https" },
		func(s *mcpnode.Spec) { s.Revision = 0 },
		func(s *mcpnode.Spec) { s.SHA256 = "bad" },
	} {
		bad := s
		mutate(&bad)
		if _, err = c.Request(t.Context(), "status", bad, nil); !errors.Is(err, mcpnode.ErrInvalid) {
			t.Fatal("invalid client spec", err)
		}
		request(bad, false, http.StatusBadRequest)
	}
	if len(engine.history()) != 0 {
		t.Fatal("rejected request reached engine")
	}
	if result, err := c.Request(t.Context(), "status", s, nil); err != nil || !result.Running {
		t.Fatal("authenticated status", result, err)
	}
}

func TestRunnerLifecycleProbeAndFencing(t *testing.T) {
	s := runnerSpec()
	engine := &stubEngine{probe: func(ctx context.Context, d mcpdocker.Spec, in []byte) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok || d.ID != s.ID || d.SHA256 != s.SHA256 || d.Runtime != "python" || d.Transport != "stdio" || d.Entrypoint != "src/main.py" {
			t.Error("missing deadline or altered specification")
		}
		if string(in) == "{}" {
			return []byte(`{"tools":[{"name":"find","inputSchema":{"type":"object"}}]}`), nil
		}
		return []byte(`{"text":"found"}`), nil
	}}
	_, c := tlsNode(t, engine)
	out, err := c.Request(t.Context(), "deploy", s, strings.NewReader("bundle"))
	if err != nil || !out.Running || len(out.Tools) != 1 || out.Tools[0].Name != "find" {
		t.Fatal("invalid discovery", out, err)
	}
	if response, err := mcpnode.Invoke(t.Context(), c, s, "find", map[string]any{"id": 42}); err != nil || response != "found" {
		t.Fatal("invoke", response, err)
	}
	if _, err = c.Request(t.Context(), "call", s, strings.NewReader(`{"name":"find","arguments":{},"entrypoint":"other","image":"untrusted"}`)); err != nil {
		t.Fatal(err)
	}
	revoked := s
	revoked.Revision++
	if _, err = c.Request(t.Context(), "stop", revoked, nil); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"deploy", "start", "call", "remove"} {
		if out, err = c.Request(t.Context(), action, s, nil); err != mcpnode.ErrUnavailable || out.Code != "stale" {
			t.Fatal("stale request", action, out, err)
		}
	}
	want := []string{"remove", "deploy src/main.py bundle", "start", "probe {}",
		`probe {"name":"find","arguments":{"id":42}}`, `probe {"name":"find","arguments":{}}`, "stop"}
	if !slices.Equal(engine.history(), want) {
		t.Fatal("unexpected engine calls", engine.history())
	}
}

func TestRunnerLimitsAndSanitizedErrors(t *testing.T) {
	const input = `{"name":"find","arguments":{}}`
	for _, tc := range []struct {
		name, payload string
		cause         error
		code          string
	}{
		{"sensitive failure", "", errors.New("hidden upstream diagnostic"), "engine"},
		{"injected status", `{"text":"hidden","code":"hidden"}`, nil, "probe"},
		{"oversized reply", `{"text":"` + strings.Repeat("x", mcpnode.MaxReply) + `"}`, nil, "probe"},
		{"too many tools", `{"text":"hidden","tools":[` + strings.Repeat("{},", 100) + `{}]}`, nil, "probe"},
		{"malformed reply", "`hidden`", nil, "probe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := &stubEngine{probe: func(context.Context, mcpdocker.Spec, []byte) ([]byte, error) { return []byte(tc.payload), tc.cause }}
			_, c := tlsNode(t, engine)
			out, err := c.Request(t.Context(), "call", runnerSpec(), strings.NewReader(input))
			if err != mcpnode.ErrUnavailable || out.Code != tc.code || out.Text != "" || len(out.Tools) != 0 {
				t.Fatal("unexpected failure response", out.Code, err)
			}
		})
	}
	e := &stubEngine{probe: func(context.Context, mcpdocker.Spec, []byte) ([]byte, error) { return []byte(`{"tools":[]}`), nil }}
	_, c := tlsNode(t, e)
	for _, bad := range []string{input + strings.Repeat(" ", 20<<10), `{"name":"find","arguments":[]}`, `{"name":"","arguments":{}}`} {
		if _, err := c.Request(t.Context(), "call", runnerSpec(), strings.NewReader(bad)); err == nil {
			t.Fatal("invalid call accepted")
		}
	}
	if len(e.history()) != 0 {
		t.Fatal("invalid input reached probe")
	}
	if out, err := c.Request(t.Context(), "start", runnerSpec(), nil); err == nil || out.Code != "probe" || !slices.Equal(e.history(), []string{"start", "probe {}", "stop"}) {
		t.Fatal("failed readiness left the instance running", out, err, e.history())
	}
}

func TestRunnerCancellationReachesProbe(t *testing.T) {
	entered, exited := make(chan struct{}), make(chan struct{})
	engine := &stubEngine{probe: func(ctx context.Context, _ mcpdocker.Spec, _ []byte) ([]byte, error) {
		close(entered)
		<-ctx.Done()
		close(exited)
		return nil, ctx.Err()
	}}
	_, c := tlsNode(t, engine)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := mcpnode.Invoke(ctx, c, runnerSpec(), "find", map[string]any{})
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("client failed to return cancellation", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("client blocked after cancellation")
	}
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("server failed to cancel the active probe")
	}
}

func TestRemovedInstanceRejectsDelayedDeploymentAfterRestart(t *testing.T) {
	dir := t.TempDir()
	stale := runnerSpec()
	newer := stale
	newer.Revision++
	first := &stubEngine{disk: testDisk(t, dir)}
	server, c := tlsNode(t, first)
	if _, err := c.Request(t.Context(), "remove", newer, nil); err != nil {
		t.Fatal(err)
	}
	server.Close()
	next := &stubEngine{disk: testDisk(t, dir)}
	_, c = tlsNode(t, next)
	for _, spec := range []mcpnode.Spec{stale, newer} {
		out, err := c.Request(t.Context(), "deploy", spec, strings.NewReader("delayed package"))
		if err != mcpnode.ErrUnavailable || out.Code != "stale" {
			t.Fatal("removed instance accepted old package", out.Code, err)
		}
	}
	if len(next.history()) != 0 {
		t.Fatal("stale deploy reached engine")
	}
	if _, err := c.Request(t.Context(), "remove", newer, nil); err != nil {
		t.Fatal("idempotent remove failed", err)
	}
}

func TestRunnerReservesShutdownCapacity(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	entered := make(chan struct{}, 12)
	e := &stubEngine{probe: func(ctx context.Context, _ mcpdocker.Spec, _ []byte) ([]byte, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	_, c := tlsNode(t, e)
	defer cancel()
	var wg sync.WaitGroup
	for i := range cap(entered) {
		s := runnerSpec()
		s.ID = fmt.Sprintf("6f661854-63f1-4194-b346-%012x", i+1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = mcpnode.Invoke(ctx, c, s, "find", map[string]any{})
		}()
	}
	for range cap(entered) {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("read capacity did not fill")
		}
	}
	op, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	unrelated := runnerSpec()
	if _, err := c.Request(op, "status", unrelated, nil); err == nil {
		t.Fatal("expected full read pool")
	}
	if _, err := c.Request(op, "stop", unrelated, nil); err != nil {
		t.Fatal("stop blocked by unrelated probes", err)
	}
	unrelated.Revision++
	if _, err := c.Request(op, "remove", unrelated, nil); err != nil {
		t.Fatal("remove blocked by unrelated probes", err)
	}
	cancel()
	wg.Wait()
}

func TestRunnerQueuedRequestCancellation(t *testing.T) {
	entered := make(chan struct{}, 2)
	e := &stubEngine{probe: func(ctx context.Context, _ mcpdocker.Spec, _ []byte) ([]byte, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	ts, c := tlsNode(t, e)
	srv := ts.Config.Handler.(*server)
	s := runnerSpec()
	first, cancel := context.WithCancel(t.Context())
	defer cancel()
	call := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := mcpnode.Invoke(ctx, c, s, "find", map[string]any{})
			done <- err
		}()
		return done
	}
	active := call(first)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("missing active probe")
	}
	waitFor := func(n int) {
		t.Helper()
		limit := time.Now().Add(2 * time.Second)
		for time.Now().Before(limit) {
			srv.mu.Lock()
			refs := 0
			if gate := srv.locks[s.ID]; gate != nil {
				refs = gate.refs
			}
			srv.mu.Unlock()
			if refs == n && len(srv.calls) == n {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("expected active and waiting requests", n)
	}
	second, drop := context.WithCancel(t.Context())
	defer drop()
	queued := call(second)
	waitFor(2)
	op, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if _, err := c.Request(op, "status", s, nil); err != mcpnode.ErrUnavailable {
		t.Fatal("unbounded per-instance queue", err)
	}
	drop()
	if err := <-queued; !errors.Is(err, context.Canceled) {
		t.Fatal("queued cancellation", err)
	}
	waitFor(1)
	cancel()
	if err := <-active; !errors.Is(err, context.Canceled) {
		t.Fatal("active cancellation", err)
	}
	waitFor(0)
	if len(entered) != 0 {
		t.Fatal("cancelled probe was started")
	}
}
