package http

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	"github.com/zenith-wang/it-wiki/backend/internal/agent"
	"github.com/zenith-wang/it-wiki/backend/internal/agentbot"
	"github.com/zenith-wang/it-wiki/backend/internal/agentmodel"
	"github.com/zenith-wang/it-wiki/backend/internal/auth"
	"github.com/zenith-wang/it-wiki/backend/internal/domain"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/playground"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

// Real session middleware, versioned grants, pgvector retrieval and HTTP
// streaming against a local fixture. Never connects to the business database.
func TestManagedAgentLifecycle(t *testing.T) {
	db, pool := agentTestDB(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(goose.DownToContext(ctx, db, ".", 28))
	var rolledBack bool
	check(db.QueryRowContext(ctx, `SELECT to_regclass('managed_agents') IS NULL AND to_regclass('agent_model_profiles') IS NULL
 AND to_regclass('agent_bot_credentials') IS NULL AND to_regclass('agent_memory') IS NULL
 AND to_regclass('agent_feishu_bots') IS NULL AND to_regclass('agent_feishu_inbox') IS NULL
 AND to_regclass('agent_tool_grants') IS NULL AND to_regclass('mcp_runtimes') IS NULL
 AND to_regclass('agent_access_audit') IS NOT NULL`).Scan(&rolledBack))
	if !rolledBack {
		t.Fatal("incomplete rollback to A1")
	}
	check(goose.UpContext(ctx, db, "."))

	k, reg, reviewer, appKey, shared, private := setupAgentTools(t, pool)
	var owner string
	check(pool.QueryRow(ctx, `SELECT owner_user_id::text FROM knowledge_bases WHERE id=$1`, shared).Scan(&owner))
	_, err := pool.Exec(ctx, `UPDATE platform_profiles SET is_reviewer=false WHERE open_id=$1`, "ou_"+owner)
	check(err)
	_, err = pool.Exec(ctx, `INSERT INTO platform_profiles(open_id,is_reviewer) VALUES ($1,true)`, "ou_"+reviewer)
	check(err)
	admin := uuid.NewString()
	_, err = pool.Exec(ctx, `WITH u AS (INSERT INTO users(id) VALUES ($1) RETURNING id)
 INSERT INTO oauth_accounts(user_id,provider,provider_user_id,tenant_key,access_token_encrypted,access_token_expires_at)
 SELECT id,'feishu','ou_'||id,'fixture',decode('00','hex'),now()+interval '1 hour' FROM u`, admin)
	check(err)
	check(repo.NewRegistryRepository(pool).BootstrapAdmin(ctx, "ou_"+admin))

	blocked, release := make(chan struct{}, 1), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []playground.Message
			Model    string
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) < 2 || body.Model != "test-model" || r.Header.Get("Authorization") != "Bearer model-canary" {
			t.Error("unexpected model request")
			w.WriteHeader(400)
			return
		}
		question := body.Messages[len(body.Messages)-1].Content
		if strings.Contains(question, "追问上限") {
			if len(body.Messages) != 4 || body.Messages[1].Content != "住宿报销上限" || body.Messages[2].Content != "v2-answer" {
				t.Error("missing conversation or raw retrieval sent as history")
			}
		} else if len(body.Messages) != 2 {
			t.Error("unexpected history after document replacement or credential rotation")
		}
		if body.Messages[0].Content == "direct" {
			if body.Messages[1].Content != "直接问题" {
				t.Error("unexpected context for Agent without knowledge")
			}
		} else if !strings.Contains(question, "500 元") || strings.Contains(question, "/images/") {
			t.Error("expected bounded, authorized retrieval")
		}
		if strings.Contains(body.Messages[1].Content, "等待") {
			blocked <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		out := "v1-answer"
		if strings.HasPrefix(body.Messages[0].Content, "second-prompt") {
			out = "v2-answer"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", out)
	}))
	defer upstream.Close()
	defer close(release)
	client, err := playground.NewHTTPClient(upstream.URL)
	check(err)
	protector, err := auth.NewAESGCMProtector(bytes.Repeat([]byte{2}, 32))
	check(err)
	rt := agent.Runtime{Models: agentmodel.New(repo.NewAgentModels(pool), protector, client), Bots: agentbot.New(repo.NewAgentBots(pool)), Memory: repo.NewAgentMemory(pool, protector)}
	kh := NewKnowledgeHandler(k)
	handler := NewManagedAgentHandler(repo.NewManagedAgents(pool, true), rt, reg, kh)
	routers := map[string]http.Handler{}
	hash := sha256.Sum256([]byte("csrf"))
	for _, user := range []string{owner, reviewer, admin} {
		ah := newTestAuthHandler(t, &fakeAuthFlow{}, &fakeSessionStore{session: domain.Session{UserID: user, CSRFTokenHash: hash[:]}}, fakeUserResolver{user: domain.User{ID: user}})
		routers[user] = NewCapabilityHubRouter(Handlers{Auth: ah, Registry: NewRegistryHandler(reg), Agents: handler, Knowledge: kh})
	}
	request := func(user, token, method, path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if token == "" {
			req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "test"})
			req.Header.Set("Origin", "https://app.example.test")
			req.Header.Set(CSRFHeaderName, "csrf")
		}
		w := httptest.NewRecorder()
		routers[user].ServeHTTP(w, req)
		return w
	}
	call := func(user, token, method, path string, body any, status int) []byte {
		t.Helper()
		w := request(user, token, method, path, body)
		if w.Code != status || strings.Contains(w.Body.String(), "model-canary") {
			t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, status)
		}
		if status == 200 && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("response cacheable")
		}
		return w.Body.Bytes()
	}
	root := "/agents/travel"
	noCSRF := httptest.NewRequest("POST", "/api/v1/agents", strings.NewReader("{}"))
	noCSRF.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "test"})
	noCSRF.Header.Set("Origin", "https://app.example.test")
	denied := httptest.NewRecorder()
	routers[owner].ServeHTTP(denied, noCSRF)
	if denied.Code != 403 {
		t.Fatal("session write accepted without CSRF", denied.Code)
	}
	model := agentmodel.CreateRequest{Name: "平台模型", Model: "test-model", Protocol: "openai", APIKey: "model-canary", BaseURL: upstream.URL, MaxConcurrency: 2}
	call(owner, "", "POST", "/agent-models", model, 403)
	var profile agentmodel.Profile
	check(json.Unmarshal(call(admin, "", "POST", "/agent-models", model, 200), &profile))
	if bytes.Contains(call(owner, "", "GET", "/agents", nil, 200), []byte(upstream.URL)) {
		t.Fatal("non-admin learned endpoint")
	}
	create := map[string]any{"name": "差旅助手", "slug": "travel", "instructions": "first-prompt", "modelId": profile.ID, "knowledgeBaseIds": []string{shared}, "maxTokens": 1024}
	call(reviewer, "", "POST", "/agents", create, 409) // may read the base but cannot grant it
	call(owner, "", "POST", "/agents", create, 200)
	call(owner, "", "POST", "/agents", create, 409)
	if bytes.Contains(call(reviewer, "", "GET", "/agents", nil, 200), []byte("first-prompt")) {
		t.Fatal("draft visible to unrelated reviewer")
	}
	act := func(actor, action string, revision, status int) {
		t.Helper()
		call(actor, "", "POST", root+"/"+action, map[string]int{"revision": revision}, status)
	}
	act(owner, "submit", 1, 200)
	withoutKnowledge := repo.NewManagedAgents(pool, false)
	direct := agent.Config{Name: "办公助手", Instructions: "direct", ModelID: profile.ID, MaxTokens: 128}
	check(withoutKnowledge.Change(ctx, owner, agent.Change{Action: "create", Slug: "office", Draft: direct}))
	directRuntime := agent.Runtime{Models: rt.Models, Bots: rt.Bots, Limiter: knowledge.NewLocalLimiter()}
	if answer, err := directRuntime.Run(ctx, agent.Invocation{UserID: owner}, direct, "直接问题"); err != nil || answer != "v1-answer" {
		t.Fatal("model-only Agent failed", err)
	}
	if err := withoutKnowledge.Change(ctx, reviewer, agent.Change{Slug: "travel", Revision: 2, Action: "approve"}); !errors.Is(err, agent.ErrKnowledge) {
		t.Fatal("approval while knowledge service disabled", err)
	}
	act(owner, "approve", 2, 403)
	act(reviewer, "approve", 1, 409)
	act(reviewer, "approve", 2, 200)
	bind := agentbot.IssueRequest{Name: "飞书测试", Channel: "feishu", BotID: "cli_travel"}
	call(reviewer, "", "POST", root+"/bots", bind, 403)
	var issued agentbot.Issued
	check(json.Unmarshal(call(owner, "", "POST", root+"/bots", bind, 200), &issued))
	if bytes.Contains(call(owner, "", "GET", root+"/bots", nil, 200), []byte(issued.Token)) {
		t.Fatal("token redisclosed")
	}
	invoke := func(token string, status int) string {
		t.Helper()
		return string(call(owner, token, "POST", root+"/invoke", map[string]string{"input": "国内出差住宿报销上限"}, status))
	}
	invoke(issued.Token, 409)
	act(owner, "start", 3, 200)
	invoke("", 401)
	invoke(appKey, 401)
	call(owner, issued.Token, "POST", "/agents/other/invoke", nil, 401)
	call(owner, issued.Token, "POST", root+"/stop", nil, 401)
	if !strings.Contains(invoke(issued.Token, 200), "v1-answer") {
		t.Fatal("initial version")
	}
	var agentID string
	check(pool.QueryRow(ctx, "SELECT id::text FROM managed_agents WHERE slug='travel'").Scan(&agentID))
	if _, err := k.Repo.Authorize(ctx, knowledge.Principal{AgentID: agentID, AgentVersion: 1}, []string{private}); err == nil {
		t.Fatal("ungranted knowledge access")
	}
	// Even after publication, legacy documents cannot be delegated. The
	// source change below is confined to this disposable fixture.
	_, err = pool.Exec(ctx, "UPDATE documents SET source_type='legacy-remote' WHERE kb_id=$1", shared)
	check(err)
	invoke(issued.Token, 409)
	create["slug"] = "legacy"
	call(owner, "", "POST", "/agents", create, 409)
	_, err = pool.Exec(ctx, "UPDATE documents SET source_type='local-upload' WHERE kb_id=$1", shared)
	check(err)

	// An administrator may manage other owners' bases only while privileged.
	store := repo.NewManagedAgents(pool, true)
	config := agent.Config{Name: "审计助手", Instructions: "test", ModelID: profile.ID, MaxTokens: 128, KnowledgeBaseIDs: []string{private}}
	for i, action := range []string{"create", "submit", "approve", "start"} {
		check(store.Change(ctx, admin, agent.Change{Slug: "audit-helper", Action: action, Revision: int64(i), Draft: config}))
	}
	var otherID string
	check(pool.QueryRow(ctx, "SELECT id::text FROM managed_agents WHERE slug='audit-helper'").Scan(&otherID))
	other := knowledge.Principal{AgentID: otherID, AgentVersion: 1}
	_, err = k.Repo.Authorize(ctx, other, []string{private})
	check(err)
	_, err = pool.Exec(ctx, "UPDATE platform_profiles SET is_admin=false WHERE open_id=$1", "ou_"+admin)
	check(err)
	if _, err = k.Repo.Authorize(ctx, other, []string{private}); !errors.Is(err, knowledge.ErrForbidden) {
		t.Fatal("stale admin access", err)
	}
	_, err = pool.Exec(ctx, "UPDATE platform_profiles SET is_admin=true WHERE open_id=$1", "ou_"+admin)
	check(err)
	delete(create, "slug")
	create["instructions"] = "second-prompt"
	create["memoryTurns"] = 2
	create["revision"] = 4
	call(owner, "", "PUT", root, create, 200)
	trial := map[string]any{"revision": 5, "input": "国内出差住宿报销上限"}
	call(reviewer, "", "POST", root+"/test", trial, 403)
	if !bytes.Contains(call(owner, "", "POST", root+"/test", trial, 200), []byte("v2-answer")) || !strings.Contains(invoke(issued.Token, 200), "v1-answer") {
		t.Fatal("draft escaped to live")
	}
	act(owner, "submit", 5, 200)
	act(reviewer, "approve", 6, 200)
	if !strings.Contains(invoke(issued.Token, 200), "v2-answer") {
		t.Fatal("new snapshot not activated")
	}
	act(owner, "stop", 7, 200)
	invoke(issued.Token, 409)
	act(owner, "start", 8, 200)
	act(admin, "offline", 9, 200)
	invoke(issued.Token, 409)
	call(owner, "", "POST", root+"/bots/"+issued.Binding.ID+"/rotate", nil, 409)
	act(owner, "online", 10, 200)
	invoke(issued.Token, 409)
	act(owner, "start", 11, 200)
	ask := func(token, question string) {
		t.Helper()
		call(owner, token, "POST", root+"/invoke", agent.Request{Input: question, ConversationID: "same-session"}, 200)
	}
	ask(issued.Token, "住宿报销上限")
	ask(issued.Token, "追问上限")
	var documentID string
	check(pool.QueryRow(ctx, "SELECT id::text FROM documents WHERE kb_id=$1", shared).Scan(&documentID))
	replacement, err := k.Upload(ctx, knowledge.Principal{UserID: owner}, shared, documentID, "travel.md", []byte("# 住宿报销\n\n新制度的国内出差住宿报销上限为每晚 500 元。"))
	check(err)
	check(k.Process(ctx, replacement.PendingVersion))
	ask(issued.Token, "新制度的住宿报销上限")

	// Replace the credential while the model is in flight.
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- request(owner, issued.Token, "POST", root+"/invoke", map[string]string{"input": "等待 国内出差住宿报销上限"})
	}()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("model not reached")
	}
	var rotated agentbot.Issued
	check(json.Unmarshal(call(owner, "", "POST", root+"/bots/"+issued.Binding.ID+"/rotate", nil, 200), &rotated))
	select {
	case release <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("model request canceled unexpectedly")
	}
	if w := <-done; w.Code != 401 || strings.Contains(w.Body.String(), "v2-answer") {
		t.Fatal("released output after revocation", w.Code)
	}
	invoke(issued.Token, 401)
	ask(rotated.Token, "住宿报销上限")
	check(k.Repo.DeleteKB(ctx, knowledge.Principal{UserID: owner}, shared))
	invoke(rotated.Token, 409)
	call(owner, "", "DELETE", root+"/bots/"+rotated.Binding.ID, nil, 204)
	invoke(rotated.Token, 401)
	var count int
	check(pool.QueryRow(ctx, `SELECT count(*) FROM managed_agent_invocations WHERE agent_id=$1 AND version=2 AND channel='feishu' AND status=401`, agentID).Scan(&count))
	if count != 1 {
		t.Fatal("missing mid-flight revocation audit")
	}
	var audit string
	check(pool.QueryRow(ctx, `SELECT string_agg(detail::text, ',') FROM audit_log WHERE target_id=$1`, agentID).Scan(&audit))
	for _, secret := range []string{issued.Token, rotated.Token, "first-prompt", "second-prompt", "v2-answer"} {
		if strings.Contains(audit, secret) {
			t.Fatal("business content leaked to audit")
		}
	}
}
