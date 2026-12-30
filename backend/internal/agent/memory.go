package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/playground"
)

var (
	ErrConversationBusy = errors.New("agent conversation busy")
	conversationID      = regexp.MustCompile("^[a-zA-Z0-9_.:-]{1,128}$")
)

type Request struct {
	Input          string `json:"input"`
	ConversationID string `json:"conversationId"`
	Reset          bool   `json:"reset"`
}

type Turn struct{ Question, Answer string }
type Conversation struct {
	Scope, Lease string
	Turns        []Turn
	// Keep dependency IDs only. Later questions may derive from prior answers,
	// so dropping a turn cannot silently drop its authorization requirements.
	Documents []knowledge.Match
	Grants    []int64
}
type Memory interface {
	Begin(context.Context, string) (*Conversation, error)
	Commit(context.Context, *Conversation) error
	Release(context.Context, *Conversation) error
	Reset(context.Context, *Conversation) error
}

func memoryScope(in *Invocation, id string) string {
	raw, _ := json.Marshal([]any{in.AgentID, in.Version, in.UserID, in.Revision, in.CredentialID, in.Channel, id})
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func releaseMemory(ctx context.Context, m Memory, c *Conversation) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = m.Release(cleanup, c)
}
func (c *Conversation) history() []playground.Message {
	var out []playground.Message
	for _, turn := range c.Turns {
		out = append(out, playground.Message{Role: "user", Content: turn.Question}, playground.Message{Role: "assistant", Content: turn.Answer})
	}
	return out
}

func (c *Conversation) appendTurn(q, a string, n int, matches []knowledge.Match) {
	c.Turns = append(c.Turns, Turn{q, a})
	total := 0
	for i := len(c.Turns) - 1; i >= 0; i-- {
		total += len(c.Turns[i].Question) + len(c.Turns[i].Answer)
		if total > 64<<10 || len(c.Turns)-i > n {
			c.Turns = c.Turns[i+1:]
			break
		}
	}
	seen := map[string]bool{}
	for _, m := range c.Documents {
		seen[m.VersionID] = true
	}
	for _, m := range matches {
		if !seen[m.VersionID] {
			c.Documents = append(c.Documents, knowledge.Match{DocumentID: m.DocumentID, VersionID: m.VersionID})
			seen[m.VersionID] = true
		}
	}
	// Avoid unbounded provenance for a continuously active conversation.
	if len(c.Documents) > 64 || len(c.Turns) == 0 {
		c.Turns = nil
		c.Documents = nil
	}
}
