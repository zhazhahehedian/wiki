package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zenith-wang/it-wiki/backend/internal/mcphost"
	"github.com/zenith-wang/it-wiki/backend/internal/mcpnode"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
	"github.com/zenith-wang/it-wiki/backend/internal/repo/generated"
)

type MCPRuntimes struct{ pool *pgxpool.Pool }

func NewMCPRuntimes(p *pgxpool.Pool) *MCPRuntimes { return &MCPRuntimes{p} }

func runtimeState(v generated.CapabilityVersion, r generated.McpRuntime) (mcphost.State, error) {
	var tools []registry.Tool
	if err := json.Unmarshal(v.Tools, &tools); err != nil {
		return mcphost.State{}, err
	}
	out := mcphost.State{View: mcphost.View{VersionID: v.ID.String(), Version: v.Version, Transport: textValue(v.McpTransport), Status: "none", Tools: []string{}}, BundleKey: textValue(v.BundleKey)}
	out.Declared = tools
	for _, t := range tools {
		out.Tools = append(out.Tools, t.Name)
	}
	switch {
	case v.McpEndpoint != nil:
		out.Reason = "已有远程 Endpoint，请直接使用远程工具。托管版本请仅上传 ZIP"
	case v.BundleKey == nil || v.BundleSha256 == nil || v.BundleSize == nil:
		out.Reason = "请发布带摘要的 ZIP 程序包"
	case textValue(v.McpAuthScheme) != "none":
		out.Reason = "离线托管仅支持无外部鉴权的本地服务"
	case len(tools) == 0:
		out.Reason = "请先在发布版本中登记工具名称和参数结构"
	default:
		out.Eligible = true
	}
	if r.Revision > 0 {
		out.Revision = r.Revision
		out.Status = r.Status
		out.Action = r.Action
		out.Message = r.Message
		out.UpdatedAt = &r.UpdatedAt
		if r.Status != "none" {
			out.Runtime = r.Runtime
			out.Entrypoint = r.Entrypoint
			out.Spec = mcpnode.Spec{ID: r.InstanceID.String(), SHA256: textValue(v.BundleSha256), Transport: out.Transport, Runtime: r.Runtime, Entrypoint: r.Entrypoint, Revision: r.Revision}
		}
	}
	return out, nil
}
func runtimeForUser(ctx context.Context, q *generated.Queries, user, slug string, lock bool) (mcphost.State, string, error) {
	var st mcphost.State
	if lock {
		if err := lockGovernanceRole(ctx, q, user); err != nil {
			return st, "", err
		}
	}
	who, err := identity(ctx, q, user)
	if err != nil {
		return st, "", err
	}
	if !who.IsAdmin || registry.CredentialID(ctx) != "" {
		return st, "", registry.ErrForbidden
	}
	lookup := q.GetCapability
	if lock {
		lookup = q.LockCapability
	}
	c, err := lookup(ctx, slug)
	if err != nil {
		return st, "", registryError(err)
	}
	if c.Type != "mcp" {
		return st, "", registry.ErrNotFound
	}
	if !c.IsLive || !c.CurrentVersionID.Valid {
		st.View = mcphost.View{Status: "none", Reason: "仅可部署已审核上线的 MCP 版本", Tools: []string{}}
		return st, who.OpenID, nil
	}
	id := uuid.UUID(c.CurrentVersionID.Bytes)
	v, err := q.RuntimeVersion(ctx, id)
	if err != nil {
		return st, "", registryError(err)
	}
	row, err := q.GetMCPRuntime(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return st, "", err
	}
	st, err = runtimeState(v, row)
	return st, who.OpenID, err
}
func (r *MCPRuntimes) Get(ctx context.Context, user, slug string) (mcphost.State, error) {
	st, _, err := runtimeForUser(ctx, generated.New(r.pool), user, slug, false)
	return st, err
}
func (r *MCPRuntimes) Change(ctx context.Context, user, slug, action string, in mcphost.Change) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	q := generated.New(tx)
	st, actor, err := runtimeForUser(ctx, q, user, slug, true)
	if err != nil {
		return err
	}
	status, err := st.Transition(action, in)
	if err != nil {
		return err
	}
	p := generated.SaveMCPRuntimeParams{VersionID: ku(st.VersionID), Expected: st.Revision, Status: status, Action: action, InstanceID: ku(st.Spec.ID), Runtime: st.Runtime, Entrypoint: st.Entrypoint}
	if action == "deploy" {
		p.Runtime, p.Entrypoint = in.Runtime, in.Entrypoint
		if st.Status == "none" {
			p.InstanceID = uuid.New()
		}
	}
	row, err := q.SaveMCPRuntime(ctx, p)
	if errors.Is(err, pgx.ErrNoRows) {
		return registry.ErrConflict
	}
	if err != nil {
		return err
	}
	if action == "remove" || action == "deploy" {
		if err := revokePublishedTools(ctx, q, actor, p.VersionID, "runtime."+action); err != nil {
			return err
		}
	}
	if err = writeAudit(ctx, q, actor, "mcp.runtime."+action, "mcp_version", st.VersionID, map[string]any{"instance_id": p.InstanceID.String(), "runtime": p.Runtime, "entrypoint": p.Entrypoint, "revision": row.Revision, "slug": slug, "status": status}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func revokePublishedTools(ctx context.Context, q *generated.Queries, actor string, id uuid.UUID, reason string) error {
	revoked, err := q.RevokeAgentToolPublication(ctx, id)
	if err != nil {
		return err
	}
	for _, grant := range revoked {
		if err := writeAudit(ctx, q, actor, "agent.tool.grant", "mcp_version", id.String(), map[string]any{
			"tool": grant.ToolName, "revision": grant.Revision, "enabled": false, "revoked_by": reason,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *MCPRuntimes) Pending(ctx context.Context) ([]mcphost.Job, error) {
	rows, err := generated.New(r.pool).PendingMCPRuntimes(ctx)
	if err != nil {
		return nil, err
	}
	var jobs []mcphost.Job
	for _, row := range rows {
		jobs = append(jobs, mcphost.Job{VersionID: row.VersionID.String(), Revision: row.Revision})
	}
	return jobs, nil
}
func (r *MCPRuntimes) Load(ctx context.Context, j mcphost.Job) (mcphost.State, error) {
	row, err := generated.New(r.pool).GetRuntimeWork(ctx, generated.GetRuntimeWorkParams{VersionID: ku(j.VersionID), Revision: j.Revision})
	if err != nil {
		return mcphost.State{}, registryError(err)
	}
	a := row.McpRuntime
	if (!row.Live && a.Action != "remove") || a.Status == "none" || a.Status == "running" || a.Status == "stopped" || (a.Status == "failed" && a.Action != "remove" && a.Action != "stop") {
		return mcphost.State{}, registry.ErrNotFound
	}
	return runtimeState(row.CapabilityVersion, a)
}
func (r *MCPRuntimes) Finish(ctx context.Context, j mcphost.Job, status, message string) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	q := generated.New(tx)
	n, err := q.FinishMCPRuntime(ctx, generated.FinishMCPRuntimeParams{VersionID: ku(j.VersionID), Revision: j.Revision, Status: status, Message: message})
	if err != nil || n == 0 {
		return err
	}
	if err = writeAudit(ctx, q, "system", "mcp.runtime.result", "mcp_version", j.VersionID, map[string]any{"status": status, "revision": j.Revision + 1}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
