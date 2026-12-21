package knowledgeredis

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
)

// Use an isolated prefix and short-lived keys. Never flush the test DB.
func redisConfig(t *testing.T) Config {
	t.Helper()
	raw := os.Getenv("KNOWLEDGE_TEST_REDIS_URL")
	if raw == "" {
		t.Skip("KNOWLEDGE_TEST_REDIS_URL not set")
	}
	return Config{URL: raw, Prefix: "wiki-it-" + uuid.NewString(), Provider: "fixture", Endpoint: "https://fixture.invalid", CacheTTL: time.Minute}
}

func openStore(t *testing.T, cfg Config) *Store {
	t.Helper()
	s, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestRedisQuotaAcrossReplicas(t *testing.T) {
	cfg := redisConfig(t)
	a, b := openStore(t, cfg), openStore(t, cfg)
	ctx := t.Context()
	q := knowledge.Quota{Concurrent: 1, PerMinute: 2}
	key := "search:app:shared"
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	release, err := a.Acquire(canceled, key, q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.Acquire(ctx, key, q); !errors.Is(err, knowledge.ErrLimited) {
		t.Fatal("second replica exceeded concurrency", err)
	}
	for _, other := range []string{"image:app:shared", "search:app:other", "search:user:shared"} {
		f, err := b.Acquire(ctx, other, q)
		if err != nil {
			t.Fatal("independent quota denied", err)
		}
		f()
	}
	cancel()
	release()
	next, err := b.Acquire(ctx, key, q)
	if err != nil {
		t.Fatal("canceled slot leaked or denial charged", err)
	}
	next()
	if _, err = a.Acquire(ctx, key, q); !errors.Is(err, knowledge.ErrLimited) {
		t.Fatal("minute quota reset by release", err)
	}
	minute := a.prefix + "quota:{" + key + "}:minute"
	if ttl := a.client.PTTL(ctx, minute).Val(); ttl <= 0 || ttl > time.Minute {
		t.Fatal("invalid window TTL", ttl)
	}
	if err := a.client.PExpire(ctx, minute, time.Millisecond).Err(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	f, err := b.Acquire(ctx, key, q)
	if err != nil {
		t.Fatal("expired minute still charged", err)
	}
	f()
}

func TestRedisQuotaRecoversAbandonedLease(t *testing.T) {
	cfg := redisConfig(t)
	a, b := openStore(t, cfg), openStore(t, cfg)
	ctx := t.Context()
	q := knowledge.Quota{Concurrent: 1, PerMinute: 10}
	key := "image:user:u"
	old, err := a.Acquire(ctx, key, q)
	if err != nil {
		t.Fatal(err)
	}
	active := a.prefix + "quota:{" + key + "}:active"
	if ttl := a.client.PTTL(ctx, active).Val(); ttl <= time.Minute || ttl > leaseTTL {
		t.Fatal("invalid lease TTL", ttl)
	}
	// Force just the holder's score into the past without waiting 90 seconds.
	holders, err := a.client.ZRange(ctx, active, 0, 0).Result()
	if err != nil || len(holders) != 1 {
		t.Fatal("expected one live lease", err)
	}
	if err := a.client.ZIncrBy(ctx, active, -float64(leaseTTL.Milliseconds()+1000), holders[0]).Err(); err != nil {
		t.Fatal(err)
	}
	current, err := b.Acquire(ctx, key, q)
	if err != nil {
		t.Fatal("expired holder blocked admission", err)
	}
	old()
	if _, err := a.Acquire(ctx, key, q); !errors.Is(err, knowledge.ErrLimited) {
		t.Fatal("old release evicted live slot", err)
	}
	current()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Acquire(ctx, key, q); !errors.Is(err, knowledge.ErrUnavailable) {
		t.Fatal("unavailable Redis must not bypass quota", err)
	}
}

func TestRedisAtomicConcurrentAdmission(t *testing.T) {
	cfg := redisConfig(t)
	stores := []*Store{openStore(t, cfg), openStore(t, cfg)}
	q := knowledge.Quota{Concurrent: 4, PerMinute: 32}
	releases := make(chan func(), 32)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			<-start
			f, err := stores[i%2].Acquire(t.Context(), "search:app:burst", q)
			if err == nil {
				releases <- f
			} else if !errors.Is(err, knowledge.ErrLimited) {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	close(releases)
	if got := len(releases); got != q.Concurrent {
		t.Errorf("admitted %d, expected %d", got, q.Concurrent)
	}
	for f := range releases {
		f()
	}
}

func TestRedisVectorSharingIsolationAndExpiry(t *testing.T) {
	cfg := redisConfig(t)
	a, b := openStore(t, cfg), openStore(t, cfg)
	ctx := t.Context()
	vector := []float32{0.25, -0.125, 0.003}
	if err := a.PutVector(ctx, "digest", vector); err != nil {
		t.Fatal(err)
	}
	if got, err := b.GetVector(ctx, "digest", 3); err != nil || !slices.Equal(got, vector) {
		t.Fatal("round trip", got, err)
	}
	if _, err := b.GetVector(ctx, "digest", 2); err == nil {
		t.Fatal("dimension mismatch accepted")
	}
	other := cfg
	other.Endpoint += "/other"
	if v, err := openStore(t, other).GetVector(ctx, "digest", 3); err != nil || v != nil {
		t.Fatal("mixed provider endpoints")
	}
	key := a.vectorPrefix + "digest"
	if ttl := a.client.PTTL(ctx, key).Val(); ttl <= 0 || ttl > cfg.CacheTTL {
		t.Fatal("invalid cache TTL", ttl)
	}
	if err := a.client.SetRange(ctx, key, 0, "broken").Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.GetVector(ctx, "digest", 3); err == nil {
		t.Fatal("corrupted vector accepted")
	}
	if err := a.client.PExpire(ctx, key, time.Millisecond).Err(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if v, err := b.GetVector(ctx, "digest", 3); err != nil || v != nil {
		t.Fatal("expired entry reused", err)
	}
}
