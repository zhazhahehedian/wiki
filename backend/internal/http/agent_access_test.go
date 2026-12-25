package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zenith-wang/it-wiki/backend/internal/agentaccess"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/publishing"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
)

type mcpCredentialStub struct{ publishing.Repository }

func (mcpCredentialStub) Authenticate(context.Context, []byte) (publishing.Principal, error) {
	return publishing.Principal{UserID: "user", CredentialID: "cred", Scopes: []string{"capabilities:read"}}, nil
}

type mcpAuditStub struct{}

func (mcpAuditStub) AuditAgentAccess(context.Context, agentaccess.Audit) error { return nil }

func mcpPost(h http.Handler, token, body string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "http://localhost/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-Request-Id", "agent-access-test")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i < len(headers); i += 2 {
		req.Header.Add(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

const listToolsRequest = `{"jsonrpc":"2.0","id":7,"method":"tools/list","params":{}}`

func TestAgentAccessHTTP(t *testing.T) {
	const origin = "https://hub.example"
	h := NewCapabilityHubRouter(Handlers{
		Auth: &AuthHandler{frontendOrigin: origin}, Publishing: NewPublishingHandler(publishing.New(mcpCredentialStub{})),
		Knowledge: NewKnowledgeHandler(&knowledge.Service{}), Registry: NewRegistryHandler(&registry.Service{}), AgentAudit: mcpAuditStub{},
	})
	token := "chp_" + strings.Repeat("a", 43)
	get := httptest.NewRecorder()
	h.ServeHTTP(get, httptest.NewRequest("GET", "/mcp", nil))
	if get.Code != 405 || get.Header().Get("Allow") != "POST" {
		t.Fatal(get.Code, get.Header())
	}
	for _, test := range []struct {
		name, token string
		headers     []string
		code        int
	}{
		{"unauthenticated", "", nil, 401}, {"bad bearer", "invalid", nil, 401},
		{"duplicate bearer", token, []string{"Authorization", "Bearer abc"}, 401},
		{"foreign origin", token, []string{"Origin", "https://foreign.example"}, 403},
		{"duplicate origin", token, []string{"Origin", origin, "Origin", "https://foreign.example"}, 403},
		{"empty origin", token, []string{"Origin", ""}, 403},
		{"unsupported version", token, []string{"MCP-Protocol-Version", "2023-01-01"}, 400},
		{"same origin", token, []string{"Origin", origin}, 200},
		{"CLI", token, nil, 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := mcpPost(h, test.token, listToolsRequest, test.headers...)
			if w.Code != test.code || (test.code == 401 && w.Header().Get("WWW-Authenticate") != "Bearer") {
				t.Fatal(w.Code, w.Body.String())
			}
			if w.Code == 200 && (!strings.Contains(w.Body.String(), "capability_search") || strings.Contains(w.Body.String(), "knowledge_search")) {
				t.Fatal(w.Body.String())
			}
		})
	}
	if w := mcpPost(h, token, listToolsRequest+strings.Repeat(" ", 64<<10)); w.Code != 413 {
		t.Fatal("oversize", w.Code)
	}
	for _, version := range []string{"2025-06-18", "2025-11-25", "unknown"} {
		w := mcpPost(h, token, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+version+`","clientInfo":{"name":"fixture","version":"1"},"capabilities":{}}}`)
		var response struct {
			Result struct {
				ProtocolVersion string
				Capabilities    map[string]any
			}
		}
		want := version
		if want == "unknown" {
			want = "2025-11-25"
		}
		if w.Code != 200 || w.Header().Get("Mcp-Session-Id") != "" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Result.ProtocolVersion != want || len(response.Result.Capabilities) != 1 || response.Result.Capabilities["tools"] == nil {
			t.Fatal("initialize", w.Code, w.Body.String())
		}
	}
	// The SDK rejects methods outside the protocol before middleware dispatch.
	if w := mcpPost(h, token, `{"jsonrpc":"2.0","id":2,"method":"unknown","params":{}}`); w.Code != 400 || !strings.Contains(w.Body.String(), "unsupported") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, method := range []string{"resources/list", "prompts/list"} {
		w := mcpPost(h, token, `{"jsonrpc":"2.0","id":2,"method":"`+method+`","params":{}}`)
		if !strings.Contains(w.Body.String(), `"code":-32601`) {
			t.Fatal(method, w.Code, w.Body.String())
		}
	}
	w := mcpPost(h, token, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"skill_get","arguments":{"slug":42}}}`)
	if !strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), "agent-access-test") {
		t.Fatal(w.Code, w.Body.String())
	}
}
