package knowledge

import (
	"context"
	"sync"
	"time"
)

type Quota struct {
	Concurrent int `json:"concurrent"`
	PerMinute  int `json:"per_minute"`
}

type Quotas struct {
	Search Quota `json:"search"`
	Image  Quota `json:"image"`
}

func DefaultQuotas() Quotas {
	return Quotas{Search: Quota{Concurrent: 4, PerMinute: 60}, Image: Quota{Concurrent: 20, PerMinute: 300}}
}

// Only authenticated application IDs select overrides. Web users always use
// their own default quota, even when a user ID equals an application ID.
func (s *Service) quotas(p Principal) Quotas {
	if q, ok := s.ApplicationQuotas[p.ApplicationID]; p.ApplicationID != "" && ok {
		return q
	}
	return s.Quotas
}

// Acquire charges one request only on admission. Release frees just its
// concurrency slot, even when the original request has been canceled.
type Limiter interface {
	Acquire(ctx context.Context, key string, quota Quota) (release func(), err error)
}

// NewLocalLimiter is the single-process fallback when Redis is not configured.
func NewLocalLimiter() Limiter { return &localLimiter{limits: make(map[string]*limit)} }

func principalKey(p Principal) string {
	if p.AgentID != "" {
		return "agent:" + p.AgentID
	}
	if p.ApplicationID != "" {
		return "app:" + p.ApplicationID
	}
	return "user:" + p.UserID
}

func (s *Service) acquire(ctx context.Context, p Principal) (func(), error) {
	return s.Limiter.Acquire(ctx, "search:"+principalKey(p), s.quotas(p).Search)
}

// Single-process mode for deployments without a configured shared store.
type localLimiter struct {
	mu     sync.Mutex
	limits map[string]*limit
}

type limit struct {
	window           time.Time
	requests, active int
}

func (s *localLimiter) Acquire(ctx context.Context, key string, quota Quota) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, l := range s.limits {
		if l.active == 0 && now.Sub(l.window) > 2*time.Minute {
			delete(s.limits, id)
		}
	}
	l := s.limits[key]
	if l == nil {
		l = &limit{window: now}
		s.limits[key] = l
	}
	if now.Sub(l.window) >= time.Minute {
		l.requests = 0
		l.window = now
	}
	if l.active >= quota.Concurrent || l.requests >= quota.PerMinute {
		return nil, ErrLimited
	}
	l.active++
	l.requests++
	return sync.OnceFunc(func() { s.mu.Lock(); l.active--; s.mu.Unlock() }), nil
}
