package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/zenith-wang/it-wiki/backend/internal/agent"
	"github.com/zenith-wang/it-wiki/backend/internal/auth"
	fb "github.com/zenith-wang/it-wiki/backend/internal/feishubot"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

type managedFeishuGateway struct {
	verifyCalls int
	listen      func(context.Context, string, string, string, func(), func(context.Context, fb.Message) error) error
	replies     []string
}

func (g *managedFeishuGateway) Verify(_ context.Context, appID, secret string) (string, error) {
	g.verifyCalls++
	if appID != "cli_stock" || !strings.HasPrefix(secret, "fixture-secret-") {
		return "", errors.New("invalid test credentials")
	}
	return "ou_stock", nil
}

func (g *managedFeishuGateway) Listen(ctx context.Context, appID, secret, openID string, ready func(), accept func(context.Context, fb.Message) error) error {
	return g.listen(ctx, appID, secret, openID, ready, accept)
}

func (g *managedFeishuGateway) Reply(ctx context.Context, appID, secret, messageID, output string) error {
	g.replies = append(g.replies, messageID+":"+output)
	if appID != "cli_stock" || secret != "fixture-secret-1" {
		return errors.New("unexpected reply credentials")
	}
	return ctx.Err()
}

// Use real River insertion inside the repository transaction. Drive the worker
// synchronously to exercise revocation at the exact model/reply boundary.
func TestManagedAgentFeishuIntegration(t *testing.T) {
	_, pool := agentTestDB(t)
	ctx := t.Context()
	assert := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		assert(err, nil)
	}
	admin, owner, aid := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, id := range []string{admin, owner} {
		exec(`WITH u AS (INSERT INTO users(id) VALUES ($1) RETURNING id)
			INSERT INTO oauth_accounts(user_id,provider,provider_user_id,tenant_key,access_token_encrypted,access_token_expires_at)
			SELECT id,'feishu','ou_'||id,'fixture',decode('00','hex'),now()+interval '1 hour' FROM u`, id)
	}
	assert(repo.NewRegistryRepository(pool).BootstrapAdmin(ctx, "ou_"+admin), nil)
	exec(`INSERT INTO managed_agents(id,slug,owner_user_id,draft,status,is_live,running,published_version)
		VALUES ($1,'stock',$2,'{}','published',true,true,1),(gen_random_uuid(),'another',$2,'{}','draft',false,false,0)`, aid, owner)
	protector, err := auth.NewAESGCMProtector(bytes.Repeat([]byte{3}, 32))
	assert(err, nil)
	rm, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	assert(err, nil)
	_, err = rm.Migrate(ctx, rivermigrate.DirectionUp, nil)
	assert(err, nil)
	g := &managedFeishuGateway{}
	s := &fb.Service{Gateway: g}
	worker := &fb.Worker{Service: s}
	workers := river.NewWorkers()
	river.AddWorker(workers, worker)
	rc, err := river.NewClient(riverpgxv5.New(pool), &river.Config{Workers: workers, Queues: map[string]river.QueueConfig{fb.Queue: {MaxWorkers: 1}}})
	assert(err, nil)
	fail := errors.New("abort after insertion")
	var abort atomic.Bool
	store := repo.NewFeishuBots(pool, protector, func(c context.Context, tx pgx.Tx, job fb.Job) error {
		_, err := rc.InsertTx(c, tx, job, nil)
		if err == nil && abort.Swap(false) {
			return fail
		}
		return err
	})
	s.Store = store
	yes, no := true, false
	in := fb.Input{AppID: "cli_stock", Secret: "fixture-secret-1", Enabled: &yes, AllowGroups: &no}
	assert(s.Save(ctx, owner, "stock", "", in, false), agent.ErrForbidden)
	assert(s.Save(registry.WithCredentialID(ctx, uuid.NewString()), admin, "stock", "", in, false), agent.ErrForbidden)
	if g.verifyCalls != 0 {
		t.Fatal("unauthorized caller triggered credential verification")
	}
	bad := in
	bad.Secret = "wrong"
	assert(s.Save(ctx, admin, "stock", "", bad, false), fb.ErrVerify)
	assert(s.Save(ctx, admin, "stock", "", in, false), nil)
	assert(s.Save(ctx, admin, "another", "", in, false), fb.ErrConflict)
	settings := func() fb.Settings {
		t.Helper()
		rows, e := store.List(ctx, admin, "stock")
		assert(e, nil)
		raw, _ := json.Marshal(rows)
		if len(rows) != 1 || bytes.Contains(raw, []byte("fixture-secret")) || bytes.Contains(raw, []byte("ou_stock")) {
			t.Fatal("unsafe or missing bot metadata")
		}
		return rows[0]
	}
	initial := settings()
	var cipher []byte
	assert(pool.QueryRow(ctx, `SELECT secret_ciphertext FROM agent_feishu_bots WHERE id=$1`, initial.ID).Scan(&cipher), nil)
	if len(cipher) == 0 || bytes.Contains(cipher, []byte(in.Secret)) {
		t.Fatal("app secret not encrypted")
	}
	_, err = store.List(ctx, owner, "stock")
	assert(err, agent.ErrForbidden)

	message := fb.Message{MessageID: "om_1", ChatID: "oc_room", SenderID: "ou_user", Text: "content-canary", ChatType: "p2p"}
	group := message
	group.ChatType, group.MessageID = "group", "om_group"
	count := func(want int) {
		t.Helper()
		var inbox, jobs, valid int
		assert(pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM agent_feishu_inbox),count(*),
			count(*) FILTER(WHERE r.max_attempts=1 AND r.queue=$1 AND EXISTS(
				SELECT 1 FROM agent_feishu_inbox i WHERE r.args=jsonb_build_object('id',i.id)))
			FROM river_job r WHERE r.kind='agent_feishu_v1'`, fb.Queue).Scan(&inbox, &jobs, &valid), nil)
		if inbox != want || jobs != want || valid != want {
			t.Fatal("inbox and metadata-only River jobs diverged", inbox, jobs, valid, want)
		}
	}
	// A second replica cannot take the live connection, and cancellation must
	// release it promptly. Group delivery is opt-in at the listener and in SQL.
	connected := make(chan struct{}, 2)
	g.listen = func(c context.Context, app, secret, openID string, ready func(), accept func(context.Context, fb.Message) error) error {
		if app != in.AppID || secret != in.Secret || openID != "ou_stock" {
			t.Error("wrong bot credentials")
		}
		ready()
		if err := accept(c, group); err != nil {
			t.Error(err)
		}
		connected <- struct{}{}
		<-c.Done()
		return c.Err()
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	stopped := make(chan struct{})
	go func() { defer close(stopped); s.Run(child) }()
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("managed bot did not connect")
	}
	if settings().Status != "connected" {
		t.Fatal("listener not marked connected")
	}
	claim := func(want int) fb.Binding {
		t.Helper()
		claimed, e := store.Claim(ctx, "replica-b")
		assert(e, nil)
		if len(claimed) != want {
			t.Fatal("wrong number of leased bots", len(claimed), want)
		}
		if want == 0 {
			return fb.Binding{}
		}
		return claimed[0]
	}
	claim(0)
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("listener failed to release lease")
	}
	b := claim(1)
	accept := func(m fb.Message) error { return store.Accept(ctx, "replica-b", b, m) }
	assert(accept(group), nil)
	assert(store.Accept(ctx, "stale-replica", b, message), nil)
	exec(`UPDATE managed_agents SET running=false WHERE id=$1`, aid)
	assert(accept(message), nil)
	exec(`UPDATE managed_agents SET running=true WHERE id=$1`, aid)
	abort.Store(true)
	assert(accept(message), fail)
	count(0)
	results := make(chan error, 4)
	for range cap(results) {
		go func() { results <- accept(message) }()
	}
	for range cap(results) {
		assert(<-results, nil)
	}
	count(1)
	latest := func() int64 {
		t.Helper()
		var id int64
		var ciphertext []byte
		assert(pool.QueryRow(ctx, `SELECT id,ciphertext FROM agent_feishu_inbox ORDER BY id DESC LIMIT 1`).Scan(&id, &ciphertext), nil)
		if len(ciphertext) == 0 || bytes.Contains(ciphertext, []byte(message.Text)) {
			t.Fatal("pending payload not encrypted")
		}
		return id
	}
	first := latest()
	next := message
	next.MessageID = "om_2"
	assert(accept(next), nil)
	second := latest()
	_, err = store.Load(ctx, second)
	assert(err, fb.ErrQueued)
	work := func(c context.Context, id int64, outcome string) {
		t.Helper()
		err := worker.Work(c, &river.Job[fb.Job]{Args: fb.Job{ID: id}})
		if err != nil && outcome != "failed" {
			t.Fatal(err)
		}
		var clean bool
		assert(pool.QueryRow(ctx, `SELECT outcome=$2 AND octet_length(ciphertext)=0 FROM agent_feishu_inbox WHERE id=$1`, id, outcome).Scan(&clean), nil)
		if !clean {
			t.Fatal("unexpected job status or retained message", outcome)
		}
	}
	s.Invoke = func(c context.Context, d fb.Delivery, guard func(context.Context) error) (string, error) {
		if d.AgentID != aid || d.Version != 1 || d.Message != message || d.Scope == "" || guard(c) != nil {
			t.Fatal("wrong invocation scope")
		}
		return "ok", nil
	}
	work(ctx, first, "replied")
	assert(accept(message), nil)
	count(2)
	if len(g.replies) != 1 || g.replies[0] != "om_1:ok" {
		t.Fatal("unexpected reply")
	}
	exec(`UPDATE managed_agents SET published_version=2 WHERE id=$1`, aid)
	work(ctx, second, "dropped")

	rotate := fb.Input{Revision: initial.Revision, Secret: "fixture-secret-2", Enabled: &yes, AllowGroups: &yes}
	assert(s.Save(ctx, admin, "stock", b.ID, rotate, false), nil)
	assert(s.Save(ctx, admin, "stock", b.ID, rotate, false), fb.ErrConflict)
	assert(accept(group), nil)
	count(2)
	b = claim(1)
	if b.Secret != rotate.Secret || !b.AllowGroups || b.Revision == initial.Revision {
		t.Fatal("live credentials or group settings stale")
	}
	assert(accept(group), nil)
	count(3)
	s.Invoke = func(c context.Context, d fb.Delivery, guard func(context.Context) error) (string, error) {
		if d.Message != group || d.Version != 2 {
			t.Fatal("wrong group delivery")
		}
		assert(s.Save(ctx, admin, "stock", d.ID, fb.Input{Revision: d.Revision, Enabled: &no, AllowGroups: &yes}, false), nil)
		assert(guard(c), fb.ErrStale)
		return "must not be sent", nil
	}
	work(ctx, latest(), "dropped")
	claim(0)
	disabled := settings()
	if disabled.Status != "disabled" {
		t.Fatal("bot still enabled")
	}
	assert(s.Save(ctx, admin, "stock", b.ID, fb.Input{Revision: disabled.Revision, Enabled: &yes, AllowGroups: &no}, false), nil)
	b = claim(1)
	next.MessageID = "om_cancel"
	assert(accept(next), nil)
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	s.Invoke = func(c context.Context, d fb.Delivery, guard func(context.Context) error) (string, error) {
		stop()
		return "", c.Err()
	}
	work(runCtx, latest(), "failed")
	next.MessageID = "om_remove"
	assert(accept(next), nil)
	removeID := latest()
	assert(s.Save(ctx, admin, "stock", b.ID, fb.Input{Revision: b.Revision}, true), nil)
	work(ctx, removeID, "dropped")
	claim(0)
	if len(g.replies) != 1 {
		t.Fatal("cancelled or revoked delivery leaked a reply")
	}
	var actions, unsafe int
	assert(pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE actor_open_id<>$1 OR target_id<>$2
		OR detail::text LIKE '%fixture-secret%' OR detail::text LIKE '%content-canary%')
		FROM audit_log WHERE action LIKE 'agent.feishu.%'`, "ou_"+admin, aid).Scan(&actions, &unsafe), nil)
	if actions != 5 || unsafe != 0 {
		t.Fatal("wrong or unsafe management audit", actions, unsafe)
	}
}
