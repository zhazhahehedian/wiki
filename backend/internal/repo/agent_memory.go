package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/agent"
	"github.com/zenith-wang/it-wiki/backend/internal/domain/ports"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

type AgentMemory struct {
	q         *generated.Queries
	protector ports.TokenProtector
}

func NewAgentMemory(pool *pgxpool.Pool, p ports.TokenProtector) *AgentMemory {
	return &AgentMemory{generated.New(pool), p}
}

func (m *AgentMemory) Begin(ctx context.Context, scope string) (*agent.Conversation, error) {
	lease := uuid.New()
	data, err := m.q.BeginAgentMemory(ctx, generated.BeginAgentMemoryParams{ScopeHash: scope, LeaseID: lease})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, agent.ErrConversationBusy
	}
	if err != nil {
		return nil, err
	}
	state := &agent.Conversation{Scope: scope, Lease: lease.String()}
	if len(data) == 0 {
		return state, nil
	}
	plain, err := m.protector.Decrypt(data)
	var saved agent.Conversation
	if err != nil || json.Unmarshal([]byte(plain), &saved) != nil || saved.Scope != scope {
		_ = m.Release(ctx, state)
		return nil, agent.ErrConflict
	}
	saved.Lease = state.Lease
	return &saved, nil
}

func (m *AgentMemory) Commit(ctx context.Context, state *agent.Conversation) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	data, err := m.protector.Encrypt(string(raw))
	if err != nil {
		return err
	}
	n, err := m.q.CommitAgentMemory(ctx, generated.CommitAgentMemoryParams{ScopeHash: state.Scope, LeaseID: ku(state.Lease), Ciphertext: data})
	if err == nil && n != 1 {
		return agent.ErrConversationBusy
	}
	return err
}
func (m *AgentMemory) Release(ctx context.Context, state *agent.Conversation) error {
	return m.q.ReleaseAgentMemory(ctx, generated.ReleaseAgentMemoryParams{ScopeHash: state.Scope, LeaseID: ku(state.Lease)})
}
func (m *AgentMemory) Reset(ctx context.Context, state *agent.Conversation) error {
	return m.q.ResetAgentMemory(ctx, generated.ResetAgentMemoryParams{ScopeHash: state.Scope, LeaseID: ku(state.Lease)})
}
