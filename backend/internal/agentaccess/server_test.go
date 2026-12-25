package agentaccess

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zenith-wang/it-wiki/backend/internal/logx"
)

type auditSink struct {
	rows chan Audit
	fail bool
}

func (a auditSink) AuditAgentAccess(ctx context.Context, row Audit) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	a.rows <- row
	if a.fail {
		return errors.New("secret audit failure")
	}
	return nil
}

func rpc(ctx context.Context, handler http.Handler, method, params string) *httptest.ResponseRecorder {
	body := `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
	r := httptest.NewRequestWithContext(ctx, "POST", "http://localhost/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestMCPServesOnlyAuthorizedToolsAndAuditsFailures(t *testing.T) {
	for _, test := range []struct {
		name, kind, tool string
		fail             bool
		status           int
		contains         string
	}{
		{"success", "user", "probe", false, 200, `"structuredContent":{"ok":true}`},
		{"no app access", "app", "probe", false, 403, `"code":-32602`},
		{"unknown", "user", "secret", false, 403, `"code":-32602`},
		{"audit unavailable", "user", "probe", true, 200, `"isError":true`},
		{"panic", "user", "crash", false, 500, `"isError":true`},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := logx.WithRequestID(t.Context(), "audit-probe")
			ctx = WithPrincipal(ctx, AgentPrincipal{Kind: test.kind, Scopes: []string{"capabilities:read"}})
			sink := auditSink{make(chan Audit, 2), test.fail}
			probe := Tool{Name: "probe", Scope: "capabilities:read", Schema: map[string]any{"type": "object"},
				Call: func(context.Context, AgentPrincipal, json.RawMessage) Result {
					return Result{Text: "private report", Data: map[string]bool{"ok": true}, Status: 200, Count: 1}
				}}
			crash := probe
			crash.Name = "crash"
			crash.Call = func(context.Context, AgentPrincipal, json.RawMessage) Result { panic("secret panic") }
			h := NewHandler([]Tool{probe, crash}, sink)
			w := rpc(ctx, h, "tools/call", `{"name":"`+test.tool+`","arguments":{"query":"secret"}}`)
			body := w.Body.String()
			if !strings.Contains(body, test.contains) || strings.Contains(body, "secret") || (test.name != "success" && (strings.Contains(body, "private report") || !strings.Contains(body, "audit-probe"))) {
				t.Fatal(w.Code, body)
			}
			if len(sink.rows) != 1 {
				t.Fatal("missing or duplicate audit")
			}
			if row := <-sink.rows; row.Status != test.status || row.RequestID != "audit-probe" || row.Tool == "secret" {
				t.Fatal(row)
			}
		})
	}
}

func TestMCPCancellationReachesTool(t *testing.T) {
	sink := auditSink{rows: make(chan Audit, 1)}
	started := make(chan struct{})
	h := NewHandler([]Tool{{Name: "probe", Scope: "knowledge:search", Schema: map[string]any{"type": "object"},
		Call: func(ctx context.Context, _ AgentPrincipal, _ json.RawMessage) Result {
			close(started)
			<-ctx.Done()
			return Result{Status: 499}
		}}}, sink)
	ctx, cancel := context.WithCancel(WithPrincipal(t.Context(), AgentPrincipal{Kind: "user", Scopes: []string{"knowledge:search"}}))
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		rpc(ctx, h, "tools/call", `{"name":"probe"}`)
	}()
	select {
	case <-started:
		cancel()
	case <-time.After(2 * time.Second):
		t.Fatal("tool not started")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("POST did not stop")
	}
	select {
	case a := <-sink.rows:
		if a.Status != 499 {
			t.Fatal(a)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tool cancellation not audited")
	}
}
