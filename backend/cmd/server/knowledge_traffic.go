package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/infra/knowledgeredis"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
)

type knowledgeTraffic struct {
	quotas   knowledge.Quotas
	apps     map[string]knowledge.Quotas
	store    *knowledgeredis.Store
	cacheTTL time.Duration
}

func loadKnowledgeTraffic(ctx context.Context) (knowledgeTraffic, error) {
	t := knowledgeTraffic{quotas: knowledge.DefaultQuotas(), cacheTTL: time.Hour}
	for name, target := range map[string]*int{
		"KNOWLEDGE_SEARCH_CONCURRENCY": &t.quotas.Search.Concurrent,
		"KNOWLEDGE_SEARCH_RPM":         &t.quotas.Search.PerMinute,
		"KNOWLEDGE_IMAGE_CONCURRENCY":  &t.quotas.Image.Concurrent,
		"KNOWLEDGE_IMAGE_RPM":          &t.quotas.Image.PerMinute,
	} {
		if raw := strings.TrimSpace(os.Getenv(name)); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 1000000 {
				return t, fmt.Errorf("invalid %s (expected 1..1000000)", name)
			}
			*target = n
		}
	}
	if raw := strings.TrimSpace(os.Getenv("KNOWLEDGE_APP_QUOTAS")); raw != "" {
		var err error
		t.apps, err = parseAppQuotas(raw)
		if err != nil {
			return t, err
		}
	}
	if raw := strings.TrimSpace(os.Getenv("KNOWLEDGE_EMBEDDING_CACHE_TTL")); raw != "" {
		ttl, err := time.ParseDuration(raw)
		if err != nil || (ttl != 0 && ttl < time.Second) || ttl > 24*time.Hour {
			return t, fmt.Errorf("invalid KNOWLEDGE_EMBEDDING_CACHE_TTL (expected 0 or 1s..24h)")
		}
		t.cacheTTL = ttl
	}
	rawURL := strings.TrimSpace(os.Getenv("KNOWLEDGE_REDIS_URL"))
	if rawURL == "" {
		t.cacheTTL = 0
		return t, nil
	}
	prefix := strings.TrimSpace(os.Getenv("KNOWLEDGE_REDIS_PREFIX"))
	if prefix == "" {
		prefix = "capability-hub"
	}
	provider := os.Getenv("EMBEDDING_PROVIDER")
	if provider == "" {
		provider = "openai"
	}
	store, err := knowledgeredis.Open(ctx, knowledgeredis.Config{
		URL: rawURL, Prefix: prefix, CacheTTL: t.cacheTTL,
		Provider: provider, Endpoint: strings.TrimRight(os.Getenv("EMBEDDING_BASE_URL"), "/"),
	})
	if err != nil {
		return t, err
	}
	t.store = store
	return t, nil
}

func (t knowledgeTraffic) configure(s *knowledge.Service) {
	s.Quotas = t.quotas
	s.ApplicationQuotas = t.apps
	mode := "local"
	if t.store != nil {
		mode = "redis"
		s.Limiter = t.store
		if t.cacheTTL > 0 {
			s.QueryCache = t.store
		}
	}
	slog.Info("knowledge traffic configured", "limiter", mode, "app_overrides", len(t.apps), "embedding_cache_ttl", t.cacheTTL,
		"search_concurrency", t.quotas.Search.Concurrent, "search_rpm", t.quotas.Search.PerMinute,
		"image_concurrency", t.quotas.Image.Concurrent, "image_rpm", t.quotas.Image.PerMinute)
}

func parseAppQuotas(raw string) (map[string]knowledge.Quotas, error) {
	invalid := errors.New("invalid KNOWLEDGE_APP_QUOTAS: expected application UUIDs and positive search/image quotas")
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var entries []struct {
		ID string `json:"id"`
		knowledge.Quotas
	}
	if dec.Decode(&entries) != nil || entries == nil || dec.Decode(new(any)) != io.EOF {
		return nil, invalid
	}
	out := make(map[string]knowledge.Quotas, len(entries))
	for _, e := range entries {
		id, err := uuid.Parse(e.ID)
		if err != nil || id == uuid.Nil {
			return nil, invalid
		}
		if _, ok := out[id.String()]; ok {
			return nil, invalid
		}
		for _, n := range []int{e.Search.Concurrent, e.Search.PerMinute, e.Image.Concurrent, e.Image.PerMinute} {
			if n < 1 || n > 1000000 {
				return nil, invalid
			}
		}
		out[id.String()] = e.Quotas
	}
	return out, nil
}
