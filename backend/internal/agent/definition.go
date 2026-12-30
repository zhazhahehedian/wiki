// Package agent defines a single configuration-driven runtime for managed Agents.
package agent

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/zenith-wang/it-wiki/backend/internal/agentmodel"
	"github.com/zenith-wang/it-wiki/backend/internal/agenttool"
)

var (
	ErrInvalid   = errors.New("invalid agent configuration")
	ErrForbidden = errors.New("agent permission denied")
	ErrConflict  = errors.New("agent state changed")
	ErrNotFound  = errors.New("agent not found")
	ErrKnowledge = errors.New("knowledge grant unavailable")
	slugPattern  = regexp.MustCompile("^[a-z][a-z0-9-]{1,63}$")
)

type Config struct {
	Name             string          `json:"name"`
	Description      string          `json:"description"`
	Instructions     string          `json:"instructions"`
	ModelID          string          `json:"modelId"`
	MaxTokens        int             `json:"maxTokens"`
	KnowledgeBaseIDs []string        `json:"knowledgeBaseIds"`
	MemoryTurns      int             `json:"memoryTurns"`
	Tools            []agenttool.Ref `json:"tools,omitempty"`
}

// Normalize UUIDs before deduplicating, checking grants or serializing.
func (c *Config) Normalize() error {
	c.Name = strings.TrimSpace(c.Name)
	c.Description = strings.TrimSpace(c.Description)
	c.Instructions = strings.TrimSpace(c.Instructions)
	if c.Name == "" || utf8.RuneCountInString(c.Name) > 80 || strings.IndexFunc(c.Name, unicode.IsControl) >= 0 ||
		utf8.RuneCountInString(c.Description) > 500 || c.Instructions == "" || utf8.RuneCountInString(c.Instructions) > 16000 ||
		c.MaxTokens < 1 || c.MaxTokens > 8192 || len(c.KnowledgeBaseIDs) > 5 ||
		strings.ContainsRune(c.Description, 0) || strings.ContainsRune(c.Instructions, 0) {
		return ErrInvalid
	}
	model, err := uuid.Parse(c.ModelID)
	if err != nil || model == uuid.Nil {
		return ErrInvalid
	}
	c.ModelID = model.String()
	ids := make([]string, 0, len(c.KnowledgeBaseIDs))
	for _, raw := range c.KnowledgeBaseIDs {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil || slices.Contains(ids, id.String()) {
			return ErrInvalid
		}
		ids = append(ids, id.String())
	}
	c.KnowledgeBaseIDs = ids
	if c.MemoryTurns < 0 || c.MemoryTurns > 10 || len(c.Tools) > 8 {
		return ErrInvalid
	}
	for i, ref := range c.Tools {
		if !ref.Valid() || slices.Contains(c.Tools[:i], ref) {
			return ErrInvalid
		}
	}
	return nil
}

type State struct {
	Revision         int64  `json:"revision"`
	Status           string `json:"status"`
	Reason           string `json:"reason"`
	PublishedVersion int32  `json:"publishedVersion"`
	IsLive           bool   `json:"isLive"`
	Running          bool   `json:"running"`
}
type Item struct {
	State
	Slug      string    `json:"slug"`
	OwnerName string    `json:"ownerName"`
	CanManage bool      `json:"canManage"`
	Draft     Config    `json:"draft"`
	Published *Config   `json:"published,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}
type Base struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type Workspace struct {
	IsAdmin   bool                 `json:"isAdmin"`
	CanReview bool                 `json:"canReview"`
	Items     []Item               `json:"items"`
	Bases     []Base               `json:"bases"`
	Models    []agentmodel.Profile `json:"models"`
	Tools     []agenttool.Tool     `json:"tools"`
}

type Change struct {
	Slug, Action, Reason string
	Revision             int64
	Draft                Config
}

func (in *Change) Validate() error {
	if !slugPattern.MatchString(in.Slug) || (in.Action != "create" && in.Revision < 1) {
		return ErrInvalid
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if utf8.RuneCountInString(in.Reason) > 500 || strings.ContainsRune(in.Reason, 0) || (in.Action == "reject" && in.Reason == "") {
		return ErrInvalid
	}
	switch in.Action {
	case "create", "save":
		return in.Draft.Normalize()
	case "submit", "approve", "reject", "withdraw", "start", "stop", "offline", "online":
		return nil
	default:
		return ErrInvalid
	}
}

// Apply is called under the Agent row lock. Lifecycle operations always
// target the approved snapshot, even when a newer draft is being reviewed.
func (s *State) Apply(in Change, manage, review bool) error {
	if in.Action == "approve" || in.Action == "reject" {
		if !review {
			return ErrForbidden
		}
	} else if !manage {
		return ErrForbidden
	}
	if in.Revision != s.Revision {
		return ErrConflict
	}
	switch {
	case in.Action == "save" && s.Status != "in_review", in.Action == "withdraw" && s.Status == "in_review":
		s.Status, s.Reason = "draft", ""
	case in.Action == "submit" && (s.Status == "draft" || s.Status == "rejected"):
		s.Status, s.Reason = "in_review", ""
	case in.Action == "approve" && s.Status == "in_review":
		s.PublishedVersion++
		s.Status, s.Reason, s.IsLive = "published", "", true
	case in.Action == "reject" && s.Status == "in_review":
		s.Status, s.Reason = "rejected", in.Reason
	case in.Action == "offline" && s.IsLive:
		s.Running, s.IsLive = false, false
	case in.Action == "online" && !s.IsLive && s.PublishedVersion > 0:
		s.IsLive = true
	case in.Action == "start" && s.IsLive && !s.Running:
		s.Running = true
	case in.Action == "stop" && s.Running:
		s.Running = false
	default:
		return ErrConflict
	}
	s.Revision++
	return nil
}

type Store interface {
	List(context.Context, string) (Workspace, error)
	Change(context.Context, string, Change) error
	Draft(context.Context, string, string, int64) (string, Config, error)
	Version(context.Context, string, int) (Config, error)
	Audit(context.Context, Invocation, int, time.Duration) error
}
