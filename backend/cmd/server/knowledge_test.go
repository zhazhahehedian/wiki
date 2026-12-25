package main

import (
	"testing"
	"time"

	"github.com/zenith-wang/it-wiki/backend/internal/config"
)

func TestKnowledgeRejectsInvalidEmbeddingProviderBeforeDatabaseAccess(t *testing.T) {
	t.Setenv("EMBEDDING_MODEL", "tongyi-embedding-vision-plus-2026-03-06")
	t.Setenv("EMBEDDING_BASE_URL", "https://dashscope.aliyuncs.com/api/v1")
	t.Setenv("EMBEDDING_API_KEY", "fixture")
	t.Setenv("EMBEDDING_DIM", "1024")
	t.Setenv("KNOWLEDGE_OPTIMIZER_BASE_URL", "")
	t.Setenv("KNOWLEDGE_OPTIMIZER_API_KEY", "")
	t.Setenv("KNOWLEDGE_OPTIMIZER_MODEL", "")
	t.Setenv("EMBEDDING_PROVIDER", "unknown")
	if _, _, err := buildKnowledge(nil, nil, nil, knowledgeTraffic{}); err == nil {
		t.Fatal("unknown provider accepted")
	}
	t.Setenv("EMBEDDING_PROVIDER", "dashscope")
	t.Setenv("EMBEDDING_DIM", "1536")
	if _, _, err := buildKnowledge(nil, nil, nil, knowledgeTraffic{}); err == nil {
		t.Fatal("unsupported dimension accepted")
	}
}

func TestKnowledgeRejectsPartialOptimizerConfiguration(t *testing.T) {
	for _, key := range []string{"EMBEDDING_MODEL", "EMBEDDING_BASE_URL", "EMBEDDING_API_KEY", "KNOWLEDGE_MIN_SCORE", "KNOWLEDGE_OPTIMIZER_BASE_URL", "KNOWLEDGE_OPTIMIZER_API_KEY", "KNOWLEDGE_OPTIMIZER_MODEL"} {
		t.Setenv(key, "")
	}
	t.Setenv("KNOWLEDGE_OPTIMIZER_MODEL", "fixture")
	if _, _, err := buildKnowledge(nil, nil, nil, knowledgeTraffic{}); err == nil {
		t.Fatal("partial optimizer config accepted")
	}
}

func TestKnowledgeRejectsPartialVisionConfiguration(t *testing.T) {
	for _, key := range []string{"EMBEDDING_MODEL", "EMBEDDING_BASE_URL", "EMBEDDING_API_KEY", "KNOWLEDGE_MIN_SCORE", "KNOWLEDGE_OPTIMIZER_BASE_URL", "KNOWLEDGE_OPTIMIZER_API_KEY", "KNOWLEDGE_OPTIMIZER_MODEL", "KNOWLEDGE_VISION_BASE_URL", "KNOWLEDGE_VISION_API_KEY"} {
		t.Setenv(key, "")
	}
	t.Setenv("KNOWLEDGE_VISION_MODEL", "qwen3.7-plus")
	if _, _, err := buildKnowledge(nil, nil, nil, knowledgeTraffic{}); err == nil {
		t.Fatal("partial vision config accepted")
	}
}

func TestKnowledgeJudgeConfiguration(t *testing.T) {
	for _, key := range []string{"KNOWLEDGE_JUDGE_BASE_URL", "KNOWLEDGE_JUDGE_API_KEY", "KNOWLEDGE_JUDGE_MODEL", "KNOWLEDGE_JUDGE_CONCURRENCY"} {
		t.Setenv(key, "")
	}
	if judge, err := buildKnowledgeJudge(); err != nil || judge != nil {
		t.Fatal("unconfigured judge should be disabled")
	}
	t.Setenv("KNOWLEDGE_JUDGE_BASE_URL", "https://judge.test/v1")
	t.Setenv("KNOWLEDGE_JUDGE_MODEL", "fixture")
	if _, err := buildKnowledgeJudge(); err == nil {
		t.Fatal("partial judge configuration accepted")
	}
	t.Setenv("KNOWLEDGE_JUDGE_API_KEY", "fixture")
	for _, value := range []string{"", "1", "8"} {
		t.Setenv("KNOWLEDGE_JUDGE_CONCURRENCY", value)
		if judge, err := buildKnowledgeJudge(); err != nil || judge == nil {
			t.Fatal(value, err)
		}
	}
	for _, value := range []string{"bad", "0", "9"} {
		t.Setenv("KNOWLEDGE_JUDGE_CONCURRENCY", value)
		if _, err := buildKnowledgeJudge(); err == nil {
			t.Fatal("invalid concurrency accepted", value)
		}
	}
}

func TestKnowledgeRejectsInvalidScoreConfiguration(t *testing.T) {
	for _, key := range []string{"EMBEDDING_MODEL", "EMBEDDING_BASE_URL", "EMBEDDING_API_KEY"} {
		t.Setenv(key, "")
	}
	for _, value := range []string{"NaN", "Inf", "-0.1", "1.1", "invalid"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("KNOWLEDGE_MIN_SCORE", value)
			if _, _, e := buildKnowledge(nil, nil, nil, knowledgeTraffic{}); e == nil {
				t.Fatal("invalid threshold accepted")
			}
		})
	}
}

func TestResolveKnowledgePublicBaseURLAndTTL(t *testing.T) {
	got, err := resolveKnowledgePublicBaseURL("https://hub.example.com/", "http://localhost:8080/api/v1/auth/feishu/callback", "http://localhost:3000")
	if err != nil || got != "https://hub.example.com" {
		t.Fatalf("explicit base = %q, %v", got, err)
	}
	got, err = resolveKnowledgePublicBaseURL("", "https://hub.sn0w.icu/api/v1/auth/feishu/callback", "http://localhost:3000")
	if err != nil || got != "https://hub.sn0w.icu" {
		t.Fatalf("redirect fallback = %q, %v", got, err)
	}
	got, err = resolveKnowledgePublicBaseURL("", "", "https://hub.sn0w.icu/")
	if err != nil || got != "https://hub.sn0w.icu" {
		t.Fatalf("frontend origin fallback = %q, %v", got, err)
	}
	if _, err := resolveKnowledgePublicBaseURL("ftp://bad.example.com", "", ""); err == nil {
		t.Fatal("invalid scheme accepted")
	}
	if _, err := resolveKnowledgePublicBaseURL("https://hub.example.com?x=1", "", ""); err == nil {
		t.Fatal("query string accepted")
	}
	if d, err := parseKnowledgeImageURLTTL("30m"); err != nil || d != 30*time.Minute {
		t.Fatalf("valid ttl = %v, %v", d, err)
	}
	if _, err := parseKnowledgeImageURLTTL("10s"); err == nil {
		t.Fatal("too-short ttl accepted")
	}
	if _, err := parseKnowledgeImageURLTTL("48h"); err == nil {
		t.Fatal("too-long ttl accepted")
	}
	t.Setenv("EMBEDDING_MODEL", "")
	t.Setenv("EMBEDDING_BASE_URL", "")
	t.Setenv("EMBEDDING_API_KEY", "")
	t.Setenv("KNOWLEDGE_PUBLIC_BASE_URL", "not-a-url")
	if _, _, err := buildKnowledge(nil, nil, &config.Config{}, knowledgeTraffic{}); err == nil {
		t.Fatal("invalid KNOWLEDGE_PUBLIC_BASE_URL accepted")
	}
}
