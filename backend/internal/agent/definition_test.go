package agent

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
)

func TestConfigValidation(t *testing.T) {
	id := uuid.NewString()
	base := Config{Name: " 工位 ", Instructions: " 按流程回答 ", ModelID: uuid.NewString(), MaxTokens: 1024}
	if err := base.Normalize(); err != nil || base.Name != "工位" || base.KnowledgeBaseIDs == nil {
		t.Fatal(base, err)
	}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.ModelID = "user-playground" },
		func(c *Config) { c.Instructions = "  " },
		func(c *Config) { c.MaxTokens = 8193 },
		func(c *Config) { c.MemoryTurns = -1 },
		func(c *Config) { c.MemoryTurns = 11 },
		func(c *Config) { c.KnowledgeBaseIDs = []string{id, strings.ToUpper(id)} },
		func(c *Config) { c.KnowledgeBaseIDs = []string{"unknown"} },
	} {
		c := base
		mutate(&c)
		if !errors.Is(c.Normalize(), ErrInvalid) {
			t.Fatal("invalid configuration passed")
		}
	}
}

func TestLifecycleDoesNotServeDraft(t *testing.T) {
	s := State{Status: "draft", Revision: 1}
	step := func(action string, manage, review bool, want error) {
		t.Helper()
		before := s
		err := s.Apply(Change{Revision: s.Revision, Action: action, Reason: "说明"}, manage, review)
		if !errors.Is(err, want) || (err != nil && s != before) {
			t.Fatal(action, s, err)
		}
	}
	step("start", true, false, ErrConflict)
	step("online", true, false, ErrConflict)
	step("submit", true, false, nil)
	step("save", true, false, ErrConflict)
	step("withdraw", true, false, nil)
	step("submit", true, false, nil)
	step("approve", true, false, ErrForbidden)
	step("approve", false, true, nil)
	if s.Running || !s.IsLive || s.PublishedVersion != 1 {
		t.Fatal(s)
	}
	step("start", false, true, ErrForbidden)
	step("start", true, false, nil)
	step("save", true, false, nil)
	step("submit", true, false, nil)
	step("reject", false, true, nil)
	if !s.Running || s.PublishedVersion != 1 || s.Reason == "" {
		t.Fatal(s)
	}
	step("submit", true, false, nil)
	step("approve", true, true, nil)
	if !s.Running || s.PublishedVersion != 2 {
		t.Fatal(s)
	}
	step("offline", true, false, nil)
	if s.IsLive || s.Running {
		t.Fatal(s)
	}
	step("online", true, false, nil)
	if s.Running || s.PublishedVersion != 2 {
		t.Fatal(s)
	}
}

func TestReferencesOnlyIncludeBoundedText(t *testing.T) {
	msg := withReferences("问题", []knowledge.Match{{Title: "规则", Content: strings.Repeat("字", 4000), Images: []knowledge.MatchImage{{URL: "private-url"}}, DocumentID: "private-id"}})
	if strings.Contains(msg, "private-") || strings.Count(msg, "字") != 3000 || !strings.Contains(msg, "问题") {
		t.Fatal("unexpected model context")
	}
}
