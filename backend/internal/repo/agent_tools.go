package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/agenttool"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

type agentMembership interface {
	EnsureMembership(context.Context, string) error
}

type AgentTools struct {
	pool       *pgxpool.Pool
	membership agentMembership
}

func NewAgentTools(pool *pgxpool.Pool) *AgentTools { return &AgentTools{pool: pool} }

func (r *AgentTools) WithMembership(m agentMembership) *AgentTools {
	r.membership = m
	return r
}

// GovernanceIdentity returns no department IDs when the directory cache
// expires. Only the directory service can distinguish this from an empty set.
type missingAgentMembership struct{ owner string }

func (e *missingAgentMembership) Error() string { return agenttool.ErrUnavailable.Error() }
func (e *missingAgentMembership) Unwrap() error { return agenttool.ErrUnavailable }

// Refresh once, after any transaction has released its locks. The retried
// operation must recheck the actor, revision, grants and owner's visibility.
func retryAgentMembership(ctx context.Context, m agentMembership, run func() error) error {
	err := run()
	var missing *missingAgentMembership
	if m == nil || !errors.As(err, &missing) {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if m.EnsureMembership(ctx, missing.owner) != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return agenttool.ErrUnavailable
	}
	return run()
}

func visibleTools(ctx context.Context, q *generated.Queries, user string, who registry.Identity, filter agenttool.Ref) ([]agenttool.Record, error) {
	rows, err := q.AgentToolCatalog(ctx, generated.AgentToolCatalogParams{FilterVersion: kn(filter.VersionID), FilterTool: filter.Name})
	if err != nil {
		return nil, err
	}
	out := make([]agenttool.Record, 0, len(rows))
	for _, row := range rows {
		var meta registry.PublishedMetadata
		if err := json.Unmarshal(row.PublishedMetadata, &meta); err != nil {
			return nil, err
		}
		if !registry.CanViewPublished(who, row.OwnerOpenID, true, meta) {
			if filter.VersionID != "" && row.Enabled && meta.Visibility == "department" && meta.DepartmentID != "" && len(who.DepartmentIDs) == 0 {
				return nil, &missingAgentMembership{owner: user}
			}
			continue
		}
		var tool registry.Tool
		if err := json.Unmarshal(row.Definition, &tool); err != nil {
			return nil, err
		}
		record := agenttool.Record{
			Tool: agenttool.Tool{
				Ref:  agenttool.Ref{VersionID: row.VersionID.String(), Name: tool.Name},
				Slug: row.Slug, ServiceName: meta.Name, Version: row.Version, Description: tool.Description,
				AuthScheme: textValue(row.McpAuthScheme), Enabled: row.Enabled, Revision: row.Revision,
			},
			Endpoint: textValue(row.McpEndpoint), InputSchema: tool.InputSchema,
		}
		if row.HostedID.Valid {
			record.Hosted = true
			record.Instance = mcpnode.Spec{ID: ks(row.HostedID), SHA256: textValue(row.BundleSha256), Runtime: textValue(row.Runtime), Entrypoint: textValue(row.Entrypoint), Transport: textValue(row.McpTransport), Revision: row.HostRevision}
		}
		out = append(out, record)
	}
	return out, nil
}

func (r *AgentTools) Catalog(ctx context.Context, user string) ([]agenttool.Record, bool, error) {
	if r.membership != nil {
		// Unrelated tools remain visible if a directory refresh fails.
		_ = r.membership.EnsureMembership(ctx, user)
	}
	q := generated.New(r.pool)
	who, err := identity(ctx, q, user)
	if err != nil {
		return nil, false, err
	}
	rows, err := visibleTools(ctx, q, user, who, agenttool.Ref{})
	return rows, who.IsAdmin, err
}

func toolError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, registry.ErrIdentity) {
		return agenttool.ErrUnavailable
	}
	return err
}

func lookupTool(ctx context.Context, q *generated.Queries, user string, who registry.Identity, ref agenttool.Ref) (agenttool.Record, error) {
	if !ref.Valid() {
		return agenttool.Record{}, agenttool.ErrInvalid
	}
	rows, err := visibleTools(ctx, q, user, who, ref)
	if err != nil {
		return agenttool.Record{}, err
	}
	if len(rows) != 1 || rows[0].Ref != ref {
		return agenttool.Record{}, agenttool.ErrUnavailable
	}
	return rows[0], nil
}

func (r *AgentTools) Save(ctx context.Context, user string, ref agenttool.Ref, enabled bool, revision int64, key func(agenttool.Record) ([]byte, error)) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	q := generated.New(tx)
	if err := lockGovernanceRole(ctx, q, user); err != nil {
		return err
	}
	who, err := identity(ctx, q, user)
	if err != nil {
		return err
	}
	if !who.IsAdmin || registry.CredentialID(ctx) != "" {
		return agenttool.ErrForbidden
	}
	params := generated.SetAgentToolGrantParams{
		VersionID: ku(ref.VersionID), ToolName: ref.Name, ExpectedRevision: revision, Enabled: enabled,
	}
	if enabled {
		if _, err = q.LockAgentToolPublication(ctx, params.VersionID); err != nil {
			return toolError(err)
		}
		entry, err := lookupTool(ctx, q, user, who, ref)
		if err != nil {
			return err
		}
		if entry.Revision != revision {
			return agenttool.ErrConflict
		}
		params.Ciphertext, err = key(entry)
		if err != nil {
			return err
		}
	}
	newRevision, err := q.SetAgentToolGrant(ctx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return agenttool.ErrConflict
	}
	if err != nil {
		return err
	}
	err = writeAudit(ctx, q, who.OpenID, "agent.tool.grant", "mcp_version", ref.VersionID, map[string]any{
		"tool": ref.Name, "revision": newRevision, "enabled": enabled,
		"read_only_confirmed": enabled, "bearer_set": params.Ciphertext != nil,
	})
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// checkAgentTools is called inside the Agent publication transaction. A
// concurrent MCP publication or grant withdrawal cannot slip past this check.
func checkAgentTools(ctx context.Context, q *generated.Queries, owner string, refs []agenttool.Ref) error {
	if len(refs) == 0 {
		return nil
	}
	if err := lockGovernanceRole(ctx, q, owner); err != nil {
		return err
	}
	for _, ref := range refs {
		if !ref.Valid() {
			return agenttool.ErrInvalid
		}
		if _, err := q.LockAgentToolPublication(ctx, ku(ref.VersionID)); err != nil {
			return toolError(err)
		}
		if _, err := q.LockAgentToolGrant(ctx, generated.LockAgentToolGrantParams{
			VersionID: ku(ref.VersionID), ToolName: ref.Name,
		}); err != nil {
			return toolError(err)
		}
	}
	_, err := ownerTools(ctx, q, owner, refs)
	return err
}

func ownerTools(ctx context.Context, q *generated.Queries, owner string, refs []agenttool.Ref) ([]agenttool.Record, error) {
	who, err := identity(ctx, q, owner)
	if err != nil {
		return nil, toolError(err)
	}
	out := make([]agenttool.Record, 0, len(refs))
	for _, ref := range refs {
		entry, err := lookupTool(ctx, q, owner, who, ref)
		if err != nil {
			return nil, err
		}
		if !entry.Enabled {
			return nil, agenttool.ErrUnavailable
		}
		out = append(out, entry)
	}
	return out, nil
}

func (r *AgentTools) Resolve(ctx context.Context, agentID string, refs []agenttool.Ref) ([]agenttool.Record, error) {
	q := generated.New(r.pool)
	var rows []agenttool.Record
	err := retryAgentMembership(ctx, r.membership, func() error {
		owner, err := q.AgentToolOwner(ctx, ku(agentID))
		if err != nil {
			return toolError(err)
		}
		rows, err = ownerTools(ctx, q, owner.String(), refs)
		return err
	})
	return rows, err
}

func (r *AgentTools) Key(ctx context.Context, ref agenttool.Ref, revision int64) ([]byte, error) {
	ciphertext, err := generated.New(r.pool).ReadAgentToolKey(ctx, generated.ReadAgentToolKeyParams{
		VersionID: ku(ref.VersionID), ToolName: ref.Name, Revision: revision,
	})
	return ciphertext, toolError(err)
}
