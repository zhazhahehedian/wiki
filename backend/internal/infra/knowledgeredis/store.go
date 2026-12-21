// Package knowledgeredis shares admission quotas and query embeddings between
// knowledge API replicas. It does not store credentials or retrieval results.
package knowledgeredis

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"time"

	"github.com/redis/go-redis/v9"
)

type Config struct {
	URL, Prefix        string
	Provider, Endpoint string
	CacheTTL           time.Duration
}

type Store struct {
	client               *redis.Client
	prefix, vectorPrefix string
	ttl                  time.Duration
}

var validPrefix = regexp.MustCompile("^[a-zA-Z0-9:_-]{1,64}$")

func Open(ctx context.Context, cfg Config) (*Store, error) {
	if !validPrefix.MatchString(cfg.Prefix) {
		return nil, errors.New("invalid KNOWLEDGE_REDIS_PREFIX")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "redis" && u.Scheme != "rediss") || u.Hostname() == "" || u.Fragment != "" || u.RawQuery != "" {
		return nil, errors.New("invalid KNOWLEDGE_REDIS_URL")
	}
	opts, err := redis.ParseURL(cfg.URL)
	if err != nil {
		return nil, errors.New("invalid KNOWLEDGE_REDIS_URL")
	}
	// Never retry a charge after an ambiguous network failure.
	opts.MaxRetries = -1
	opts.DialerRetries = 1
	opts.ContextTimeoutEnabled = true
	opts.DialTimeout = 500 * time.Millisecond
	opts.ReadTimeout = 500 * time.Millisecond
	opts.WriteTimeout = 500 * time.Millisecond
	opts.PoolTimeout = 500 * time.Millisecond
	client := redis.NewClient(opts)
	prefix := cfg.Prefix + ":knowledge:v1:"
	source := sha256.Sum256([]byte(cfg.Provider + "\x00" + cfg.Endpoint))
	store := &Store{client: client, prefix: prefix, vectorPrefix: fmt.Sprintf("%sembed:%x:", prefix, source), ttl: cfg.CacheTTL}
	// PING alone would miss a read-only replica or missing script permissions.
	boot, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := client.Ping(boot).Err(); err != nil || !store.probe(boot) {
		_ = client.Close()
		return nil, errors.New("knowledge Redis connection or quota check failed")
	}
	return store, nil
}

func (s *Store) Close() error { return s.client.Close() }

const cacheTimeout = 150 * time.Millisecond

// Preserve float32 values exactly. Check length and checksum before decoding;
// the service independently checks finiteness and nonzero norm.
func (s *Store) GetVector(ctx context.Context, key string, dim int) ([]float32, error) {
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	data, err := s.client.Get(ctx, s.vectorPrefix+key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if dim <= 0 || len(data) != dim*4+sha256.Size {
		return nil, errors.New("invalid cached embedding length")
	}
	payload := data[sha256.Size:]
	if sha256.Sum256(payload) != [sha256.Size]byte(data[:sha256.Size]) {
		return nil, errors.New("invalid cached embedding")
	}
	v := make([]float32, dim)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(payload[i*4:]))
	}
	return v, nil
}

func (s *Store) PutVector(ctx context.Context, key string, v []float32) error {
	if s.ttl <= 0 {
		return nil
	}
	data := make([]byte, sha256.Size+4*len(v))
	for i, x := range v {
		binary.LittleEndian.PutUint32(data[sha256.Size+i*4:], math.Float32bits(x))
	}
	sum := sha256.Sum256(data[sha256.Size:])
	copy(data, sum[:])
	ctx, cancel := context.WithTimeout(ctx, cacheTimeout)
	defer cancel()
	return s.client.Set(ctx, s.vectorPrefix+key, data, s.ttl).Err()
}
