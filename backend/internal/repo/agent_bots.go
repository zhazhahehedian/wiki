package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/agentbot"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

type AgentBots struct{ pool *pgxpool.Pool }

func NewAgentBots(pool *pgxpool.Pool) *AgentBots { return &AgentBots{pool: pool} }

func botBinding(c generated.AgentBotCredential) agentbot.Binding {
	return agentbot.Binding{
		ID:           c.ID.String(),
		IssueRequest: agentbot.IssueRequest{Name: c.Name, Channel: c.Channel, BotID: c.BotID},
		Prefix:       c.Prefix, ExpiresAt: c.ExpiresAt,
		LastUsedAt: timePointer(c.LastUsedAt), RevokedAt: timePointer(c.RevokedAt),
	}
}

func botManager(ctx context.Context, q *generated.Queries, userID string, owner uuid.UUID) (string, error) {
	who, err := identity(ctx, q, userID)
	if errors.Is(err, registry.ErrIdentity) {
		return "", agentbot.ErrForbidden
	}
	if err != nil {
		return "", err
	}
	if registry.CredentialID(ctx) != "" || (!who.IsAdmin && owner != ku(userID)) {
		return "", agentbot.ErrForbidden
	}
	return who.OpenID, nil
}

func (r *AgentBots) List(ctx context.Context, userID, slug string) ([]agentbot.Binding, error) {
	q := generated.New(r.pool)
	a, err := q.AgentBotOwner(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, agentbot.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err = botManager(ctx, q, userID, a.OwnerUserID); err != nil {
		return nil, err
	}
	rows, err := q.ListAgentBotCredentials(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	out := make([]agentbot.Binding, 0, len(rows))
	for _, row := range rows {
		out = append(out, botBinding(row))
	}
	return out, nil
}

// Lock in the same order for issue, rotation and revocation. Going offline
// cannot interleave with issuing a credential. Revocation is always allowed.
func (r *AgentBots) change(ctx context.Context, userID, slug, action, previousID string,
	write func(*generated.Queries, uuid.UUID) (generated.AgentBotCredential, error),
) (agentbot.Binding, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return agentbot.Binding{}, err
	}
	defer tx.Rollback(context.Background())
	q := generated.New(tx)
	if err = lockGovernanceRole(ctx, q, userID); err != nil {
		return agentbot.Binding{}, err
	}
	a, err := q.AgentBotLockOwner(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return agentbot.Binding{}, agentbot.ErrNotFound
	}
	if err != nil {
		return agentbot.Binding{}, err
	}
	actor, err := botManager(ctx, q, userID, a.OwnerUserID)
	if err != nil {
		return agentbot.Binding{}, err
	}
	if action != "revoke" && !a.IsLive {
		return agentbot.Binding{}, agentbot.ErrOffline
	}
	c, err := write(q, a.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		if action == "issue" {
			return agentbot.Binding{}, agentbot.ErrConflict
		}
		return agentbot.Binding{}, agentbot.ErrNotFound
	}
	if err != nil {
		return agentbot.Binding{}, err
	}
	detail := map[string]any{"credential_id": c.ID.String(), "channel": c.Channel, "bot_id": c.BotID}
	if previousID != "" {
		detail["previous_credential_id"] = previousID
	}
	if err = writeAudit(ctx, q, actor, "agent.credential."+action, "agent", a.ID.String(), detail); err != nil {
		return agentbot.Binding{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return agentbot.Binding{}, err
	}
	return botBinding(c), nil
}

func (r *AgentBots) Save(ctx context.Context, userID, slug, previousID string, in agentbot.IssueRequest, digest []byte, prefix string) (agentbot.Binding, error) {
	if previousID == "" {
		return r.change(ctx, userID, slug, "issue", "", func(q *generated.Queries, agentID uuid.UUID) (generated.AgentBotCredential, error) {
			return q.IssueAgentBotCredential(ctx, generated.IssueAgentBotCredentialParams{
				AgentID: agentID, Channel: in.Channel, BotID: in.BotID, Name: in.Name, TokenHash: digest, Prefix: prefix,
			})
		})
	}
	return r.change(ctx, userID, slug, "rotate", previousID, func(q *generated.Queries, agentID uuid.UUID) (generated.AgentBotCredential, error) {
		return q.RotateAgentBotCredential(ctx, generated.RotateAgentBotCredentialParams{
			AgentID: agentID, ID: ku(previousID), TokenHash: digest, Prefix: prefix,
		})
	})
}

func (r *AgentBots) Revoke(ctx context.Context, userID, slug, credentialID string) error {
	_, err := r.change(ctx, userID, slug, "revoke", "", func(q *generated.Queries, agentID uuid.UUID) (generated.AgentBotCredential, error) {
		return q.RevokeAgentBotCredential(ctx, generated.RevokeAgentBotCredentialParams{AgentID: agentID, ID: ku(credentialID)})
	})
	return err
}

func (r *AgentBots) Authenticate(ctx context.Context, slug string, digest []byte) (agentbot.Principal, error) {
	c, err := generated.New(r.pool).AuthenticateAgentBot(ctx, generated.AuthenticateAgentBotParams{Slug: slug, TokenHash: digest})
	if errors.Is(err, pgx.ErrNoRows) {
		return agentbot.Principal{}, agentbot.ErrUnauthenticated
	}
	if err != nil {
		return agentbot.Principal{}, err
	}
	if !c.IsLive || !c.Running || c.PublishedVersion == 0 {
		return agentbot.Principal{}, agentbot.ErrOffline
	}
	return agentbot.Principal{AgentID: c.AgentID.String(), Version: int(c.PublishedVersion),
		CredentialID: c.ID.String(), Channel: c.Channel, BotID: c.BotID}, nil
}

func (r *AgentBots) Current(ctx context.Context, p agentbot.Principal) error {
	c, err := generated.New(r.pool).CurrentAgentBot(ctx, generated.CurrentAgentBotParams{
		AgentID: ku(p.AgentID), ID: ku(p.CredentialID), Channel: p.Channel, BotID: p.BotID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return agentbot.ErrUnauthenticated
	}
	if err != nil {
		return err
	}
	if !c.IsLive || !c.Running {
		return agentbot.ErrOffline
	}
	if int(c.PublishedVersion) != p.Version {
		return agentbot.ErrConflict
	}
	return nil
}
