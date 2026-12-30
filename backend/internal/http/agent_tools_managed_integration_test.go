package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zenith-wang/it-wiki/backend/internal/agent"
	"github.com/zenith-wang/it-wiki/backend/internal/agentmodel"
	"github.com/zenith-wang/it-wiki/backend/internal/agenttool"
	"github.com/zenith-wang/it-wiki/backend/internal/auth"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/playground"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

func TestAgentToolGrantsIntegration(t *testing.T) {
	_, pool := agentTestDB(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	admin, owner := uuid.NewString(), uuid.NewString()
	for _, id := range []string{admin, owner} {
		_, err := pool.Exec(ctx, `WITH u AS (INSERT INTO users(id) VALUES ($1) RETURNING id)
			INSERT INTO oauth_accounts(user_id,provider,provider_user_id,tenant_key,access_token_encrypted,access_token_expires_at)
			SELECT id,'feishu','ou_'||id,'fixture',decode('00','hex'),now()+interval '1 hour' FROM u`, id)
		check(err)
	}
	reg := repo.NewRegistryRepository(pool)
	check(reg.BootstrapAdmin(ctx, "ou_"+admin))
	market := registry.New(reg, nil)
	schema := json.RawMessage(`{"type":"object","properties":{"sku":{"type":"string"}},"required":["sku"],"additionalProperties":false}`)
	var requests, calls atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1.0"}, nil)
	server.AddTool(&mcp.Tool{Name: "stock", InputSchema: schema}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		calls.Add(1)
		var args map[string]string
		if json.Unmarshal(req.Params.Arguments, &args) != nil || args["sku"] != "A" {
			t.Error("unexpected tool arguments")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "库存 16"}}}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer rotated-fixture-key" {
			t.Error("unexpected destination or stale credential")
			w.WriteHeader(403)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer remote.Close()
	published, err := market.Save(ctx, admin, "", registry.SaveRequest{
		Type: "mcp", Name: "仓库", Slug: "warehouse", Description: "库存查询", Visibility: "org", Version: "1",
		MCPTransport: "streamable-http", MCPAuthScheme: "bearer", MCPEndpoint: remote.URL + "/mcp",
		Tools: []registry.Tool{{Name: "stock", Description: "查库存", InputSchema: schema}, {Name: "write", InputSchema: schema}},
	}, nil)
	check(err)
	for _, action := range []string{"submit", "approve"} {
		published, err = market.Act(ctx, admin, published.Slug, action, registry.ActionRequest{
			VersionID: published.DraftVersionID, Revision: published.Revision,
		})
		check(err)
	}
	protector, err := auth.NewAESGCMProtector(bytes.Repeat([]byte{4}, 32))
	check(err)
	store := repo.NewAgentTools(pool)
	service, err := agenttool.New(store, protector, remote.URL)
	check(err)
	untrusted, err := agenttool.New(store, protector, "")
	check(err)
	ref := agenttool.Ref{VersionID: published.CurrentVersionID, Name: "stock"}
	enabled := true
	grant := agenttool.SetRequest{Ref: ref, Enabled: &enabled, ReadOnly: true, Bearer: "initial-fixture-key"}
	if err := untrusted.Set(ctx, admin, grant); !errors.Is(err, agenttool.ErrUnavailable) {
		t.Fatal("untrusted destination", err)
	}
	if err := service.Set(ctx, owner, grant); !errors.Is(err, agenttool.ErrForbidden) {
		t.Fatal("non-admin grant", err)
	}
	if tools, err := service.List(ctx, admin); err != nil || len(tools) != 2 || !tools[0].Trusted || tools[0].Enabled {
		t.Fatal("admin tool catalog", err)
	}
	check(service.Set(ctx, admin, grant))
	if err := service.Set(ctx, admin, grant); !errors.Is(err, agenttool.ErrConflict) {
		t.Fatal("stale revision accepted", err)
	}
	tools, err := service.List(ctx, owner)
	if err != nil || len(tools) != 1 || tools[0].Ref != ref || tools[0].Revision != 1 {
		t.Fatal("unapproved tool visible", err)
	}
	data, err := json.Marshal(tools)
	check(err)
	if bytes.Contains(data, []byte("fixture-key")) || bytes.Contains(data, []byte(remote.URL)) {
		t.Fatal("unsafe catalog")
	}
	var steps atomic.Int32
	modelServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, readErr := io.ReadAll(r.Body)
		var request struct {
			Tools []struct {
				Function struct {
					Name       string
					Parameters json.RawMessage
				}
			}
			Messages []struct {
				Role       string
				Content    string
				ToolCallID string `json:"tool_call_id"`
			}
		}
		if readErr != nil || r.Header.Get("Authorization") != "Bearer model-fixture" || r.URL.Path != "/v1/chat/completions" ||
			json.Unmarshal(raw, &request) != nil || len(request.Tools) != 1 || request.Tools[0].Function.Name != "mcp_1" ||
			!bytes.Contains(request.Tools[0].Function.Parameters, []byte("sku")) || bytes.Contains(raw, []byte(remote.URL)) ||
			bytes.Contains(raw, []byte("fixture-key")) {
			t.Error("unexpected model request or credential disclosure")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch steps.Add(1) {
		case 1:
			if len(request.Messages) != 2 || request.Messages[1].Content != "查一下 A 的库存" {
				t.Error("missing question")
			}
			io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"type":"function","id":"lookup-1","function":{"name":"mcp_1","arguments":"{\"sku\":\"A\"}"}}]}}]}`)
		case 2:
			if len(request.Messages) != 4 || request.Messages[3].Role != "tool" || request.Messages[3].ToolCallID != "lookup-1" || request.Messages[3].Content != "库存 16" {
				t.Error("MCP result was not returned to model")
			}
			io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"A 剩余 16 件。"}}]}`)
		default:
			t.Error("unexpected extra model request")
		}
	}))
	defer modelServer.Close()
	client, err := playground.NewHTTPClient(modelServer.URL)
	check(err)
	models := agentmodel.New(repo.NewAgentModels(pool), protector, client)
	model, err := models.Create(ctx, admin, agentmodel.CreateRequest{
		Name: "test model", Model: "fixture", APIKey: "model-fixture", BaseURL: modelServer.URL + "/v1", Protocol: "openai", MaxConcurrency: 2,
	})
	check(err)
	agents := repo.NewManagedAgents(pool, false)
	change := agent.Change{Action: "create", Slug: "stock-agent", Draft: agent.Config{
		Name: "库存查询", Instructions: "根据编号查询库存", MaxTokens: 256, ModelID: model.ID, Tools: []agenttool.Ref{ref},
	}}
	check(agents.Change(ctx, owner, change))
	id, cfg, err := agents.Draft(ctx, owner, change.Slug, 1)
	check(err)
	defs, err := service.Resolve(ctx, id, change.Draft.Tools)
	check(err)
	if len(defs) != 1 || defs[0].Revision != 1 {
		t.Fatal("missing grant revision")
	}
	grant.Revision, grant.Bearer = 1, "rotated-fixture-key"
	check(service.Set(ctx, admin, grant))
	args := json.RawMessage(`{"sku":"A"}`)
	if _, err := service.CallPinned(ctx, id, defs[0], args); !errors.Is(err, agenttool.ErrUnavailable) {
		t.Fatal("old definition survived rotation", err)
	}
	if _, err := service.Call(ctx, id, ref, json.RawMessage(`{"sku":1}`)); !errors.Is(err, agenttool.ErrInvalid) {
		t.Fatal("invalid arguments reached MCP", err)
	}
	if requests.Load() != 0 {
		t.Fatal("unexpected preflight traffic")
	}
	rt := agent.Runtime{Models: models, Tools: service, Limiter: knowledge.NewLocalLimiter()}
	invocation := agent.Invocation{UserID: owner, Revision: 1}
	invocation.AgentID = id
	answer, err := rt.Converse(ctx, &invocation, cfg, agent.Request{Input: "查一下 A 的库存"})
	if err != nil || answer != "A 剩余 16 件。" || calls.Load() != 1 || steps.Load() != 2 ||
		len(invocation.Tools) != 1 || invocation.Tools[0] != "warehouse.stock" {
		t.Fatal("model-MCP conversation or tool audit failed", err, steps.Load(), calls.Load())
	}
	published, err = market.Act(ctx, admin, published.Slug, "visibility", registry.ActionRequest{
		VersionID: published.CurrentVersionID, Revision: published.Revision, Reason: "授权测试",
		Visibility: "allowlist", Allowlist: []string{"ou_" + admin},
	})
	check(err)
	if _, err := service.Call(ctx, id, ref, args); !errors.Is(err, agenttool.ErrUnavailable) {
		t.Fatal("lost visibility ignored", err)
	}
	if err := agents.Change(ctx, owner, agent.Change{Slug: change.Slug, Revision: 1, Action: "submit"}); !errors.Is(err, agenttool.ErrUnavailable) {
		t.Fatal("submission ignored lost visibility", err)
	}
	// A visibility change invalidates existing delegation even for identities
	// which are still allowed to discover this MCP.
	tools, err = service.List(ctx, admin)
	check(err)
	for _, tool := range tools {
		if tool.Ref == ref && (tool.Enabled || tool.Revision != 3) {
			t.Fatal("grant survived change in audience")
		}
	}
	grant.Revision = 3
	check(service.Set(ctx, admin, grant))
	_, err = market.Act(ctx, admin, published.Slug, "offline", registry.ActionRequest{
		VersionID: published.CurrentVersionID, Revision: published.Revision, Reason: "测试下线",
	})
	check(err)
	if tools, err := service.List(ctx, admin); err != nil || len(tools) != 0 {
		t.Fatal("offline MCP visible", err)
	}
	var wiped bool
	var audits string
	check(pool.QueryRow(ctx, `SELECT NOT enabled AND bearer_ciphertext IS NULL FROM agent_tool_grants
	    WHERE version_id=$1 AND tool_name='stock'`, ref.VersionID).Scan(&wiped))
	check(pool.QueryRow(ctx, `SELECT json_agg(detail)::text FROM audit_log
	    WHERE target_id=$1 AND action='agent.tool.grant'`, ref.VersionID).Scan(&audits))
	if !wiped || strings.Count(audits, "read_only_confirmed") != 3 || strings.Count(audits, "revoked_by") != 2 || strings.Contains(audits, "fixture-key") || calls.Load() != 1 {
		t.Fatal("grant cleanup or audit failure")
	}
}
