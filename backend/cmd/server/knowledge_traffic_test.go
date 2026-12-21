package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
)

func clearTrafficEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"REDIS_URL", "REDIS_PREFIX", "EMBEDDING_CACHE_TTL", "APP_QUOTAS", "SEARCH_CONCURRENCY", "SEARCH_RPM", "IMAGE_CONCURRENCY", "IMAGE_RPM"} {
		t.Setenv("KNOWLEDGE_"+name, "")
	}
}

func TestKnowledgeQuotaConfig(t *testing.T) {
	clearTrafficEnv(t)
	traffic, err := loadKnowledgeTraffic(t.Context())
	if err != nil || traffic.store != nil || traffic.quotas != knowledge.DefaultQuotas() || traffic.cacheTTL != 0 {
		t.Fatal("single-process defaults", err)
	}
	const id = "12345678-1234-1234-1234-123456789012"
	const app = `{"id":"` + id + `","search":{"concurrent":16,"per_minute":120},"image":{"concurrent":40,"per_minute":600}}`
	t.Setenv("KNOWLEDGE_APP_QUOTAS", "["+app+"]")
	t.Setenv("KNOWLEDGE_SEARCH_RPM", "70")
	traffic, err = loadKnowledgeTraffic(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s := knowledge.New(nil, nil, nil, 0)
	traffic.configure(s)
	if s.Quotas.Search.PerMinute != 70 || s.ApplicationQuotas[id].Search.Concurrent != 16 || s.ApplicationQuotas[id].Image.PerMinute != 600 {
		t.Fatal("overrides not applied")
	}
	for _, raw := range []string{"null", "[" + app + "," + app + "]", "[" + app + "]{}", "[{}]", strings.Replace("["+app+"]", "concurrent", "incorrect", 1), strings.Replace("["+app+"]", "600", "0", 1)} {
		if _, err := parseAppQuotas(raw); err == nil {
			t.Fatal("invalid quota accepted", raw)
		}
	}
}

func TestKnowledgeRejectsBadTrafficConfig(t *testing.T) {
	for name, value := range map[string]string{
		"KNOWLEDGE_REDIS_URL":           "redis://:private-credential@:/invalid",
		"KNOWLEDGE_EMBEDDING_CACHE_TTL": "25h",
		"KNOWLEDGE_SEARCH_RPM":          "0",
		"KNOWLEDGE_IMAGE_CONCURRENCY":   "-1",
		"KNOWLEDGE_APP_QUOTAS":          "private-credential",
	} {
		t.Run(name, func(t *testing.T) {
			clearTrafficEnv(t)
			t.Setenv(name, value)
			if _, err := loadKnowledgeTraffic(t.Context()); err == nil || strings.Contains(err.Error(), "private-credential") {
				t.Fatal("invalid setting accepted or leaked")
			}
		})
	}
}

func TestKnowledgeRedisCacheSwitch(t *testing.T) {
	raw := os.Getenv("KNOWLEDGE_TEST_REDIS_URL")
	if raw == "" {
		t.Skip("KNOWLEDGE_TEST_REDIS_URL not set")
	}
	clearTrafficEnv(t)
	t.Setenv("KNOWLEDGE_REDIS_URL", raw)
	t.Setenv("KNOWLEDGE_REDIS_PREFIX", "wiki-config-"+uuid.NewString())
	for _, ttl := range []string{"", "0"} {
		t.Setenv("KNOWLEDGE_EMBEDDING_CACHE_TTL", ttl)
		traffic, err := loadKnowledgeTraffic(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer traffic.store.Close()
		s := knowledge.New(nil, nil, nil, 0)
		traffic.configure(s)
		if s.Limiter != traffic.store || (s.QueryCache == nil) != (ttl == "0") || (ttl == "" && traffic.cacheTTL != time.Hour) {
			t.Fatal("limiter/cache mismatch")
		}
	}
}
