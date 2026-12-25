package agentaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/logx"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
)

const (
	knowledgeScope = "knowledge:search"
	catalogScope   = "capabilities:read"
	maxSearchBases = 10
)

type services struct {
	k *knowledge.Service
	r *registry.Service
}

type catalogArgs struct {
	Query      string `json:"query"`
	Type       string `json:"type"`
	Department string `json:"department"`
	Limit      int32  `json:"limit"`
}
type getArgs struct {
	Slug string `json:"slug"`
	File string `json:"file"`
}

// Tools is constructed once. Only these static definitions can be registered.
func Tools(k *knowledge.Service, r *registry.Service) []Tool {
	s := services{k, r}
	slug := map[string]any{"type": "string", "maxLength": 80, "pattern": "^[a-z0-9]+(-[a-z0-9]+)*$"}
	tools := []Tool{
		tool("knowledge_list_bases", "列出当前凭证可检索的知识库及文档数。", knowledgeScope, map[string]any{}, s.listBases),
		tool("knowledge_search", "检索知识库并返回原文、定位和版本。省略知识库 ID 时最多检索最新的 10 个授权库。", knowledgeScope, map[string]any{
			"query":              map[string]any{"type": "string", "minLength": 1, "maxLength": 4000},
			"knowledge_base_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string", "format": "uuid"}, "minItems": 1, "maxItems": maxSearchBases},
			"top_k":              map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "default": 5},
		}, s.search, "query"),
		tool("capability_search", "搜索当前用户可见的已上线 Skill 和 MCP。", catalogScope, map[string]any{
			"query":      map[string]any{"type": "string", "maxLength": 200, "description": "最多 200 个 UTF-8 字节"},
			"type":       map[string]any{"type": "string", "enum": []string{"skill", "mcp"}},
			"department": map[string]any{"type": "string", "maxLength": 120},
			"limit":      map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 24},
		}, s.catalog),
		tool("skill_get", "读取上线版本的 SKILL.md 和附件清单，或按相对路径读取不超过 256 KiB 的文本附件。", catalogScope, map[string]any{
			"slug": slug, "file": map[string]any{"type": "string", "minLength": 1, "maxLength": 240},
		}, s.skill, "slug"),
		tool("mcp_get", "查看上线 MCP 的连接信息、工具定义及是否提供程序包，不提供凭证。", catalogScope, map[string]any{
			"slug": slug,
		}, s.mcp, "slug"),
	}
	return slices.DeleteFunc(tools, func(t Tool) bool {
		return t.Scope == knowledgeScope && k == nil || t.Scope == catalogScope && r == nil
	})
}

// Resolve the same schema announced by tools/list. SDK AddTool's low-level
// callback receives raw arguments; validating them here also lets us audit
// parameter failures without echoing JSON values or schema errors.
func tool[T any](name, description, scope string, properties map[string]any, call func(context.Context, AgentPrincipal, T) Result, required ...string) Tool {
	input := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		input["required"] = required
	}
	raw, err := json.Marshal(input)
	var schema jsonschema.Schema
	if err != nil || json.Unmarshal(raw, &schema) != nil {
		panic("invalid static schema for " + name)
	}
	validator, err := schema.Resolve(nil)
	if err != nil {
		panic("invalid static schema for " + name)
	}
	return Tool{Name: name, Description: description, Scope: scope, Schema: input, Call: func(ctx context.Context, p AgentPrincipal, args json.RawMessage) Result {
		if len(args) == 0 {
			args = []byte("{}")
		}
		var value any
		var in T
		if !utf8.Valid(args) || json.Unmarshal(args, &value) != nil || validator.Validate(value) != nil || json.Unmarshal(args, &in) != nil {
			return failure(knowledge.ErrInvalid)
		}
		if err := ctx.Err(); err != nil {
			return failure(err)
		}
		return call(ctx, p, in)
	}}
}

func (p AgentPrincipal) knowledgePrincipal() knowledge.Principal {
	return knowledge.Principal{UserID: p.UserID, ApplicationID: p.ApplicationID, CredentialID: p.CredentialID}
}

func (s services) listBases(ctx context.Context, p AgentPrincipal, _ struct{}) Result {
	bases, err := s.k.SearchBases(ctx, p.knowledgePrincipal())
	if err != nil {
		return failure(err)
	}
	var text strings.Builder
	fmt.Fprintf(&text, "可检索的知识库共 %d 个。", len(bases))
	for _, b := range bases {
		fmt.Fprintf(&text, "\n- %s (%s)，%d 份文档。%s", b.Name, b.ID, b.DocumentCount, b.Description)
	}
	return Result{Status: 200, Text: text.String(), Data: map[string]any{"items": bases}, Count: len(bases)}
}

func (s services) search(ctx context.Context, p AgentPrincipal, in knowledge.SearchRequest) Result {
	who := p.knowledgePrincipal()
	truncated := false
	if in.KBIDs == nil {
		bases, err := s.k.SearchBases(ctx, who)
		if err != nil {
			return failure(err)
		}
		if len(bases) == 0 {
			return Result{Status: 403, Text: "当前凭证没有可检索的知识库。"}
		}
		truncated = len(bases) > maxSearchBases
		for _, b := range bases[:min(len(bases), maxSearchBases)] {
			in.KBIDs = append(in.KBIDs, b.ID)
		}
	}
	requestID := logx.RequestID(ctx)
	matches, info, err := s.k.SearchWithAudit(ctx, who, &in, requestID)
	if err != nil {
		return failure(err)
	}
	var text strings.Builder
	fmt.Fprintf(&text, "从 %d 个知识库检索到 %d 个片段。", len(in.KBIDs), len(matches))
	if truncated {
		text.WriteString("当前仅检索最新的 10 个授权库，可指定其他库的 ID。")
	}
	for i, m := range matches {
		locator, _ := json.Marshal(m.Locator)
		fmt.Fprintf(&text, "\n\n[%d] %s（版本 %s，片段 %s，定位 %s）\n%s", i+1, m.Title, m.VersionID, m.ChunkID, locator, m.Content)
		for _, img := range m.Images {
			fmt.Fprintf(&text, "\n图片 %d %s", img.Index, img.URL)
		}
	}
	return Result{Status: 200, Text: text.String(), Count: len(matches), Data: map[string]any{
		"matches": matches, "retrieval": info, "knowledge_base_ids": in.KBIDs, "bases_truncated": truncated, "request_id": requestID,
	}}
}

func (s services) catalog(ctx context.Context, p AgentPrincipal, in catalogArgs) Result {
	if in.Limit == 0 {
		in.Limit = 24
	}
	page, err := s.r.Catalog(ctx, p.UserID, registry.Filter{Search: in.Query, Type: in.Type, Department: in.Department, Limit: in.Limit})
	if err != nil {
		return failure(err)
	}
	items := make([]map[string]any, 0, len(page.Items))
	var text strings.Builder
	fmt.Fprintf(&text, "本次返回 %d 项上线能力。", len(page.Items))
	if page.HasMore {
		text.WriteString("还有更多结果，可缩小搜索范围。")
	}
	for _, c := range page.Items {
		items = append(items, map[string]any{
			"id": c.ID, "slug": c.Slug, "name": c.Name, "type": c.Type, "description": c.Description,
			"department": c.Department, "current_version_id": c.CurrentVersionID, "published_version": c.PublishedVersion,
		})
		fmt.Fprintf(&text, "\n- [%s] %s (%s · %s) %s\n  %s", c.Type, c.Name, c.Slug, c.PublishedVersion, c.Department, c.Description)
	}
	return Result{Status: 200, Text: text.String(), Data: map[string]any{"items": items, "has_more": page.HasMore}, Count: len(items)}
}

func (s services) skill(ctx context.Context, p AgentPrincipal, in getArgs) Result {
	file, err := s.r.ReadPublishedSkill(ctx, p.UserID, in.Slug, in.File)
	if errors.Is(err, registry.ErrInvalid) {
		return Result{Status: 400, Text: "请提供 Skill 包内有效的相对路径，仅支持读取不超过 256 KiB 的 UTF-8 文本。"}
	}
	if err != nil {
		return failure(err)
	}
	var text strings.Builder
	fmt.Fprintf(&text, "%s · %s · %s\n\n%s", file.Slug, file.Version, file.File, file.Content)
	if len(file.Attachments) > 0 {
		text.WriteString("\n\n附件清单")
		for _, f := range file.Attachments {
			fmt.Fprintf(&text, "\n- %s (%d B)", f.Name, f.Size)
			if !f.Readable {
				text.WriteString(" 仅列出")
			}
		}
	}
	return Result{Status: 200, Text: text.String(), Data: file, Count: 1}
}

func (s services) mcp(ctx context.Context, p AgentPrincipal, in getArgs) Result {
	d, err := s.r.Published(ctx, p.UserID, in.Slug)
	if err != nil {
		return failure(err)
	}
	if d.Type == "mcp" {
		for _, v := range d.Versions {
			if v.ID != d.CurrentVersionID {
				continue
			}
			// Explicit allow-list: never serialize a registry Detail/Version.
			data := map[string]any{
				"slug": d.Slug, "name": d.Name, "version_id": v.ID, "version": v.Version,
				"endpoint": v.MCPEndpoint, "transport": v.MCPTransport, "auth_scheme": v.MCPAuthScheme,
				"tools": v.Tools, "has_bundle": v.HasBundle,
			}
			text, err := json.Marshal(data)
			if err != nil {
				return failure(err)
			}
			return Result{Status: 200, Text: string(text), Data: data, Count: 1}
		}
	}
	return failure(registry.ErrNotFound)
}

func failure(err error) Result {
	switch {
	case errors.Is(err, knowledge.ErrInvalid), errors.Is(err, registry.ErrInvalid):
		return Result{Status: 400, Text: "参数无效，请检查工具的字段、类型和取值范围。"}
	case errors.Is(err, knowledge.ErrUnauthenticated):
		return Result{Status: 401, Text: "凭证已失效，请更新后重试。"}
	case errors.Is(err, knowledge.ErrForbidden), errors.Is(err, registry.ErrForbidden), errors.Is(err, registry.ErrIdentity):
		return Result{Status: 403, Text: "当前凭证无权访问所请求的资源。"}
	case errors.Is(err, knowledge.ErrNotFound), errors.Is(err, registry.ErrNotFound):
		return Result{Status: 404, Text: "资源不存在。"}
	case errors.Is(err, knowledge.ErrNotReady):
		return Result{Status: 409, Text: "知识库尚未就绪，请检查文档处理状态和索引配置。"}
	case errors.Is(err, registry.ErrConflict):
		return Result{Status: 409, Text: "上线版本已变更，请重新获取。"}
	case errors.Is(err, knowledge.ErrLimited):
		return Result{Status: 429, Text: "检索请求过于频繁，请在 60 秒后重试。"}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return Result{Status: 504, Text: "请求超时或已取消。"}
	default:
		return Result{Status: 503, Text: "服务暂不可用，请稍后重试。"}
	}
}
