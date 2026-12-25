package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/publishing"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/migrations"
)

func agentTestDB(t *testing.T) (*sql.DB, *pgxpool.Pool) {
	t.Helper()
	if os.Getenv("KNOWLEDGE_TEST_DISPOSABLE") != "1" {
		t.Skip("isolated database writes not requested")
	}
	u, err := url.Parse(os.Getenv("KNOWLEDGE_TEST_DATABASE_URL"))
	if err != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" && u.Hostname() != "::1") {
		t.Fatal("requires a local disposable PostgreSQL")
	}
	ctx := t.Context()
	u.Path = "/postgres"
	admin, err := repo.OpenDatabase(u.String(), "")
	if err != nil {
		t.Fatal("cannot open disposable PostgreSQL")
	}
	t.Cleanup(func() { admin.Close() })
	name := "hub_agent_it_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.ExecContext(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		if _, err := admin.ExecContext(c, `DROP DATABASE "`+name+`" WITH (FORCE)`); err != nil {
			t.Error(err)
		}
	})
	u.Path = "/" + name
	db, err := repo.OpenDatabase(u.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	goose.SetBaseFS(migrations.EmbedMigrations)
	t.Setenv("EMBEDDING_DIM", "4")
	if err = goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err = goose.UpContext(ctx, db, "."); err != nil {
		t.Fatal(err)
	}
	pool, err := repo.NewPool(ctx, u.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return db, pool
}

func agentTestRouter(pool *pgxpool.Pool, k *knowledge.Service, r *registry.Service) (http.Handler, *publishing.Service) {
	pub := publishing.New(repo.NewPublishingRepository(pool))
	return NewCapabilityHubRouter(Handlers{Auth: NewDisabledAuthHandler(), Registry: NewRegistryHandler(r), Knowledge: NewKnowledgeHandler(k), Publishing: NewPublishingHandler(pub), AgentAudit: repo.NewAgentAccessRepository(pool)}), pub
}

func TestAgentAccessIntegration(t *testing.T) {
	db, pool := agentTestDB(t)
	ctx := t.Context()
	if err := goose.DownToContext(ctx, db, ".", 27); err != nil {
		t.Fatal(err)
	}
	var reverted bool
	if err := db.QueryRowContext(ctx, `SELECT to_regclass('agent_access_audit') IS NULL AND NOT EXISTS (
   SELECT 1 FROM pg_constraint WHERE conrelid='publishing_credentials'::regclass AND pg_get_constraintdef(oid) LIKE '%knowledge:search%')`).Scan(&reverted); err != nil || !reverted {
		t.Fatal("0028 rollback", err)
	}
	if err := goose.UpContext(ctx, db, "."); err != nil {
		t.Fatal(err)
	}

	k := knowledge.New(repo.NewKnowledgeRepository(pool, nil), nil, &knowledgeFixtureEmbedder{}, 0.5)
	h, pub := agentTestRouter(pool, k, registry.New(repo.NewRegistryRepository(pool), nil))
	user := uuid.NewString()
	if _, err := pool.Exec(ctx, `WITH u AS (INSERT INTO users(id) VALUES($1) RETURNING id)
 INSERT INTO oauth_accounts(user_id,provider,provider_user_id,tenant_key,access_token_encrypted,access_token_expires_at)
 SELECT id,'feishu','ou_'||id,'fixture',decode('00','hex'),now()+interval '1 hour' FROM u`, user); err != nil {
		t.Fatal(err)
	}
	issue := func(scopes ...string) publishing.Issued {
		t.Helper()
		token, err := pub.Create(ctx, user, publishing.CreateRequest{Name: "Agent integration", Scopes: scopes, ExpiresAt: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	read := issue("capabilities:read")
	search := issue("knowledge:search")
	both := issue("knowledge:search", "capabilities:read")
	var app string
	if err := pool.QueryRow(ctx, `INSERT INTO knowledge_applications(name,owner_user_id) VALUES ('fixture',$1) RETURNING id::text`, user).Scan(&app); err != nil {
		t.Fatal(err)
	}
	machine, err := k.Rotate(ctx, knowledge.Principal{UserID: user}, app)
	if err != nil {
		t.Fatal(err)
	}
	checkTools := func(token string, want ...string) {
		t.Helper()
		w := mcpPost(h, token, listToolsRequest)
		var data struct {
			Result struct{ Tools []struct{ Name string } }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &data) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		var got []string
		for _, t := range data.Result.Tools {
			got = append(got, t.Name)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatal("unexpected tools", got)
		}
	}
	checkTools(read.Token, "capability_search", "mcp_get", "skill_get")
	checkTools(machine.Token, "knowledge_list_bases", "knowledge_search")
	checkTools(search.Token, "knowledge_list_bases", "knowledge_search")
	checkTools(both.Token, "capability_search", "knowledge_list_bases", "knowledge_search", "mcp_get", "skill_get")
	if err := goose.DownToContext(ctx, db, ".", 27); err == nil || !strings.Contains(err.Error(), "knowledge:search") {
		t.Fatal("0028 should protect credentials", err)
	}
	for _, tt := range []struct{ token, name, expect string }{
		{read.Token, "knowledge_search", `"code":-32602`},
		{machine.Token, "skill_get", `"code":-32602`},
		{machine.Token, "knowledge_search", `"isError":true`},
		{read.Token, "capability_search", `"structuredContent"`},
	} {
		w := mcpPost(h, tt.token, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"`+tt.name+`","arguments":{"query":"audit-canary"}}}`)
		if !strings.Contains(w.Body.String(), tt.expect) || strings.Contains(w.Body.String(), "audit-canary") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	var total, denied, queries, success, apps int
	err = pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER(WHERE status=403),count(*) FILTER(WHERE a::text LIKE '%audit-canary%'),
 count(*) FILTER(WHERE tool='capability_search' AND status=200 AND user_id=$1 AND credential_id=$2 AND result_count=0),
	count(*) FILTER(WHERE application_id=$3 AND principal_kind='app' AND tool IN ('knowledge_search','skill_get'))
 FROM agent_access_audit a WHERE request_id='agent-access-test'`, user, read.ID, app).Scan(&total, &denied, &queries, &success, &apps)
	if err != nil || total != 4 || denied != 3 || queries != 0 || success != 1 || apps != 2 {
		t.Fatal("tool audits", total, denied, queries, success, apps, err)
	}
	if err := pub.Revoke(ctx, user, read.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE publishing_credentials SET created_at=now()-interval '2 days',expires_at=now()-interval '1 day' WHERE id=$1`, search.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE knowledge_credentials SET revoked_at=now() WHERE application_id=$1`, app); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{read.Token, search.Token, machine.Token} {
		w := mcpPost(h, token, listToolsRequest)
		if w.Code != 401 || w.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Fatal("stale credential", w.Code)
		}
	}
	t.Run("tools", func(t *testing.T) { testAgentToolIntegration(t, pool) })
}
