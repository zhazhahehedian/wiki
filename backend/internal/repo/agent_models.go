package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/agentmodel"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

type AgentModels struct {
	pool *pgxpool.Pool
	q    *generated.Queries
}

func NewAgentModels(pool *pgxpool.Pool) *AgentModels {
	return &AgentModels{pool, generated.New(pool)}
}

func modelMetadata(row generated.GetAgentModelRow) agentmodel.Profile {
	return agentmodel.Profile{
		ID: row.ID.String(), Name: row.Name, Protocol: row.Protocol, BaseURL: row.BaseUrl,
		Model: row.Model, MaxConcurrency: int(row.MaxConcurrency), Enabled: row.Enabled, Version: row.Version,
	}
}

func modelProfile(row generated.AgentModelProfile) agentmodel.Profile {
	return modelMetadata(generated.GetAgentModelRow{
		ID: row.ID, Name: row.Name, Protocol: row.Protocol, BaseUrl: row.BaseUrl,
		Model: row.Model, MaxConcurrency: row.MaxConcurrency, Enabled: row.Enabled, Version: row.Version,
	})
}

func (r *AgentModels) List(ctx context.Context) ([]agentmodel.Profile, error) {
	rows, err := r.q.ListAgentModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]agentmodel.Profile, 0, len(rows))
	for _, row := range rows {
		out = append(out, modelMetadata(generated.GetAgentModelRow(row)))
	}
	return out, nil
}

func (r *AgentModels) Get(ctx context.Context, id string) (agentmodel.Profile, error) {
	profileID, err := uuid.Parse(id)
	if err != nil {
		return agentmodel.Profile{}, agentmodel.ErrInvalid
	}
	row, err := r.q.GetAgentModel(ctx, profileID)
	if errors.Is(err, pgx.ErrNoRows) {
		return agentmodel.Profile{}, agentmodel.ErrNotFound
	}
	return modelMetadata(row), err
}

func (r *AgentModels) Save(ctx context.Context, actorID string, p agentmodel.Profile, ciphertext []byte) (agentmodel.Profile, error) {
	var empty agentmodel.Profile
	id, err := uuid.Parse(p.ID)
	if err != nil {
		return empty, agentmodel.ErrInvalid
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(context.Background())
	q := r.q.WithTx(tx)
	if err = lockGovernanceRole(ctx, q, actorID); err != nil {
		return empty, err
	}
	who, err := identity(ctx, q, actorID)
	if err != nil {
		return empty, err
	}
	if !who.IsAdmin || registry.CredentialID(ctx) != "" {
		return empty, agentmodel.ErrForbidden
	}
	action := "create_agent_model"
	var row generated.AgentModelProfile
	if p.Version == 0 {
		row, err = q.CreateAgentModel(ctx, generated.CreateAgentModelParams{
			ID: id, Name: p.Name, Protocol: p.Protocol, Model: p.Model, BaseUrl: p.BaseURL,
			MaxConcurrency: int32(p.MaxConcurrency), KeyCiphertext: ciphertext,
		})
	} else {
		action = "update_agent_model"
		row, err = q.UpdateAgentModel(ctx, generated.UpdateAgentModelParams{
			ID: id, Enabled: p.Enabled, Version: p.Version,
			MaxConcurrency: int32(p.MaxConcurrency), NewKey: ciphertext,
		})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, agentmodel.ErrConflict
	}
	if err != nil {
		return empty, err
	}
	if err := writeAudit(ctx, q, who.OpenID, action, "agent_model", row.ID.String(), map[string]any{
		"version": row.Version, "enabled": row.Enabled, "max_concurrency": row.MaxConcurrency,
		"key_rotated": p.Version != 0 && ciphertext != nil,
	}); err != nil {
		return empty, err
	}
	if err := tx.Commit(ctx); err != nil {
		return empty, err
	}
	return modelProfile(row), nil
}

func (r *AgentModels) Acquire(ctx context.Context, id string, ttlSeconds int32) (agentmodel.Lease, error) {
	var empty agentmodel.Lease
	profileID, err := uuid.Parse(id)
	if err != nil {
		return empty, agentmodel.ErrInvalid
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(context.Background())
	q := r.q.WithTx(tx)
	// Serialize admissions and profile changes. Subsequent statements use
	// fresh read-committed snapshots to count the previous holder's lease.
	row, err := q.LockAgentModel(ctx, profileID)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, agentmodel.ErrNotFound
	}
	if err != nil {
		return empty, err
	}
	if !row.Enabled {
		return empty, agentmodel.ErrDisabled
	}
	if err := q.ExpireAgentModelLeases(ctx, profileID); err != nil {
		return empty, err
	}
	leaseID, err := q.AcquireAgentModelLease(ctx, generated.AcquireAgentModelLeaseParams{
		ProfileID: profileID, MaxConcurrency: row.MaxConcurrency, TtlSeconds: ttlSeconds,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, agentmodel.ErrBusy
	}
	if err != nil {
		return empty, err
	}
	if err := tx.Commit(ctx); err != nil {
		return empty, err
	}
	return agentmodel.Lease{ID: leaseID.String(), Profile: modelProfile(row), Ciphertext: row.KeyCiphertext}, nil
}

func (r *AgentModels) Release(ctx context.Context, id string) error {
	leaseID, err := uuid.Parse(id)
	if err != nil {
		return agentmodel.ErrInvalid
	}
	return r.q.ReleaseAgentModelLease(ctx, leaseID)
}
