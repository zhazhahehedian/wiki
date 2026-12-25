package agentaccess

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
)

func TestToolSchemasRejectAmbiguousArguments(t *testing.T) {
	tools := Tools(&knowledge.Service{}, &registry.Service{})
	for _, tc := range []struct{ name, args string }{
		{"knowledge_list_bases", `{"id":"caller"}`},
		{"knowledge_list_bases", `null`},
		{"knowledge_search", `{"top_k":1}`},
		{"knowledge_search", `{"query":"q","top_k":0}`},
		{"knowledge_search", `{"query":"q","top_k":21}`},
		{"knowledge_search", `{"query":"q","top_k":null}`},
		{"knowledge_search", `{"query":"q","knowledge_base_ids":[]}`},
		{"knowledge_search", `{"query":"q","knowledge_base_ids":null}`},
		{"knowledge_search", `{"query":"q","agent":"caller"}`},
		{"capability_search", `{"type":"agent"}`},
		{"capability_search", `{"limit":0}`},
		{"capability_search", `{"limit":1.5}`},
		{"skill_get", `{"slug":"catalog","file":null}`},
		{"skill_get", `{"slug":"../secret"}`},
		{"skill_get", `{"slug":"catalog","version":"draft"}`},
		{"mcp_get", `{"Slug":"catalog"}`},
		{"mcp_get", `{"slug":"catalog","credential":"caller"}`},
	} {
		i := slices.IndexFunc(tools, func(tool Tool) bool { return tool.Name == tc.name })
		got := tools[i].Call(t.Context(), AgentPrincipal{}, []byte(tc.args))
		if got.Status != 400 || got.Data != nil || strings.Contains(got.Text, "caller") {
			t.Fatalf("unsafe parameter handling: %s %s returned %+v", tc.name, tc.args, got)
		}
	}
}

type discoveryRepo struct {
	knowledge.Repository
	bases               []knowledge.KB
	ids                 []string
	searchErr, auditErr error
	status              string
}

func (r *discoveryRepo) ListKB(context.Context, knowledge.Principal) ([]knowledge.KB, error) {
	return r.bases, nil
}
func (r *discoveryRepo) Authorize(_ context.Context, _ knowledge.Principal, ids []string) ([]knowledge.KB, error) {
	r.ids = ids
	return nil, r.searchErr
}
func (r *discoveryRepo) Audit(_ context.Context, _ knowledge.Principal, _ []string, _, status string, _ int, _ time.Duration) error {
	r.status = status
	return r.auditErr
}

func TestKnowledgeDefaultSelectionAndFailureSafety(t *testing.T) {
	r := &discoveryRepo{}
	want := make([]string, 0, 11)
	for range 11 {
		id := uuid.NewString()
		want = append(want, id)
		r.bases = append(r.bases, knowledge.KB{ID: id})
	}
	tools := Tools(knowledge.New(r, nil, nil, 0.5), nil)
	search := tools[slices.IndexFunc(tools, func(tool Tool) bool { return tool.Name == "knowledge_search" })]
	call := func() Result {
		return search.Call(t.Context(), AgentPrincipal{Kind: "user", UserID: "reader"}, []byte(`{"query":"canary"}`))
	}
	got := call()
	if got.Status != 200 || !slices.Equal(r.ids, want[:10]) || !strings.Contains(got.Text, "10") || r.status != "ok" {
		t.Fatal("default search must be bounded and disclosed", got, r.ids, r.status)
	}
	r.searchErr = errors.New("private canary")
	got = call()
	if got.Status != 503 || strings.Contains(got.Text, "canary") || r.status != "knowledge_unavailable" {
		t.Fatal("internal errors must not surface", got, r.status)
	}
	r.searchErr = knowledge.ErrNotReady
	if got = call(); got.Status != 409 || r.status != "knowledge_not_ready" {
		t.Fatal("expected readiness error", got, r.status)
	}
	r.searchErr, r.auditErr = nil, errors.New("private canary")
	if got = call(); got.Status != 503 || got.Data != nil || strings.Contains(got.Text, "canary") {
		t.Fatal("audit failure must withhold results", got)
	}
	if got = search.Call(t.Context(), AgentPrincipal{}, []byte(`{"query":"q","knowledge_base_ids":["invalid"]}`)); got.Status != 400 {
		t.Fatal("invalid UUID accepted", got)
	}
}
