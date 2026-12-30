package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/zenith-wang/it-wiki/backend/internal/agent"
	"github.com/zenith-wang/it-wiki/backend/internal/agentbot"
	"github.com/zenith-wang/it-wiki/backend/internal/agentmodel"
	"github.com/zenith-wang/it-wiki/backend/internal/agenttool"
	"github.com/zenith-wang/it-wiki/backend/internal/feishubot"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
)

type ManagedAgentHandler struct {
	store    agent.Store
	runtime  agent.Runtime
	registry *registry.Service
	feishu   *feishubot.Service
}

func (h *ManagedAgentHandler) WithFeishu(s *feishubot.Service) *ManagedAgentHandler {
	h.feishu = s
	s.Invoke = h.receive
	return h
}

func NewManagedAgentHandler(store agent.Store, rt agent.Runtime, reg *registry.Service, k *KnowledgeHandler) *ManagedAgentHandler {
	if k != nil {
		rt.Knowledge = k.service
	}
	if rt.Limiter == nil {
		rt.Limiter = knowledge.NewLocalLimiter()
	}
	return &ManagedAgentHandler{store: store, runtime: rt, registry: reg}
}

func registerManagedAgents(api, session *gin.RouterGroup, h *ManagedAgentHandler) {
	// The machine route accepts only a bot credential, never a session or A1 key.
	api.POST("/agents/:slug/invoke", h.invoke)
	g := session.Group("", func(c *gin.Context) {
		if _, ok := registryUser(c.Writer, c.Request); !ok {
			c.Abort()
			return
		}
		c.Next()
	})
	g.GET("/agents", h.workspace)
	g.POST("/agents", h.change("create"))
	g.PUT("/agents/:slug", h.change("save"))
	for _, action := range []string{"submit", "withdraw", "approve", "reject", "online", "offline", "start", "stop"} {
		g.POST("/agents/:slug/"+action, h.change(action))
	}
	g.POST("/agents/:slug/test", h.test)
	g.GET("/agents/:slug/bots", h.bots)
	g.POST("/agents/:slug/bots", h.bots)
	g.POST("/agents/:slug/bots/:id/rotate", h.bots)
	g.DELETE("/agents/:slug/bots/:id", h.bots)
	g.POST("/agent-models", h.models)
	g.PUT("/agent-models/:id", h.models)
	if h.runtime.Tools != nil {
		g.PUT("/agent-tools", h.toolGrant)
	}
	if h.feishu != nil {
		g.GET("/agents/:slug/feishu", h.channel)
		g.POST("/agents/:slug/feishu", h.channel)
		g.PUT("/agents/:slug/feishu/:id", h.channel)
		g.DELETE("/agents/:slug/feishu/:id", h.channel)
	}
}

func managedError(err error) *APIError {
	switch {
	case errors.Is(err, feishubot.ErrInvalid):
		return NewAPIError(400, "invalid_feishu_bot", "请检查飞书应用 ID、密钥和机器人设置")
	case errors.Is(err, feishubot.ErrVerify):
		return NewAPIError(400, "feishu_verify_failed", "飞书应用验证失败，请检查 App ID、App Secret、机器人能力和平台网络")
	case errors.Is(err, feishubot.ErrConflict), errors.Is(err, feishubot.ErrStale):
		return NewAPIError(409, "feishu_binding_conflict", "飞书应用已绑定或设置发生变化，请刷新后检查")
	case errors.Is(err, agent.ErrConversationBusy):
		return NewAPIError(409, "conversation_busy", "同一会话正在处理上一条消息，请稍后再试")
	case errors.Is(err, agenttool.ErrInvalid):
		return NewAPIError(400, "invalid_agent_tool", "请检查工具授权、只读确认、凭证或调用参数")
	case errors.Is(err, agenttool.ErrForbidden):
		return NewAPIError(403, "agent_tool_forbidden", "无权管理工具授权")
	case errors.Is(err, agenttool.ErrUnavailable), errors.Is(err, agenttool.ErrConflict):
		return NewAPIError(409, "agent_tool_unavailable", "MCP 版本、可见性或授权已变化，请检查工具配置和可信来源")
	case errors.Is(err, agenttool.ErrUpstream):
		return NewAPIError(502, "agent_tool_failed", "MCP 服务未能完成工具调用")
	case errors.Is(err, agentmodel.ErrToolLimit):
		return NewAPIError(409, "agent_tool_limit", "已达到单次问题的工具调用上限，请缩小查询范围")
	case errors.Is(err, agent.ErrInvalid), errors.Is(err, agentbot.ErrInvalid), errors.Is(err, agentmodel.ErrInvalid), errors.Is(err, knowledge.ErrInvalid):
		return NewAPIError(400, "invalid_agent_request", "请检查 Agent 配置、模型参数、机器人标识或输入内容")
	case errors.Is(err, agentbot.ErrUnauthenticated):
		return NewAPIError(401, "invalid_bot_credential", "机器人凭证无效、已过期或已吊销")
	case errors.Is(err, agent.ErrForbidden), errors.Is(err, agentbot.ErrForbidden), errors.Is(err, agentmodel.ErrForbidden), errors.Is(err, registry.ErrIdentity), errors.Is(err, registry.ErrForbidden):
		return NewAPIError(403, "agent_forbidden", "当前账号无权执行此操作")
	case errors.Is(err, agent.ErrNotFound), errors.Is(err, agentbot.ErrNotFound), errors.Is(err, agentmodel.ErrNotFound):
		return NewAPIError(404, "agent_not_found", "Agent、模型或机器人绑定不存在")
	case errors.Is(err, agent.ErrConflict):
		return NewAPIError(409, "agent_conflict", "标识已存在或状态已变化，请刷新后重试")
	case errors.Is(err, agentbot.ErrConflict):
		return NewAPIError(409, "agent_bot_conflict", "该机器人已有有效凭证或发布版本已变化，请刷新后确认")
	case errors.Is(err, agentmodel.ErrConflict):
		return NewAPIError(409, "agent_model_conflict", "模型档案重名或已更新，请刷新后重试")
	case errors.Is(err, agentbot.ErrOffline):
		return NewAPIError(409, "agent_offline", "Agent 未上线或已停止")
	case errors.Is(err, agentmodel.ErrDisabled):
		return NewAPIError(409, "agent_model_disabled", "模型档案已停用")
	case errors.Is(err, agent.ErrKnowledge), errors.Is(err, knowledge.ErrForbidden), errors.Is(err, knowledge.ErrNotReady), errors.Is(err, knowledge.ErrNotFound):
		return NewAPIError(409, "agent_knowledge_unavailable", "请检查知识服务和索引。所选库须由 Agent 所有者管理，且仅含本地上传文档")
	case errors.Is(err, knowledge.ErrLimited), errors.Is(err, agentmodel.ErrBusy):
		return NewAPIError(429, "agent_busy", "调用过于频繁或模型并发已满，请稍后再试")
	case errors.Is(err, agentmodel.ErrUpstream):
		return NewAPIError(502, "agent_model_failed", "模型未能完成回答，请检查模型连接和输出上限")
	case errors.Is(err, knowledge.ErrUnavailable):
		return NewAPIError(503, "agent_unavailable", "知识服务暂不可用")
	case errors.Is(err, agentmodel.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return NewAPIError(504, "agent_timeout", "Agent 调用超时")
	case errors.Is(err, context.Canceled):
		return NewAPIError(499, "agent_canceled", "请求已取消")
	default:
		return internalServerAPIError()
	}
}

func agentResult(c *gin.Context, value any, err error) {
	if err != nil {
		e := managedError(err)
		if e.HTTPStatus == 401 {
			c.Header("WWW-Authenticate", "Bearer")
		}
		WriteError(c.Writer, c.Request, e)
		return
	}
	if value == nil {
		c.Status(204)
		return
	}
	WriteJSON(c.Writer, 200, value)
}

func agentBody(c *gin.Context, out any) bool {
	// Propagating cancellation alone cannot interrupt a slow request body.
	if deadline, ok := c.Request.Context().Deadline(); ok {
		control := http.NewResponseController(c.Writer)
		if control.SetReadDeadline(deadline) == nil {
			defer control.SetReadDeadline(time.Time{})
		}
	}
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil || d.Decode(&struct{}{}) != io.EOF {
		agentResult(c, nil, agent.ErrInvalid)
		return false
	}
	return true
}

func (h *ManagedAgentHandler) workspace(c *gin.Context) {
	ctx := c.Request.Context()
	data, err := h.store.List(ctx, UserIDFromContext(ctx))
	if err == nil {
		data.Models, err = h.runtime.Models.List(ctx)
		if !data.IsAdmin {
			for i := range data.Models {
				data.Models[i].BaseURL = ""
			}
		}
	}
	data.Tools = []agenttool.Tool{}
	if err == nil && h.runtime.Tools != nil {
		data.Tools, err = h.runtime.Tools.List(ctx, UserIDFromContext(ctx))
	}
	agentResult(c, data, err)
}

func (h *ManagedAgentHandler) toolGrant(c *gin.Context) {
	var in agenttool.SetRequest
	if !agentBody(c, &in) {
		return
	}
	ctx := c.Request.Context()
	agentResult(c, nil, h.runtime.Tools.Set(ctx, UserIDFromContext(ctx), in))
}

func (h *ManagedAgentHandler) channel(c *gin.Context) {
	ctx := c.Request.Context()
	user, slug, id := UserIDFromContext(ctx), c.Param("slug"), c.Param("id")
	if c.Request.Method == http.MethodGet {
		items, err := h.feishu.Store.List(ctx, user, slug)
		agentResult(c, gin.H{"items": items}, err)
		return
	}
	var in feishubot.Input
	remove := c.Request.Method == http.MethodDelete
	if remove {
		n, err := strconv.ParseInt(c.Query("revision"), 10, 64)
		if err != nil || n <= 0 {
			agentResult(c, nil, feishubot.ErrInvalid)
			return
		}
		in.Revision = n
	} else if !agentBody(c, &in) {
		return
	}
	agentResult(c, nil, h.feishu.Save(ctx, user, slug, id, in, remove))
}

func (h *ManagedAgentHandler) change(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		in := agent.Change{Action: action, Slug: c.Param("slug")}
		switch action {
		case "create":
			var body struct {
				Slug string `json:"slug"`
				agent.Config
			}
			if !agentBody(c, &body) {
				return
			}
			in.Slug, in.Draft = body.Slug, body.Config
		case "save":
			var body struct {
				Revision int64 `json:"revision"`
				agent.Config
			}
			if !agentBody(c, &body) {
				return
			}
			in.Revision, in.Draft = body.Revision, body.Config
		default:
			var body struct {
				Revision int64  `json:"revision"`
				Reason   string `json:"reason"`
			}
			if !agentBody(c, &body) {
				return
			}
			in.Revision, in.Reason = body.Revision, body.Reason
		}
		err := h.store.Change(ctx, UserIDFromContext(ctx), in)
		agentResult(c, gin.H{"slug": in.Slug}, err)
	}
}

func (h *ManagedAgentHandler) models(c *gin.Context) {
	ctx := c.Request.Context()
	user := UserIDFromContext(ctx)
	who, err := h.registry.Identity(ctx, user)
	if err != nil {
		agentResult(c, nil, err)
		return
	}
	if !who.IsAdmin {
		agentResult(c, nil, agent.ErrForbidden)
		return
	}
	var profile agentmodel.Profile
	if c.Request.Method == http.MethodPost {
		var in agentmodel.CreateRequest
		if !agentBody(c, &in) {
			return
		}
		profile, err = h.runtime.Models.Create(ctx, user, in)
	} else {
		var in agentmodel.UpdateRequest
		if !agentBody(c, &in) {
			return
		}
		profile, err = h.runtime.Models.Update(ctx, user, c.Param("id"), in)
	}
	agentResult(c, profile, err)
}

func (h *ManagedAgentHandler) bots(c *gin.Context) {
	ctx := c.Request.Context()
	user, slug, id := UserIDFromContext(ctx), c.Param("slug"), c.Param("id")
	bots := h.runtime.Bots
	switch {
	case c.Request.Method == http.MethodGet:
		items, err := bots.List(ctx, user, slug)
		agentResult(c, gin.H{"items": items}, err)
	case c.Request.Method == http.MethodDelete:
		agentResult(c, nil, bots.Revoke(ctx, user, slug, id))
	case id != "":
		out, err := bots.Rotate(ctx, user, slug, id)
		agentResult(c, out, err)
	default:
		var in agentbot.IssueRequest
		if !agentBody(c, &in) {
			return
		}
		out, err := bots.Issue(ctx, user, slug, in)
		agentResult(c, out, err)
	}
}

func (h *ManagedAgentHandler) test(c *gin.Context) {
	ctx := c.Request.Context()
	var body struct {
		Revision int64 `json:"revision"`
		agent.Request
	}
	if !agentBody(c, &body) {
		return
	}
	in := agent.Invocation{UserID: UserIDFromContext(ctx), Revision: body.Revision}
	id, cfg, err := h.store.Draft(ctx, in.UserID, c.Param("slug"), in.Revision)
	if err != nil {
		agentResult(c, nil, err)
		return
	}
	in.AgentID = id
	h.run(c, in, cfg, body.Request)
}

func (h *ManagedAgentHandler) invoke(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	ctx := c.Request.Context()
	headers := c.Request.Header.Values("Authorization")
	if len(headers) != 1 {
		agentResult(c, nil, agentbot.ErrUnauthenticated)
		return
	}
	auth := strings.Fields(headers[0])
	if len(auth) != 2 || !strings.EqualFold(auth[0], "Bearer") {
		agentResult(c, nil, agentbot.ErrUnauthenticated)
		return
	}
	var body agent.Request
	if !agentBody(c, &body) {
		return
	}
	p, err := h.runtime.Bots.Authenticate(ctx, c.Param("slug"), auth[1])
	if err != nil {
		agentResult(c, nil, err)
		return
	}
	cfg, err := h.store.Version(ctx, p.AgentID, p.Version)
	if err != nil {
		agentResult(c, nil, err)
		return
	}
	h.run(c, agent.Invocation{Principal: p}, cfg, body)
}

func (h *ManagedAgentHandler) receive(ctx context.Context, d feishubot.Delivery, guard func(context.Context) error) (string, error) {
	cfg, err := h.store.Version(ctx, d.AgentID, d.Version)
	if err != nil {
		return "", err
	}
	in := agent.Invocation{Principal: agentbot.Principal{AgentID: d.AgentID, CredentialID: d.ID, Channel: "feishu_managed", BotID: d.AppID, Version: d.Version}, Revision: d.Revision, Guard: guard}
	req := agent.Request{Input: d.Message.Text, ConversationID: d.Scope}
	if strings.TrimSpace(req.Input) == "/reset" {
		req.Reset, req.Input = true, ""
	}
	return h.answer(ctx, &in, cfg, req)
}

func (h *ManagedAgentHandler) run(c *gin.Context, in agent.Invocation, cfg agent.Config, req agent.Request) {
	output, err := h.answer(c.Request.Context(), &in, cfg, req)
	agentResult(c, gin.H{"output": output, "version": in.Version, "tools": append([]string{}, in.Tools...)}, err)
}

func (h *ManagedAgentHandler) answer(ctx context.Context, in *agent.Invocation, cfg agent.Config, req agent.Request) (string, error) {
	start := time.Now()
	output, err := h.runtime.Converse(ctx, in, cfg, req)
	status := 200
	if err != nil {
		status = managedError(err).HTTPStatus
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if auditErr := h.store.Audit(auditCtx, *in, status, time.Since(start)); auditErr != nil && err == nil {
		return "", auditErr
	}
	return output, err
}
