package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/infra/knowledgeredis"
	k "github.com/zenith-wang/it-wiki/backend/internal/knowledge"
)

type countedEmbedder struct {
	fixtureEmbedder
	calls atomic.Int32
}

func (e *countedEmbedder) Embed(ctx context.Context, in []string) ([][]float32, error) {
	e.calls.Add(1)
	return e.fixtureEmbedder.Embed(ctx, in)
}

type burstRepo struct {
	auditedSearchRepo
	admitted                     chan struct{}
	resume                       chan struct{}
	success, denied, unavailable atomic.Int32
}

func (r *burstRepo) Search(ctx context.Context, ids []string, v []float32, n int, min float32) ([]k.Match, error) {
	if r.admitted != nil {
		r.admitted <- struct{}{}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-r.resume:
		}
	}
	return r.auditedSearchRepo.Search(ctx, ids, v, n, min)
}

func (r *burstRepo) Audit(_ context.Context, _ k.Principal, _ []string, _ string, status string, _ int, _ time.Duration) error {
	switch status {
	case "ok":
		r.success.Add(1)
	case "knowledge_rate_limited":
		r.denied.Add(1)
	case "knowledge_unavailable":
		r.unavailable.Add(1)
	}
	return nil
}

// Two independent HTTP stacks share a real Redis. Hold the first wave in
// retrieval so this tests admission, not mock model throughput.
func TestKnowledgeRedisSharedAppBurst(t *testing.T) {
	raw := os.Getenv("KNOWLEDGE_TEST_REDIS_URL")
	if raw == "" {
		t.Skip("KNOWLEDGE_TEST_REDIS_URL not set")
	}
	cfg := knowledgeredis.Config{URL: raw, Prefix: "wiki-http-" + uuid.NewString(), CacheTTL: time.Minute}
	repo := &burstRepo{}
	embed := &countedEmbedder{}
	var stores [2]*knowledgeredis.Store
	var routers [2]http.Handler
	for i := range stores {
		store, err := knowledgeredis.Open(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		stores[i] = store
		service := k.New(repo, nil, embed, 0.5)
		service.QueryCache = store
		service.Limiter = store
		service.ApplicationQuotas = map[string]k.Quotas{"app": {Search: k.Quota{Concurrent: 16, PerMinute: 120}, Image: k.DefaultQuotas().Image}}
		routers[i] = knowledgeRouter(t, NewKnowledgeHandler(service))
	}
	search := func(i int) int {
		req := httptest.NewRequest("POST", "/api/v1/knowledge/search", strings.NewReader(`{"knowledge_base_ids":["00000000-0000-0000-0000-000000000001"],"query":"WMS 入库"}`))
		req.Header.Set("Authorization", "Bearer kh_"+strings.Repeat("a", 43))
		rec := httptest.NewRecorder()
		routers[i%2].ServeHTTP(rec, req)
		if rec.Code == 429 && rec.Header().Get("Retry-After") == "" {
			t.Error("missing Retry-After")
		}
		return rec.Code
	}
	if search(0) != 200 || search(1) != 200 || embed.calls.Load() != 1 {
		t.Fatal("second replica did not reuse query vector")
	}
	const total = 200
	repo.admitted = make(chan struct{}, total)
	repo.resume = make(chan struct{})
	start := make(chan struct{})
	results := make(chan int, total)
	var wg sync.WaitGroup
	for i := range total {
		wg.Go(func() { <-start; results <- search(i) })
	}
	close(start)
	timedOut := time.After(8 * time.Second)
	admitted, denied := 0, 0
	for range total {
		select {
		case <-repo.admitted:
			admitted++
		case status := <-results:
			if status != 429 {
				t.Errorf("unexpected rejection %d", status)
			}
			denied++
		case <-timedOut:
			close(repo.resume)
			wg.Wait()
			t.Fatal("admission timed out")
		}
	}
	close(repo.resume)
	wg.Wait()
	close(results)
	for status := range results {
		if status != 200 {
			t.Errorf("admitted request failed: %d", status)
		}
	}
	if admitted != 16 || denied != 184 {
		t.Fatalf("admitted=%d denied=%d", admitted, denied)
	}
	repo.admitted = nil
	// Rejections must not charge RPM. Already admitted 2 warmups and 16 searches.
	for i := 18; i < 120; i++ {
		if search(i) != 200 {
			t.Fatalf("minute quota rejected request %d", i+1)
		}
	}
	if search(1) != 429 {
		t.Fatal("minute quota not shared")
	}
	_ = stores[0].Close()
	if search(0) != 503 {
		t.Fatal("unavailable limiter bypassed")
	}
	if embed.calls.Load() != 1 || repo.success.Load() != 120 || repo.denied.Load() != 185 || repo.unavailable.Load() != 1 {
		t.Fatalf("embeddings=%d audits ok=%d denied=%d unavailable=%d", embed.calls.Load(), repo.success.Load(), repo.denied.Load(), repo.unavailable.Load())
	}
}
