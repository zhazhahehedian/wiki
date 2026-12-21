package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strconv"

	"github.com/zenith-wang/it-wiki/backend/internal/logx"
)

// QueryCache stores vectors only. The adapter also namespaces keys by
// deployment and provider endpoint. A miss returns (nil, nil).
type QueryCache interface {
	GetVector(ctx context.Context, digest string, dim int) ([]float32, error)
	PutVector(ctx context.Context, digest string, vector []float32) error
}

// Only called after authorization and index compatibility checks. Diagnostics
// and evaluations bypass the cache so they exercise the configured provider.
func (s *Service) queryVector(ctx context.Context, p Principal, query string, useCache bool) ([]float32, error) {
	cache := s.QueryCache
	if !useCache {
		cache = nil
	}
	var key string
	dim := s.embed.Dim()
	if cache != nil {
		// JSON framing preserves exact query text and prevents ambiguous joins.
		parts, _ := json.Marshal([4]string{principalKey(p), s.embed.Model(), strconv.Itoa(dim), query})
		digest := sha256.Sum256(parts)
		key = hex.EncodeToString(digest[:])
		v, err := cache.GetVector(ctx, key, dim)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		hit := err == nil && validVector(v, dim)
		if err != nil || (v != nil && !hit) {
			slog.WarnContext(ctx, "knowledge vector cache read failed", "request_id", logx.RequestID(ctx))
		}
		slog.DebugContext(ctx, "knowledge vector cache lookup", "hit", hit, "request_id", logx.RequestID(ctx))
		if hit {
			return v, nil
		}
	}
	vectors, err := s.embed.Embed(ctx, []string{query})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(vectors) != 1 || !validVector(vectors[0], dim) {
		return nil, ErrUnavailable
	}
	v := vectors[0]
	if cache != nil {
		if err := cache.PutVector(ctx, key, v); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "knowledge vector cache write failed", "request_id", logx.RequestID(ctx))
		}
	}
	return v, nil
}
