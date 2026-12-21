package knowledge

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
)

type fakeQueryCache struct {
	entries    map[string][]float32
	gets, puts int
	fail       bool
}

func (f *fakeQueryCache) GetVector(_ context.Context, key string, _ int) ([]float32, error) {
	f.gets++
	if f.fail {
		return nil, errors.New("read failure")
	}
	return f.entries[key], nil
}
func (f *fakeQueryCache) PutVector(_ context.Context, key string, v []float32) error {
	f.puts++
	if f.fail {
		return errors.New("write failure")
	}
	f.entries[key] = v
	return nil
}

func TestQueryCacheHonorsAuthorizationRevocationAndQuota(t *testing.T) {
	cache := &fakeQueryCache{entries: map[string][]float32{}}
	r := &searchRepo{deny: ErrForbidden}
	e := &testEmbed{}
	s := New(r, nil, e, 0.5)
	s.QueryCache = cache
	s.Quotas.Search = Quota{Concurrent: 1, PerMinute: 4}
	p := Principal{ApplicationID: "a"}
	req := SearchRequest{KBIDs: []string{"00000000-0000-0000-0000-000000000001"}, Query: "private question"}
	run := func(want error) {
		t.Helper()
		_, _, err := s.Search(t.Context(), p, req)
		if !errors.Is(err, want) {
			t.Fatalf("search returned %v, want %v", err, want)
		}
	}
	run(ErrForbidden)
	if cache.gets != 0 || e.calls.Load() != 0 {
		t.Fatal("read or computed before authorization")
	}
	r.deny = nil
	run(nil)
	p.CredentialID = "rotated"
	r.revoke = ErrUnauthenticated
	run(ErrUnauthenticated)
	r.revoke = nil
	run(nil)
	run(ErrLimited)
	if r.calls != 4 || cache.gets != 3 || cache.puts != 1 || e.calls.Load() != 1 {
		t.Fatalf("authorize=%d cache=%d/%d embeds=%d", r.calls, cache.gets, cache.puts, e.calls.Load())
	}
	for k := range cache.entries {
		if strings.Contains(k, req.Query) {
			t.Fatal("raw question exposed in cache key")
		}
	}
}

func TestQueryCacheSeparatesInputsAndBypassesDiagnostics(t *testing.T) {
	cache := &fakeQueryCache{entries: map[string][]float32{}}
	e := &testEmbed{}
	s := New(&searchRepo{}, nil, e, 0.5)
	s.QueryCache = cache
	s.Optimizer = &fixtureOptimizer{rewrite: "如何申请报销材料"}
	req := SearchRequest{KBIDs: []string{"00000000-0000-0000-0000-000000000001"}, Query: "申请报销"}
	app := Principal{ApplicationID: "same"}
	user := Principal{UserID: "same"}
	for _, p := range []Principal{app, app, user, Principal{ApplicationID: "other"}} {
		if _, _, err := s.Search(t.Context(), p, req); err != nil {
			t.Fatal(err)
		}
	}
	if len(cache.entries) != 6 || e.calls.Load() != 6 {
		t.Fatalf("original/rewrite or principal isolation failed: %d", e.calls.Load())
	}
	trace := newTrace(EvalCase{Query: req.Query})
	if _, _, err := s.search(t.Context(), app, req, &trace); err != nil {
		t.Fatal(err)
	}
	if e.calls.Load() != 8 || cache.gets != 8 || cache.puts != 6 {
		t.Fatal("diagnostic search reused cache")
	}
}

func TestQueryCacheRejectsInvalidVectorsAndToleratesErrors(t *testing.T) {
	cache := &fakeQueryCache{entries: map[string][]float32{}}
	e := &testEmbed{malformed: true}
	s := New(&searchRepo{}, nil, e, 0.5)
	s.QueryCache = cache
	get := func() error {
		_, err := s.queryVector(t.Context(), Principal{UserID: "user"}, "q", true)
		return err
	}
	if get() != ErrUnavailable || cache.puts != 0 {
		t.Fatal("invalid provider output cached")
	}
	e.malformed = false
	cache.fail = true
	if err := get(); err != nil {
		t.Fatal("cache failure broke provider fallback", err)
	}
	cache.fail = false
	if err := get(); err != nil {
		t.Fatal(err)
	}
	for _, v := range [][]float32{{0, 0}, {1}, {1, float32(math.Inf(1))}, {float32(math.NaN()), 0}} {
		for key := range cache.entries {
			cache.entries[key] = v
		}
		before := e.calls.Load()
		if err := get(); err != nil || e.calls.Load() != before+1 {
			t.Fatal("invalid vector used", err)
		}
	}
}
