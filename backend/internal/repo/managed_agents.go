package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/agent"
	"github.com/zenith-wang/it-wiki/backend/internal/agentmodel"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

type ManagedAgents struct {
	pool             *pgxpool.Pool
	knowledgeEnabled bool
	membership       agentMembership
}

func NewManagedAgents(pool *pgxpool.Pool, knowledgeEnabled bool) *ManagedAgents {
	return &ManagedAgents{pool: pool, knowledgeEnabled: knowledgeEnabled}
}

func (r *ManagedAgents) WithMembership(m agentMembership) *ManagedAgents {
	r.membership = m
	return r
}

func agentState(a generated.ManagedAgent) agent.State {
	return agent.State{Revision: a.Revision, Status: a.Status, Reason: a.Reason, PublishedVersion: a.PublishedVersion, IsLive: a.IsLive, Running: a.Running}
}

func (r *ManagedAgents) List(ctx context.Context, user string) (agent.Workspace, error) {
	q := generated.New(r.pool)
	var out agent.Workspace
	who, err := identity(ctx, q, user)
	if err != nil {
		return out, err
	}
	out.IsAdmin, out.CanReview = who.IsAdmin, who.CanReview(ctx)
	rows, err := q.ListManagedAgents(ctx, generated.ListManagedAgentsParams{UserID: ku(user), IsAdmin: out.IsAdmin, CanReview: out.CanReview})
	if err != nil {
		return out, err
	}
	out.Items = make([]agent.Item, 0, len(rows))
	for _, row := range rows {
		a := row.ManagedAgent
		item := agent.Item{State: agentState(a), Slug: a.Slug, OwnerName: row.OwnerName, CanManage: who.IsAdmin || a.OwnerUserID == ku(user), UpdatedAt: a.UpdatedAt}
		if err = json.Unmarshal(a.Draft, &item.Draft); err != nil {
			return out, err
		}
		if item.CanManage && a.PublishedVersion > 0 {
			if err = json.Unmarshal(row.Published, &item.Published); err != nil {
				return out, err
			}
		}
		out.Items = append(out.Items, item)
	}
	if !r.knowledgeEnabled {
		out.Bases = []agent.Base{}
		return out, nil
	}
	bases, err := q.ManagedAgentBases(ctx, generated.ManagedAgentBasesParams{UserID: ku(user), IsAdmin: who.IsAdmin})
	if err != nil {
		return out, err
	}
	out.Bases = make([]agent.Base, 0, len(bases))
	for _, b := range bases {
		out.Bases = append(out.Bases, agent.Base{ID: b.ID.String(), Name: b.Name})
	}
	return out, nil
}

// A management grant is required, even for company-visible bases. An admin
// editing someone else's Agent cannot delegate their own broader access.
func (r *ManagedAgents) checkConfig(ctx context.Context, q *generated.Queries, owner string, c agent.Config) ([]uuid.UUID, error) {
	enabled, err := q.CheckAgentModelEnabled(ctx, ku(c.ModelID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, agentmodel.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, agentmodel.ErrDisabled
	}
	if len(c.Tools) > 0 {
		if err := checkAgentTools(ctx, q, owner, c.Tools); err != nil {
			return nil, err
		}
	}
	ids := make([]uuid.UUID, 0, len(c.KnowledgeBaseIDs))
	if len(c.KnowledgeBaseIDs) == 0 {
		return ids, nil
	}
	if !r.knowledgeEnabled {
		return nil, agent.ErrKnowledge
	}
	if err := lockGovernanceRole(ctx, q, owner); err != nil {
		return nil, err
	}
	who, err := identity(ctx, q, owner)
	if err != nil {
		return nil, err
	}
	for _, id := range c.KnowledgeBaseIDs {
		b, err := q.KnowledgeShareLockBase(ctx, ku(id))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, agent.ErrKnowledge
		}
		if err != nil {
			return nil, err
		}
		if !who.IsAdmin && ks(b.OwnerUserID) != owner {
			return nil, agent.ErrKnowledge
		}
		eligible, err := q.ManagedAgentBaseEligible(ctx, b.ID)
		if err != nil {
			return nil, err
		}
		if !eligible {
			return nil, agent.ErrKnowledge
		}
		ids = append(ids, b.ID)
	}
	return ids, nil
}

func (r *ManagedAgents) Change(ctx context.Context, user string, in agent.Change) error {
	if err := in.Validate(); err != nil {
		return err
	}
	return retryAgentMembership(ctx, r.membership, func() error {
		return r.change(ctx, user, in)
	})
}

func (r *ManagedAgents) change(ctx context.Context, user string, in agent.Change) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	q := generated.New(tx)
	if err = lockGovernanceRole(ctx, q, user); err != nil {
		return err
	}
	who, err := identity(ctx, q, user)
	if err != nil {
		return err
	}
	if registry.CredentialID(ctx) != "" {
		return agent.ErrForbidden
	}

	var id uuid.UUID
	detail := map[string]any{"slug": in.Slug, "revision": in.Revision + 1}
	if in.Action == "create" {
		if _, err = r.checkConfig(ctx, q, user, in.Draft); err != nil {
			return err
		}
		raw, err := json.Marshal(in.Draft)
		if err != nil {
			return err
		}
		id, err = q.CreateManagedAgent(ctx, generated.CreateManagedAgentParams{Slug: in.Slug, OwnerUserID: ku(user), Draft: raw})
		if errors.Is(err, pgx.ErrNoRows) {
			return agent.ErrConflict
		}
		if err != nil {
			return err
		}
	} else {
		a, err := q.LockManagedAgent(ctx, in.Slug)
		if errors.Is(err, pgx.ErrNoRows) {
			return agent.ErrNotFound
		}
		if err != nil {
			return err
		}
		id = a.ID
		state := agentState(a)
		if err = state.Apply(in, who.IsAdmin || a.OwnerUserID == ku(user), who.CanReview(ctx)); err != nil {
			return err
		}
		if in.Action == "save" {
			a.Draft, err = json.Marshal(in.Draft)
			if err != nil {
				return err
			}
		}
		if err = r.checkChange(ctx, q, a, state, in.Action, user, detail); err != nil {
			return err
		}
		err = q.UpdateManagedAgent(ctx, generated.UpdateManagedAgentParams{ID: id, Draft: a.Draft, Status: state.Status, Reason: state.Reason, PublishedVersion: state.PublishedVersion, IsLive: state.IsLive, Running: state.Running})
		if err != nil {
			return err
		}
		detail["version"] = state.PublishedVersion
	}
	if err = writeAudit(ctx, q, who.OpenID, "agent."+in.Action, "agent", id.String(), detail); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *ManagedAgents) checkChange(ctx context.Context, q *generated.Queries, a generated.ManagedAgent, state agent.State, action, user string, detail map[string]any) error {
	raw := a.Draft
	switch action {
	case "save", "submit", "approve":
	case "online", "start":
		var err error
		raw, err = q.ManagedAgentVersion(ctx, generated.ManagedAgentVersionParams{AgentID: a.ID, Version: a.PublishedVersion})
		if err != nil {
			return err
		}
	default:
		// Stopping, withdrawing or rejecting is possible even with broken dependencies.
		return nil
	}
	var cfg agent.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	ids, err := r.checkConfig(ctx, q, a.OwnerUserID.String(), cfg)
	if err != nil {
		return err
	}
	if action != "approve" {
		return nil
	}
	detail["knowledge_base_ids"] = ids
	detail["model_id"] = cfg.ModelID
	detail["tools"] = cfg.Tools
	detail["memory_turns"] = cfg.MemoryTurns
	return q.PublishManagedAgent(ctx, generated.PublishManagedAgentParams{AgentID: a.ID, Version: state.PublishedVersion, Config: raw, ModelID: ku(cfg.ModelID), KnowledgeBaseIds: ids, ApprovedBy: ku(user)})
}

// Draft reads are serialized with edits. The transaction ends before any
// retrieval or model call; a stale browser cannot test an unseen revision.
func (r *ManagedAgents) Draft(ctx context.Context, user, slug string, revision int64) (string, agent.Config, error) {
	var id string
	var cfg agent.Config
	err := retryAgentMembership(ctx, r.membership, func() error {
		var err error
		id, cfg, err = r.draft(ctx, user, slug, revision)
		return err
	})
	return id, cfg, err
}

func (r *ManagedAgents) draft(ctx context.Context, user, slug string, revision int64) (string, agent.Config, error) {
	var cfg agent.Config
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return "", cfg, err
	}
	defer tx.Rollback(context.Background())
	q := generated.New(tx)
	who, err := identity(ctx, q, user)
	if err != nil {
		return "", cfg, err
	}
	a, err := q.LockManagedAgent(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", cfg, agent.ErrNotFound
	}
	if err != nil {
		return "", cfg, err
	}
	if !who.IsAdmin && a.OwnerUserID != ku(user) {
		return "", cfg, agent.ErrForbidden
	}
	if a.Revision != revision {
		return "", cfg, agent.ErrConflict
	}
	if err = json.Unmarshal(a.Draft, &cfg); err != nil {
		return "", cfg, err
	}
	if _, err = r.checkConfig(ctx, q, a.OwnerUserID.String(), cfg); err != nil {
		return "", cfg, err
	}
	return a.ID.String(), cfg, tx.Commit(ctx)
}

func (r *ManagedAgents) Version(ctx context.Context, id string, version int) (agent.Config, error) {
	var cfg agent.Config
	raw, err := generated.New(r.pool).ManagedAgentVersion(ctx, generated.ManagedAgentVersionParams{AgentID: ku(id), Version: int32(version)})
	if err != nil {
		return cfg, err
	}
	err = json.Unmarshal(raw, &cfg)
	return cfg, err
}

func (r *ManagedAgents) Audit(ctx context.Context, in agent.Invocation, status int, duration time.Duration) error {
	return generated.New(r.pool).AuditManagedAgentInvocation(ctx, generated.AuditManagedAgentInvocationParams{
		AgentID: ku(in.AgentID), Version: int32(in.Version), DraftRevision: in.Revision, UserID: kn(in.UserID),
		CredentialID: kn(in.CredentialID), Channel: in.Channel, BotID: in.BotID, RequestID: registry.RequestID(ctx), Status: int32(status), DurationMs: duration.Milliseconds(),
		Tools: append([]string{}, in.Tools...),
	})
}
