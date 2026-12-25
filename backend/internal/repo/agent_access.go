package repo

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/agentaccess"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

type AgentAccessRepository struct{ q *generated.Queries }

func NewAgentAccessRepository(pool *pgxpool.Pool) *AgentAccessRepository {
	return &AgentAccessRepository{generated.New(pool)}
}

func (r *AgentAccessRepository) AuditAgentAccess(ctx context.Context, a agentaccess.Audit) error {
	p := a.Principal
	return r.q.AuditAgentAccess(ctx, generated.AuditAgentAccessParams{
		PrincipalKind: p.Kind, UserID: kn(p.UserID), ApplicationID: kn(p.ApplicationID), CredentialID: ku(p.CredentialID),
		Tool: a.Tool, RequestID: a.RequestID, Status: int32(a.Status), ResultCount: int32(a.Count), DurationMs: a.Duration.Milliseconds(),
	})
}
