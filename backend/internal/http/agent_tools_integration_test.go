package http

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/domain"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/publishing"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

// Only used with the UUID disposable database in TestAgentAccessIntegration.
// Embedding and object storage are fixtures. Authorization, active versions,
// publication, pgvector queries and access records all run in PostgreSQL.
func setupAgentTools(t *testing.T, pool *pgxpool.Pool) (*knowledge.Service, *registry.Service, string, string, string, string) {
	t.Helper()
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	owner := knowledge.Principal{UserID: uuid.NewString()}
	reader := uuid.NewString()
	for _, id := range []string{owner.UserID, reader} {
		_, err := pool.Exec(ctx, `INSERT INTO users(id) VALUES($1)`, id)
		check(err)
		_, err = pool.Exec(ctx, `INSERT INTO oauth_accounts(user_id,provider,provider_user_id,tenant_key,access_token_encrypted,access_token_expires_at)
			VALUES ($1,'feishu',$2,'fixture',decode('00','hex'),now()+interval '1 hour')`, id, "ou_"+id)
		check(err)
	}
	_, err := pool.Exec(ctx, `INSERT INTO platform_profiles(open_id,is_reviewer) VALUES ($1,true)`, "ou_"+owner.UserID)
	check(err)
	store := &registryMemoryStorage{objects: map[string][]byte{}}
	kr := repo.NewKnowledgeRepository(pool, func(context.Context, pgx.Tx, string) error { return nil })
	k := knowledge.New(kr, store, &knowledgeFixtureEmbedder{}, 0.5)
	k.ImageSigningKey = knowledge.DeriveImageSigningKey(uuid.NewString())
	shared, err := k.SaveKB(ctx, owner, "", knowledge.KB{Name: "差旅报销制度", Visibility: "members", Members: []string{"ou_" + reader}})
	check(err)
	private, err := k.SaveKB(ctx, owner, "", knowledge.KB{Name: "私有库", Visibility: "private"})
	check(err)
	doc, err := k.Upload(ctx, owner, shared.ID, "", "travel.md", []byte("# 住宿报销\n\n国内出差住宿报销上限为每晚 500 元，须附发票。[图片 1]"))
	check(err)
	check(k.Process(ctx, doc.PendingVersion))
	image := []byte("fixture image bytes")
	store.objects["travel-image"] = image
	_, err = pool.Exec(ctx, `INSERT INTO knowledge_version_images(version_id,image_index,object_key,mime_type,size_bytes,sha256)
		VALUES ($1,1,'travel-image','image/png',$2,$3)`, doc.PendingVersion, len(image), fmt.Sprintf("%x", sha256.Sum256(image)))
	check(err)
	app, err := k.SaveApplication(ctx, owner, "", knowledge.ApplicationInput{Name: "Agent fixture", Enabled: true, KBIDs: []string{shared.ID}})
	check(err)
	issued, err := k.Rotate(ctx, owner, app.ID)
	check(err)
	r := registry.New(repo.NewRegistryRepository(pool), store)
	publish := func(req registry.SaveRequest, files []registry.File) {
		d, err := r.Save(ctx, owner.UserID, "", req, files)
		check(err)
		for _, action := range []string{"submit", "approve"} {
			d, err = r.Act(ctx, owner.UserID, req.Slug, action, registry.ActionRequest{Revision: d.Revision, VersionID: d.DraftVersionID})
			check(err)
		}
	}
	for _, slug := range []string{"agent-handbook", "agent-hidden"} {
		req := registry.SaveRequest{Type: "skill", Slug: slug, Name: "差旅报销指南", Description: "检索公司住宿报销制度", Version: "1.0", Visibility: "org"}
		if slug == "agent-hidden" {
			req.Visibility, req.Allowlist = "allowlist", []string{"ou_" + owner.UserID}
		}
		publish(req, []registry.File{
			{Name: "SKILL.md", Data: []byte("---\nname: " + slug + "\ndescription: 差旅报销指南\n---\n# 住宿报销\n核对出差日期、住宿标准和发票，注明原文出处。")},
			{Name: "docs/rules.md", Data: []byte("核对发票抬头。")},
			{Name: "large.txt", Data: bytes.Repeat([]byte("a"), (256<<10)+1)},
			{Name: "scan.bin", Data: []byte{0, 1, 2}},
		})
	}
	publish(registry.SaveRequest{
		Type: "mcp", Slug: "agent-travel", Name: "Travel", Description: "出差申请", Version: "2.0", Visibility: "org",
		MCPEndpoint: "https://agent.example.test/mcp", MCPTransport: "streamable-http", MCPAuthScheme: "bearer",
		Tools: []registry.Tool{{Name: "list", Description: "查询", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}, nil)
	return k, r, reader, issued.Token, shared.ID, private.ID
}

func testAgentToolIntegration(t *testing.T, pool *pgxpool.Pool) {
	ctx := t.Context()
	k, r, reader, app, shared, private := setupAgentTools(t, pool)
	pub := publishing.New(repo.NewPublishingRepository(pool))
	cred, err := pub.Create(ctx, reader, publishing.CreateRequest{Name: "MCP fixture", Scopes: []string{"knowledge:search", "capabilities:read"}, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	auth := newTestAuthHandler(t, &fakeAuthFlow{}, &fakeSessionStore{session: domain.Session{UserID: reader}}, fakeUserResolver{user: domain.User{ID: reader}})
	h := NewCapabilityHubRouter(Handlers{
		Auth: auth, Knowledge: NewKnowledgeHandler(k), Registry: NewRegistryHandler(r),
		Publishing: NewPublishingHandler(pub), AgentAudit: repo.NewAgentAccessRepository(pool),
	})
	call := func(token, name, args, wantError string) json.RawMessage {
		t.Helper()
		req := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
		w := mcpPost(h, token, req)
		var body struct {
			Result struct {
				IsError           bool
				Content           []struct{ Text string }
				StructuredContent json.RawMessage
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Result.Content) != 1 {
			t.Fatal("invalid MCP result", name, w.Code)
		}
		res := body.Result
		text := res.Content[0].Text
		if wantError != "" {
			if !res.IsError || len(res.StructuredContent) > 0 || !strings.Contains(text, wantError) || !strings.Contains(text, "request_id=") {
				t.Fatal("expected safe error", name, wantError)
			}
		} else if res.IsError || len(res.StructuredContent) == 0 || text == "" {
			t.Fatal("expected tool success", name, text)
		}
		return res.StructuredContent
	}
	for _, token := range []string{app, cred.Token} {
		raw := call(token, "knowledge_list_bases", "{}", "")
		if !bytes.Contains(raw, []byte(shared)) || !bytes.Contains(raw, []byte(`"document_count":1`)) || bytes.Contains(raw, []byte(private)) || bytes.Contains(raw, []byte("members")) {
			t.Fatal("incorrect base visibility, count or member disclosure")
		}
		mixed := fmt.Sprintf(`{"query":"住宿报销上限","knowledge_base_ids":[%q,%q]}`, shared, private)
		call(token, "knowledge_search", mixed, "无权")
	}
	const query = `{"query":"住宿报销上限"}`
	var agent, direct, personal struct{ Matches []knowledge.Match }
	req := httptest.NewRequest("POST", "/api/v1/knowledge/search", strings.NewReader(fmt.Sprintf(`{"query":"住宿报销上限","knowledge_base_ids":[%q]}`, shared)))
	req.Header.Set("Authorization", "Bearer "+app)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &direct) != nil || len(direct.Matches) != 1 ||
		json.Unmarshal(call(app, "knowledge_search", query, ""), &agent) != nil || len(agent.Matches) != 1 ||
		json.Unmarshal(call(cred.Token, "knowledge_search", query, ""), &personal) != nil || len(personal.Matches) != 1 {
		t.Fatal("expected one authorized match for all three requests")
	}
	for _, m := range []knowledge.Match{agent.Matches[0], personal.Matches[0]} {
		if m.ChunkID != direct.Matches[0].ChunkID || m.Content != direct.Matches[0].Content || m.Locator != direct.Matches[0].Locator || m.VersionID != direct.Matches[0].VersionID || len(m.Images) != 1 {
			t.Fatal("result or citation differs from machine search")
		}
	}
	getImage := func(path string, want int) {
		t.Helper()
		image := httptest.NewRecorder()
		h.ServeHTTP(image, httptest.NewRequest("GET", path, nil))
		if image.Code != want || (image.Body.String() == "fixture image bytes") != (want == 200) {
			t.Fatal("image access", image.Code, want)
		}
	}
	userURL, appURL := personal.Matches[0].Images[0].URL, agent.Matches[0].Images[0].URL
	getImage(userURL, 200)
	getImage(appURL, 200)
	getImage(strings.Replace(userURL, "?user=", "?app=", 1), 401)
	getImage(strings.Replace(appURL, "?app=", "?user=", 1), 401)
	// The same authenticated user sees the same catalog over Session and MCP.
	catalog := httptest.NewRequest("GET", "/api/v1/catalog?q=agent-", nil)
	catalog.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "fixture"})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, catalog)
	var web, agentPage registry.Page
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &web) != nil || json.Unmarshal(call(cred.Token, "capability_search", `{"query":"agent-"}`, ""), &agentPage) != nil || len(web.Items) != 2 || len(agentPage.Items) != len(web.Items) {
		t.Fatal("catalog visibility mismatch", w.Code)
	}
	for i, c := range web.Items {
		if c.ID != agentPage.Items[i].ID || c.CurrentVersionID != agentPage.Items[i].CurrentVersionID {
			t.Fatal("catalog snapshot mismatch")
		}
	}
	call(cred.Token, "skill_get", `{"slug":"agent-hidden"}`, "不存在")
	call(cred.Token, "skill_get", `{"slug":"agent-travel"}`, "不存在")
	for _, file := range []string{"scan.bin", "large.txt", "../SKILL.md"} {
		call(cred.Token, "skill_get", fmt.Sprintf(`{"slug":"agent-handbook","file":%q}`, file), "相对路径")
	}
	raw := call(cred.Token, "skill_get", `{"slug":"agent-handbook"}`, "")
	var skill registry.PublishedSkill
	if json.Unmarshal(raw, &skill) != nil || skill.File != "SKILL.md" || !strings.Contains(skill.Content, "住宿报销") || len(skill.Attachments) != 3 || !skill.Attachments[0].Readable || skill.Attachments[1].Readable || skill.Attachments[2].Readable {
		t.Fatal("skill body or attachments missing")
	}
	raw = call(cred.Token, "skill_get", `{"slug":"agent-handbook","file":"docs/rules.md"}`, "")
	if json.Unmarshal(raw, &skill) != nil || skill.Content != "核对发票抬头。" {
		t.Fatal("wrong text attachment")
	}
	d, err := r.Published(ctx, reader, "agent-handbook")
	if err != nil || d.DownloadCount != 2 {
		t.Fatal("successful reads must count exactly once", err, d.DownloadCount)
	}
	var downloads int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='download' AND target_id=$1 AND detail->>'api_credential_id'=$2 AND request_id<>''`, d.ID, cred.ID).Scan(&downloads); err != nil || downloads != 2 {
		t.Fatal("missing credential-bound download audit", err, downloads)
	}
	var owner string
	if err = pool.QueryRow(ctx, `SELECT user_id FROM oauth_accounts WHERE provider_user_id=$1`, d.OwnerOpenID).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	d, err = r.Get(ctx, owner, "agent-handbook")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Act(ctx, owner, d.Slug, "offline", registry.ActionRequest{Revision: d.Revision, VersionID: d.CurrentVersionID, Reason: "fixture"}); err != nil {
		t.Fatal(err)
	}
	call(cred.Token, "skill_get", `{"slug":"agent-handbook"}`, "不存在")
	raw = call(cred.Token, "mcp_get", `{"slug":"agent-travel"}`, "")
	if !bytes.Contains(raw, []byte("https://agent.example.test/mcp")) || !bytes.Contains(raw, []byte("inputSchema")) || !bytes.Contains(raw, []byte(`"auth_scheme":"bearer"`)) {
		t.Fatal("MCP connection metadata missing")
	}
	for _, field := range []string{"token", "credential", "secret", "bundle_key", "allowlist", "owner_open_id", "created_by"} {
		if bytes.Contains(raw, []byte(field)) {
			t.Fatal("non-public MCP field", field)
		}
	}
	// The earlier personal calls consumed two requests. A new credential
	// cannot bypass the user's quota. Applications have their own limit.
	k.Quotas.Search.PerMinute = 2
	appActor, err := k.Authenticate(ctx, app)
	if err != nil {
		t.Fatal(err)
	}
	k.ApplicationQuotas = map[string]knowledge.Quotas{appActor.ApplicationID: knowledge.DefaultQuotas()}
	second, err := pub.Create(ctx, reader, publishing.CreateRequest{Name: "second", Scopes: []string{"knowledge:search"}, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	call(second.Token, "knowledge_search", query, "60 秒")
	call(app, "knowledge_search", query, "")
	if err = pub.Revoke(ctx, reader, cred.ID); err != nil {
		t.Fatal(err)
	}
	getImage(userURL, 401)
	getImage(appURL, 200)
	if err = k.Repo.DeleteDocument(ctx, knowledge.Principal{UserID: owner}, direct.Matches[0].DocumentID); err != nil {
		t.Fatal(err)
	}
	getImage(appURL, 404)
}
