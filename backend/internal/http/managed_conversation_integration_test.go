package http

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/zenith-wang/it-wiki/backend/internal/agent"
	"github.com/zenith-wang/it-wiki/backend/internal/agentmodel"
	"github.com/zenith-wang/it-wiki/backend/internal/auth"
	"github.com/zenith-wang/it-wiki/backend/internal/domain"
	fb "github.com/zenith-wang/it-wiki/backend/internal/feishubot"
	"github.com/zenith-wang/it-wiki/backend/internal/playground"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

type conversationGateway struct {
	managedFeishuGateway
	sent chan string
}

func (g *conversationGateway) Reply(ctx context.Context, app, secret, id, text string) error {
	select {
	case g.sent <- id + ":" + text:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Run a real River worker through the HTTP handler's managed delivery adapter.
// Only Feishu and the model are fixtures. The model echoes the user history it
// was actually sent so that cross-user leaks cannot appear as successful calls.
func TestManagedAgentConversation(t *testing.T) {
	_, pool := agentTestDB(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, reg, admin, _, _, _ := setupAgentTools(t, pool)
	check(repo.NewRegistryRepository(pool).BootstrapAdmin(ctx, "ou_"+admin))
	protector, err := auth.NewAESGCMProtector(bytes.Repeat([]byte{7}, 32))
	check(err)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []playground.Message }
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			w.WriteHeader(400)
			return
		}
		var questions []string
		for _, msg := range body.Messages {
			if msg.Role == "user" {
				questions = append(questions, msg.Content)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\ndata: [DONE]\n\n", strings.Join(questions, "+"))
	}))
	defer upstream.Close()
	client, err := playground.NewHTTPClient(upstream.URL)
	check(err)
	models := agentmodel.New(repo.NewAgentModels(pool), protector, client)
	profile, err := models.Create(ctx, admin, agentmodel.CreateRequest{Name: "测试模型", Model: "test-model", Protocol: "openai", APIKey: "model-fixture", BaseURL: upstream.URL, MaxConcurrency: 2})
	check(err)
	agents := repo.NewManagedAgents(pool, true)
	cfg := agent.Config{Name: "库存助手", Instructions: "根据库存信息回答", ModelID: profile.ID, MemoryTurns: 2, MaxTokens: 1024}
	for i, action := range []string{"create", "submit", "approve", "start"} {
		check(agents.Change(ctx, admin, agent.Change{Slug: "stock", Action: action, Revision: int64(i), Draft: cfg}))
	}

	rm, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	check(err)
	_, err = rm.Migrate(ctx, rivermigrate.DirectionUp, nil)
	check(err)
	var rc *river.Client[pgx.Tx]
	store := repo.NewFeishuBots(pool, protector, func(c context.Context, tx pgx.Tx, j fb.Job) error {
		_, e := rc.InsertTx(c, tx, j, nil)
		return e
	})
	gateway := &conversationGateway{sent: make(chan string, 16)}
	s := &fb.Service{Store: store, Gateway: gateway}
	memory := repo.NewAgentMemory(pool, protector)
	handler := NewManagedAgentHandler(agents, agent.Runtime{Models: models, Memory: memory}, reg, nil).WithFeishu(s)
	hash := sha256.Sum256([]byte("csrf"))
	ah := newTestAuthHandler(t, &fakeAuthFlow{}, &fakeSessionStore{session: domain.Session{UserID: admin, CSRFTokenHash: hash[:]}}, fakeUserResolver{user: domain.User{ID: admin}})
	router := NewCapabilityHubRouter(Handlers{Auth: ah, Registry: NewRegistryHandler(reg), Agents: handler})
	call := func(method, path, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/agents/stock/"+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "test"})
		req.Header.Set("Origin", "https://app.example.test")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(CSRFHeaderName, "csrf")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status || strings.Contains(w.Body.String(), "fixture-secret") {
			t.Fatalf("unexpected response to %s %s: %d", method, path, w.Code)
		}
		return w.Body.String()
	}
	call("POST", "feishu", `{"appId":"cli_stock","appSecret":"fixture-secret-1","allowGroups":true,"enabled":true}`, 204)
	if !strings.Contains(call("GET", "feishu", "", 200), "cli_stock") {
		t.Fatal("missing binding")
	}
	workers := river.NewWorkers()
	river.AddWorker(workers, &fb.Worker{Service: s})
	rc, err = river.NewClient(riverpgxv5.New(pool), &river.Config{Workers: workers, Queues: map[string]river.QueueConfig{fb.Queue: {MaxWorkers: 2}}})
	check(err)
	check(rc.Start(ctx))
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		check(rc.Stop(stop))
	}()
	bindings, err := store.Claim(ctx, "fixture")
	check(err)
	if len(bindings) != 1 {
		t.Fatal("missing connection")
	}
	ask := func(id, user, chat, text, want string) {
		t.Helper()
		check(store.Accept(ctx, "fixture", bindings[0], fb.Message{MessageID: id, ChatID: chat, SenderID: user, ChatType: "group", Text: text}))
		select {
		case got := <-gateway.sent:
			if got != id+":"+want {
				t.Fatalf("%s: unexpected context %s", id, got)
			}
		case <-time.After(6 * time.Second):
			t.Fatal("delivery timed out", id)
		}
	}
	ask("m1", "a", "room", "订单甲", "订单甲")
	var scope string
	var ciphertext []byte
	check(pool.QueryRow(ctx, "SELECT scope_hash,ciphertext FROM agent_memory").Scan(&scope, &ciphertext))
	if len(ciphertext) == 0 || bytes.Contains(ciphertext, []byte("订单甲")) {
		t.Fatal("memory not encrypted")
	}
	lease, err := memory.Begin(ctx, scope)
	check(err)
	if _, err := memory.Begin(ctx, scope); !errors.Is(err, agent.ErrConversationBusy) {
		t.Fatal("lost lease exclusion", err)
	}
	check(memory.Release(ctx, lease))
	ask("m2", "b", "room", "订单乙", "订单乙")
	ask("m3", "a", "other", "其他群", "其他群")
	ask("m4", "a", "room", "发货", "订单甲+发货")
	ask("m5", "a", "room", "物流", "订单甲+发货+物流")
	ask("m6", "a", "room", "快递", "发货+物流+快递")
	ask("m7", "a", "room", "/reset", "已清空当前会话的记忆。")
	ask("m8", "a", "room", "新问题", "新问题")
	ask("m9", "b", "room", "继续", "订单乙+继续")
	_, err = pool.Exec(ctx, "UPDATE agent_memory SET expires_at=now()-interval '1 second'")
	check(err)
	ask("m10", "b", "room", "过期", "过期")
	call("POST", "test", `{"revision":4,"input":"试运行","conversationId":"trial"}`, 200)
	if !strings.Contains(call("POST", "test", `{"revision":4,"input":"追问","conversationId":"trial"}`, 200), "试运行+追问") {
		t.Fatal("lost trial history")
	}
	call("POST", "test", `{"revision":4,"input":"错误","conversationId":"invalid id"}`, 400)
	call("POST", "test", `{"revision":4,"reset":true,"conversationId":"trial"}`, 200)
	if strings.Contains(call("POST", "test", `{"revision":4,"input":"新问题","conversationId":"trial"}`, 200), "追问") {
		t.Fatal("reset retained history")
	}
	var audited int
	check(pool.QueryRow(ctx, `SELECT count(*) FROM managed_agent_invocations WHERE channel='feishu_managed' AND status=200 AND version=1 AND request_id<>''`).Scan(&audited))
	if audited != 10 {
		t.Fatal("missing managed invocation audits", audited)
	}
}
