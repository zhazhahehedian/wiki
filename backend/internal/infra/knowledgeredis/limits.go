package knowledgeredis

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/logx"
)

// The minute counter starts on the first admitted request. Active leases
// survive a minute boundary and use Redis time to avoid replica clock skew.
// Both keys use the same hash tag. Rejected requests consume neither quota.
var admit = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[1]) then return 0 end
local used = tonumber(redis.call('GET', KEYS[2]) or '0')
if used >= tonumber(ARGV[2]) then return 0 end
if redis.call('INCR', KEYS[2]) == 1 then
  redis.call('PEXPIRE', KEYS[2], 60000)
end
redis.call('ZADD', KEYS[1], now + tonumber(ARGV[4]), ARGV[3])
redis.call('PEXPIRE', KEYS[1], ARGV[4])
return 1
`)

const (
	// Longer than the 25s search deadline and the 60s image request deadline.
	leaseTTL     = 90 * time.Second
	quotaTimeout = 500 * time.Millisecond
)

func (s *Store) reserve(ctx context.Context, key string, q knowledge.Quota, token string) (string, bool, error) {
	tag := s.prefix + "quota:{" + key + "}"
	active := tag + ":active"
	n, err := admit.Run(ctx, s.client, []string{active, tag + ":minute"}, q.Concurrent, q.PerMinute, token, leaseTTL.Milliseconds()).Int64()
	return active, n == 1, err
}

func (s *Store) probe(ctx context.Context) bool {
	token := uuid.NewString()
	key, ok, err := s.reserve(ctx, "probe:"+token, knowledge.Quota{Concurrent: 1, PerMinute: 1}, token)
	return err == nil && ok && s.client.ZRem(ctx, key, token).Val() == 1
}

func (s *Store) Acquire(ctx context.Context, key string, q knowledge.Quota) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	token := uuid.NewString()
	op, cancel := context.WithTimeout(ctx, quotaTimeout)
	active, ok, err := s.reserve(op, key, q, token)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		slog.ErrorContext(ctx, "knowledge quota unavailable", "request_id", logx.RequestID(ctx), "error_type", fmt.Sprintf("%T", err))
		return nil, knowledge.ErrUnavailable
	}
	if !ok {
		return nil, knowledge.ErrLimited
	}
	release := sync.OnceFunc(func() {
		// A canceled HTTP request still owns its exact slot. Never decrement
		// another request after a timeout, process restart or delayed release.
		cleanup, done := context.WithTimeout(context.WithoutCancel(ctx), quotaTimeout)
		defer done()
		if err := s.client.ZRem(cleanup, active, token).Err(); err != nil {
			slog.WarnContext(cleanup, "knowledge quota release failed", "request_id", logx.RequestID(ctx))
		}
	})
	if ctx.Err() != nil {
		release()
		return nil, ctx.Err()
	}
	return release, nil
}
