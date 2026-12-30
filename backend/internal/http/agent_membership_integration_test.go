package http

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/agent"
	"github.com/zenith-wang/it-wiki/backend/internal/agentbot"
	"github.com/zenith-wang/it-wiki/backend/internal/agenttool"
	"github.com/zenith-wang/it-wiki/backend/internal/directory"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

func agentRoleFixture(t *testing.T, pool *pgxpool.Pool) (admin, owner string) {
	t.Helper()
	admin, owner = uuid.NewString(), uuid.NewString()
	for _, user := range []string{admin, owner} {
		_, err := pool.Exec(t.Context(), `WITH u AS (INSERT INTO users(id) VALUES ($1) RETURNING id)
			INSERT INTO oauth_accounts(user_id,provider,provider_user_id,tenant_key,access_token_encrypted,access_token_expires_at,scopes)
			SELECT id,'feishu','ou_'||id,'fixture',decode('00','hex'),now()+interval '1 hour',$2 FROM u`,
			user, directory.RequiredScopes)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.NewRegistryRepository(pool).BootstrapAdmin(t.Context(), "ou_"+admin); err != nil {
		t.Fatal(err)
	}
	return admin, owner
}

type agentMembershipFunc func(context.Context, string) error

func (f agentMembershipFunc) EnsureMembership(ctx context.Context, user string) error {
	return f(ctx, user)
}

func TestAgentDepartmentMembershipIntegration(t *testing.T) {
	_, pool := agentTestDB(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	admin, owner := agentRoleFixture(t, pool)
	market := registry.New(repo.NewRegistryRepository(pool), nil)
	published, err := market.Save(ctx, admin, "", registry.SaveRequest{
		Type: "mcp", Name: "仓库", Slug: "warehouse", Description: "库存查询", Version: "1",
		Visibility: "department", Department: "物流", DepartmentID: "od_warehouse",
		MCPTransport: "streamable-http", MCPAuthScheme: "none", MCPEndpoint: "https://warehouse.example.test/mcp",
		Tools: []registry.Tool{{Name: "stock", InputSchema: json.RawMessage(`{"type":"object"}`)}},
	}, nil)
	check(err)
	for _, action := range []string{"submit", "approve"} {
		published, err = market.Act(ctx, admin, published.Slug, action, registry.ActionRequest{
			VersionID: published.DraftVersionID, Revision: published.Revision,
		})
		check(err)
	}
	ref := agenttool.Ref{VersionID: published.CurrentVersionID, Name: "stock"}
	tools := repo.NewAgentTools(pool)
	check(tools.Save(ctx, admin, ref, true, 0, func(agenttool.Record) ([]byte, error) { return nil, nil }))
	if rows, _, err := tools.Catalog(ctx, owner); err != nil || len(rows) != 0 {
		t.Fatal("department tool visible without membership", err)
	}
	model := uuid.NewString()
	_, err = pool.Exec(ctx, `INSERT INTO agent_model_profiles
		(id,name,protocol,base_url,model,key_ciphertext,max_concurrency)
		VALUES($1,'fixture','openai','https://model.example.test','fixture',decode('00','hex'),1)`, model)
	check(err)
	accounts := repo.NewAuthRepository(pool)
	account, err := accounts.FeishuAccount(ctx, owner)
	check(err)
	expire := func() {
		t.Helper()
		check(accounts.SaveMembership(ctx, account.ID, []string{"od_warehouse"}, time.Now().Add(-time.Hour)))
	}
	var calls int
	var refreshError error
	var onRefresh func()
	departments := []string{"od_warehouse"}
	refresh := agentMembershipFunc(func(ctx context.Context, user string) error {
		calls++
		if user != owner {
			t.Fatal("authority must come from the agent owner")
		}
		// A remote directory request must not hold an Agent or grant lock.
		_, err := pool.Exec(ctx, `SELECT id FROM managed_agents FOR UPDATE NOWAIT`)
		check(err)
		_, err = pool.Exec(ctx, `SELECT version_id FROM agent_tool_grants FOR UPDATE NOWAIT`)
		check(err)
		if onRefresh != nil {
			onRefresh()
		}
		if refreshError != nil {
			return refreshError
		}
		return accounts.SaveMembership(ctx, account.ID, departments, time.Now().Add(time.Hour))
	})
	tools.WithMembership(refresh)
	agents := repo.NewManagedAgents(pool, false).WithMembership(refresh)
	if rows, _, err := tools.Catalog(ctx, owner); err != nil || len(rows) != 1 || rows[0].Ref != ref {
		t.Fatal("catalog did not refresh membership", err)
	}
	create := agent.Change{Slug: "stock", Action: "create", Draft: agent.Config{
		Name: "库存", Instructions: "按编号查询", ModelID: model, MaxTokens: 256, Tools: []agenttool.Ref{ref},
	}}
	expire()
	check(agents.Change(ctx, owner, create))
	expire()
	id, cfg, err := agents.Draft(ctx, admin, create.Slug, 1)
	check(err)
	check(agents.Change(ctx, owner, agent.Change{Slug: create.Slug, Action: "submit", Revision: 1}))
	expire()
	approve := agent.Change{Slug: create.Slug, Action: "approve", Revision: 2}
	check(agents.Change(ctx, admin, approve))
	expire()
	for range 2 {
		if rows, err := tools.Resolve(ctx, id, cfg.Tools); err != nil || len(rows) != 1 || rows[0].Ref != ref {
			t.Fatal("runtime resolution failed", err)
		}
	}
	if calls != 5 {
		t.Fatalf("unexpected refreshes with a warm membership cache: %d", calls)
	}

	expire()
	refreshError = errors.New("directory unavailable")
	if _, err := tools.Resolve(ctx, id, cfg.Tools); !errors.Is(err, agenttool.ErrUnavailable) {
		t.Fatal("runtime accepted stale membership", err)
	}
	refreshError = nil
	departments = []string{"od_other"}
	start := agent.Change{Slug: create.Slug, Action: "start", Revision: 3}
	if err := agents.Change(ctx, admin, start); !errors.Is(err, agenttool.ErrUnavailable) {
		t.Fatal("admin bypassed owner's department restriction", err)
	}
	if _, err := tools.Resolve(ctx, id, cfg.Tools); !errors.Is(err, agenttool.ErrUnavailable) || calls != 7 {
		t.Fatal("unexpected access or repeated refresh for a different department", err, calls)
	}

	// An edit during the directory fetch must fence the stale request.
	expire()
	departments = []string{"od_warehouse"}
	onRefresh = func() {
		check(agents.Change(ctx, owner, agent.Change{Slug: create.Slug, Action: "offline", Revision: 3}))
	}
	if err := agents.Change(ctx, admin, start); !errors.Is(err, agent.ErrConflict) {
		t.Fatal("ignored concurrent change during refresh", err)
	}
}

func TestAgentBotAdminRevocationIntegration(t *testing.T) {
	_, pool := agentTestDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	admin, owner := agentRoleFixture(t, pool)
	if _, err := pool.Exec(ctx, `INSERT INTO managed_agents(slug,owner_user_id,draft,status,published_version,is_live)
		VALUES ('parts',$1,'{}','published',1,true)`, owner); err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `UPDATE platform_profiles SET is_admin=false WHERE open_id=$1`, "ou_"+admin); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		bots := agentbot.New(repo.NewAgentBots(pool))
		_, err := bots.Issue(ctx, admin, "parts", agentbot.IssueRequest{Channel: "feishu", BotID: "cli_parts", Name: "备件"})
		done <- err
	}()
	// Observe the actual blocker instead of assuming a scheduling delay.
	for {
		var waiting bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE NOT granted
			AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done:
			t.Fatal("issuance did not wait for an in-flight role change", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if _, err := tx.Exec(ctx, `SELECT id FROM managed_agents WHERE slug='parts' FOR UPDATE NOWAIT`); err != nil {
		t.Fatal("locked agent before role", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, agentbot.ErrForbidden) {
		t.Fatal("issuance ignored admin revocation", err)
	}
	var leaked bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_bot_credentials)
		OR EXISTS (SELECT 1 FROM audit_log WHERE action='agent.credential.issue')`).Scan(&leaked); err != nil || leaked {
		t.Fatal("unexpected issued credential or success audit", err)
	}
}
