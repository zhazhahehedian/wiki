package http

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/zenith-wang/it-wiki/backend/internal/agent"
	"github.com/zenith-wang/it-wiki/backend/internal/agentbot"
	"github.com/zenith-wang/it-wiki/backend/internal/agentmodel"
	"github.com/zenith-wang/it-wiki/backend/internal/agenttool"
	"github.com/zenith-wang/it-wiki/backend/internal/auth"
	"github.com/zenith-wang/it-wiki/backend/internal/domain"
	"github.com/zenith-wang/it-wiki/backend/internal/domain/ports"
	"github.com/zenith-wang/it-wiki/backend/internal/infra/storage"
	"github.com/zenith-wang/it-wiki/backend/internal/mcphost"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
	"github.com/zenith-wang/it-wiki/backend/internal/playground"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
)

const hostSchema = `{"type":"object","properties":{"sku":{"type":"string","enum":["A","B"]}},"required":["sku"],"additionalProperties":false}`

type fixtureNode struct{}

func (fixtureNode) Request(_ context.Context, action string, s mcpnode.Spec, input io.Reader) (mcpnode.Result, error) {
	if !s.Valid() {
		return mcpnode.Result{}, mcpnode.ErrInvalid
	}
	if action == "deploy" {
		b, e := io.ReadAll(input)
		if e != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != s.SHA256 {
			return mcpnode.Result{}, mcpnode.ErrInvalid
		}
	}
	if action == "call" {
		var in mcpnode.Input
		if json.NewDecoder(input).Decode(&in) != nil {
			return mcpnode.Result{}, mcpnode.ErrInvalid
		}
		return mcpnode.Result{Text: map[string]string{"stock": "库存 16", "location": "库位 A-01"}[in.Name]}, nil
	}
	return mcpnode.Result{Running: true, Tools: []mcpnode.Tool{{Name: "stock", InputSchema: json.RawMessage(hostSchema)}, {Name: "location", InputSchema: json.RawMessage(hostSchema)}}}, nil
}
func TestMCPHostedIntegration(t *testing.T) {
	t.Run("lifecycle", func(t *testing.T) {
		var zipbuf bytes.Buffer
		z := zip.NewWriter(&zipbuf)
		f, err := z.Create("server")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte("fixture")); err != nil {
			t.Fatal(err)
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		testHosted(t, fixtureNode{}, "stdio", zipbuf.Bytes())
	})
}

// Opt-in only. Use a dedicated runner and the two locally built warehouse
// examples. Never read application node configuration or business credentials.
func TestMCPHostedDocker(t *testing.T) {
	dir := os.Getenv("MCP_TEST_DIR")
	if dir == "" {
		t.Skip("requires an isolated Docker runner")
	}
	n, err := mcpnode.NewClient("unix://"+filepath.Join(dir, "runner.sock"), os.Getenv("MCP_TEST_TOKEN"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, transport := range []string{"stdio", "streamable-http"} {
		t.Run(transport, func(t *testing.T) {
			bundle, err := os.ReadFile(filepath.Join(dir, "warehouse-"+transport+".zip"))
			if err != nil {
				t.Fatal(err)
			}
			testHosted(t, n, transport, bundle)
		})
	}
}
func testHosted(t *testing.T, n mcpnode.Node, transport string, bundle []byte) {
	_, pool := agentTestDB(t)
	ctx := t.Context()
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	admin, owner := agentRoleFixture(t, pool)
	var objects ports.ObjectStorage = &registryMemoryStorage{objects: map[string][]byte{}}
	if port := os.Getenv("MCP_TEST_MINIO_PORT"); port != "" && os.Getenv("MCP_TEST_DIR") != "" {
		p, err := strconv.ParseUint(port, 10, 16)
		check(err)
		minio, err := storage.NewMinioClient(ctx, storage.MinioConfig{
			Endpoint: fmt.Sprintf("http://127.0.0.1:%d", p), Bucket: "mcp-host-disposable", Region: "us-east-1",
			AccessKey: "mcpfixture", SecretKey: os.Getenv("MCP_TEST_MINIO_PASSWORD"), UsePathStyle: true,
		})
		check(err)
		check(minio.EnsureBucket(ctx))
		objects = minio
	}
	reg := registry.New(repo.NewRegistryRepository(pool), objects)
	uploads, multipart := objects.(registry.UploadStorage)
	if multipart {
		reg.WithUploads(repo.NewBundleUploads(pool), uploads)
	}
	store := repo.NewMCPRuntimes(pool)
	host := &mcphost.Service{Store: store, Node: n, Bundles: objects}
	rm, e := rivermigrate.New(riverpgxv5.New(pool), nil)
	check(e)
	_, e = rm.Migrate(ctx, rivermigrate.DirectionUp, nil)
	check(e)
	workers := river.NewWorkers()
	river.AddWorker(workers, &mcphost.Worker{Service: host})
	rc, e := river.NewClient(riverpgxv5.New(pool), &river.Config{Workers: workers, Queues: map[string]river.QueueConfig{mcphost.Queue: {MaxWorkers: 2}}})
	check(e)
	check(rc.Start(ctx))
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		check(rc.Stop(c))
	}()
	protector, e := auth.NewAESGCMProtector(bytes.Repeat([]byte{5}, 32))
	check(e)
	tools, e := agenttool.New(repo.NewAgentTools(pool), protector, "")
	check(e)
	tools.WithNode(n)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Messages []struct{ Content string }
			Tools    []json.RawMessage
		}
		if json.NewDecoder(r.Body).Decode(&b) != nil || len(b.Tools) != 2 {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch len(b.Messages) {
		case 2, 4:
			if len(b.Messages) == 4 && b.Messages[3].Content != "库存 16" {
				t.Error("missing real stock result")
			}
			i := len(b.Messages) / 2
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"type":"function","id":"step-%d","function":{"name":"mcp_%d","arguments":"{\"sku\":\"A\"}"}}]}}]}`, i, i)
		case 6:
			if b.Messages[5].Content != "库位 A-01" {
				t.Error("missing real location result")
			}
			io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"库存 16，库位 A-01"}}]}`)
		default:
			t.Error("unexpected model step")
			w.WriteHeader(400)
		}
	}))
	defer upstream.Close()
	client, e := playground.NewHTTPClient(upstream.URL)
	check(e)
	models := agentmodel.New(repo.NewAgentModels(pool), protector, client)
	profile, e := models.Create(ctx, admin, agentmodel.CreateRequest{Name: "测试", Protocol: "openai", BaseURL: upstream.URL, APIKey: "fixture", Model: "fixture", MaxConcurrency: 1})
	check(e)
	agents := repo.NewManagedAgents(pool, false)
	bots := agentbot.New(repo.NewAgentBots(pool))
	handler := NewManagedAgentHandler(agents, agent.Runtime{Models: models, Tools: tools, Bots: bots}, reg, nil)
	hash := sha256.Sum256([]byte("csrf"))
	routers := map[string]http.Handler{}
	for _, user := range []string{admin, owner} {
		ah := newTestAuthHandler(t, &fakeAuthFlow{}, &fakeSessionStore{session: domain.Session{UserID: user, CSRFTokenHash: hash[:]}}, fakeUserResolver{user: domain.User{ID: user}})
		routers[user] = NewCapabilityHubRouter(Handlers{Auth: ah, Registry: NewRegistryHandler(reg), MCPHost: host, Agents: handler})
	}
	request := func(user, method, path, ct string, raw []byte, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", ct)
		if strings.HasPrefix(user, "chb_") {
			req.Header.Set("Authorization", "Bearer "+user)
			user = owner
		} else {
			req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "test"})
			req.Header.Set("Origin", "https://app.example.test")
			req.Header.Set(CSRFHeaderName, "csrf")
		}
		w := httptest.NewRecorder()
		routers[user].ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d", method, path, w.Code, status)
		}
		return w.Body.Bytes()
	}
	api := func(user, method, path string, body any, status int) []byte {
		t.Helper()
		raw, _ := json.Marshal(body)
		return request(user, method, path, "application/json", raw, status)
	}
	const root = "/registry/warehouse/runtime"
	meta := registry.SaveRequest{Slug: "warehouse", Type: "mcp", Name: "库存", Description: "仓储托管", Version: "1", Visibility: "org", MCPTransport: transport, MCPAuthScheme: "none", Tools: []registry.Tool{{Name: "stock", InputSchema: json.RawMessage(hostSchema)}, {Name: "location", InputSchema: json.RawMessage(hostSchema)}}}
	var market registry.Detail
	if multipart {
		// Same upload plan, validation and single-use ID as the browser.
		var u registry.BundleUpload
		check(json.Unmarshal(api(owner, "POST", "/bundle-uploads", map[string]any{"file_name": "warehouse.zip", "size": len(bundle)}, 201), &u))
		base := "/bundle-uploads/" + u.ID
		for part := 1; part <= u.PartCount; part++ {
			from := int64(part-1) * u.PartSize
			to := min(from+u.PartSize, int64(len(bundle)))
			request(owner, "PUT", fmt.Sprintf("%s/parts/%d", base, part), "application/octet-stream", bundle[from:to], 204)
		}
		check(json.Unmarshal(request(owner, "POST", base+"/complete", "", nil, 200), &u))
		if !u.Completed || fmt.Sprintf("%x", sha256.Sum256(bundle)) != u.BundleSHA256 {
			t.Fatal("market ZIP digest mismatch")
		}
		meta.BundleUploadID = u.ID
		check(json.Unmarshal(api(owner, "POST", "/capabilities", meta, 201), &market))
	} else {
		payload, ct := registryMultipart(t, meta, []registry.File{{Name: "warehouse.zip", Data: bundle}})
		check(json.Unmarshal(request(owner, "POST", "/capabilities", ct, payload, 201), &market))
	}
	v := market.DraftVersionID
	change := mcphost.Change{VersionID: v, Runtime: "binary", Entrypoint: "server"}
	api(owner, "GET", root, nil, 403)
	api(admin, "POST", root+"/deploy", change, 409)
	for _, step := range []string{"submit", "approve"} {
		user := owner
		if step == "approve" {
			user = admin
		}
		check(json.Unmarshal(api(user, "POST", "/capabilities/warehouse/"+step, registry.ActionRequest{VersionID: v, Revision: market.Revision}, 200), &market))
	}
	api(owner, "POST", root+"/deploy", change, 403)
	bad := change
	bad.Entrypoint = "../anything"
	api(admin, "POST", root+"/deploy", bad, 400)
	api(admin, "POST", root+"/deploy", change, 202)
	api(admin, "POST", root+"/deploy", change, 409)
	first, e := store.Get(ctx, admin, "warehouse")
	check(e)
	cleanup := func(s mcpnode.Spec) {
		s.Revision = 1 << 40
		clean, done := context.WithTimeout(context.Background(), 12*time.Second)
		defer done()
		if _, e := n.Request(clean, "remove", s, nil); e != nil {
			t.Error("cleanup", e)
		}
	}
	defer cleanup(first.Spec)
	dispatch := func() {
		t.Helper()
		check(host.DispatchOnce(ctx, func(c context.Context, j mcphost.Job) error {
			_, err := rc.Insert(c, j, nil)
			return err
		}))
	}
	wait := func(status string) mcphost.View {
		t.Helper()
		dispatch()
		limit := time.Now().Add(50 * time.Second)
		for time.Now().Before(limit) {
			var st mcphost.View
			check(json.Unmarshal(api(admin, "GET", root, nil, 200), &st))
			if st.Status == status {
				return st
			}
			if st.Status == "failed" && st.Message != "test outage" {
				t.Fatalf("node failed: %s", st.Message)
			}
			time.Sleep(120 * time.Millisecond)
		}
		t.Fatal("MCP runtime did not reach " + status)
		return mcphost.View{}
	}
	st := wait("running")
	if !st.Configured || !st.Eligible || st.VersionID != v || len(st.Tools) != 2 {
		t.Fatal("wrong deployed version")
	}
	refs := []agenttool.Ref{{VersionID: v, Name: "stock"}, {VersionID: v, Name: "location"}}
	active := true
	for _, ref := range refs {
		grant := agenttool.SetRequest{Ref: ref, Enabled: &active, ReadOnly: true}
		api(owner, "PUT", "/agent-tools", grant, 403)
		api(admin, "PUT", "/agent-tools", grant, 204)
	}
	cfg := agent.Config{Name: "仓储", Instructions: "查看 A 库存和库位", ModelID: profile.ID, MaxTokens: 512, Tools: refs}
	for i, action := range []string{"create", "submit", "approve", "start"} {
		actor := owner
		if action == "approve" {
			actor = admin
		}
		check(agents.Change(ctx, actor, agent.Change{Action: action, Slug: "stock", Revision: int64(i), Draft: cfg}))
	}
	issue, e := bots.Issue(ctx, owner, "stock", agentbot.IssueRequest{BotID: "demo", Name: "demo", Channel: "custom"})
	check(e)
	ask := func(status int) {
		t.Helper()
		answer := api(issue.Token, "POST", "/agents/stock/invoke", agent.Request{Input: "查库存和库位"}, status)
		if status == 200 && (!bytes.Contains(answer, []byte("库存 16，库位 A-01")) || !bytes.Contains(answer, []byte(`"warehouse.stock","warehouse.location"`))) {
			t.Fatal("wrong tool chain")
		}
	}
	action := func(a string) {
		t.Helper()
		api(admin, "POST", root+"/"+a, mcphost.Change{VersionID: v, Revision: st.Revision}, 202)
	}
	ask(200)
	// Simulate an outage on the control channel. Neither a failed operation
	// nor the backoff window may reopen tool access.
	recoverCleanup := func() {
		t.Helper()
		if _, fake := n.(fixtureNode); !fake {
			return
		}
		for _, minutes := range []int{1, 2, 4, 8, 16, 32, 60, 60} {
			jobs, e := store.Pending(ctx)
			check(e)
			if len(jobs) != 1 {
				t.Fatal("cleanup not queued")
			}
			check(store.Finish(ctx, jobs[0], "failed", "test outage"))
			ask(409)
			age := func(seconds int, want int) {
				t.Helper()
				_, e := pool.Exec(ctx, "UPDATE mcp_runtimes SET updated_at=now()-make_interval(secs=>$2) WHERE version_id=$1", v, float64(seconds))
				check(e)
				jobs, e := store.Pending(ctx)
				check(e)
				if len(jobs) != want {
					t.Fatalf("after %d seconds pending=%d want=%d", seconds, len(jobs), want)
				}
			}
			age(minutes*60-5, 0)
			age(minutes*60+5, 1)
		}
	}
	action("stop")
	ask(409)
	recoverCleanup()
	st = wait("stopped")
	ask(409)
	action("start")
	st = wait("running")
	ask(200)
	action("restart")
	st = wait("running")
	action("remove")
	st = wait("none")
	ask(409)
	change.Revision = st.Revision
	api(admin, "POST", root+"/deploy", change, 202)
	second, e := store.Get(ctx, admin, "warehouse")
	check(e)
	defer cleanup(second.Spec)
	if second.Spec.ID == first.Spec.ID {
		t.Fatal("reused retired instance")
	}
	st = wait("running")
	ask(409) // redeploy must not inherit the old delegation
	api(admin, "POST", "/capabilities/warehouse/offline", registry.ActionRequest{VersionID: v, Revision: market.Revision, Reason: "撤销运行"}, 200)
	jobs, e := store.Pending(ctx)
	check(e)
	if len(jobs) != 1 {
		t.Fatal("offline package not retired")
	}
	dispatch()
	var state string
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		check(pool.QueryRow(ctx, "SELECT status FROM mcp_runtimes WHERE version_id=$1", v).Scan(&state))
		if state == "none" {
			break
		}
		time.Sleep(120 * time.Millisecond)
	}
	if state != "none" {
		t.Fatal("orphaned container")
	}
}
