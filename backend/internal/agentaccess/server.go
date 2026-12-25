// Package agentaccess exposes the platform's read-only tools over MCP.
package agentaccess

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zenith-wang/it-wiki/backend/internal/logx"
)

type AgentPrincipal struct {
	Kind, UserID, ApplicationID, CredentialID string
	Scopes                                    []string
}

type principalKey struct{}

func WithPrincipal(ctx context.Context, p AgentPrincipal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

type Tool struct {
	Name, Description, Scope string
	Schema                   map[string]any
	Call                     func(context.Context, AgentPrincipal, json.RawMessage) Result
}

type Result struct {
	Text          string
	Data          any
	Count, Status int
}

type Audit struct {
	Principal       AgentPrincipal
	Tool, RequestID string
	Status, Count   int
	Duration        time.Duration
}

type Auditor interface {
	AuditAgentAccess(context.Context, Audit) error
}

// Sharing the transport is safe. Tool registration and the caller's identity
// belong to one POST, never to a client-controlled MCP session ID.
func NewHandler(tools []Tool, auditor Auditor) http.Handler {
	names := make(map[string]bool, len(tools))
	for _, t := range tools {
		names[t.Name] = true
	}
	return mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		ctx := r.Context()
		p, ok := ctx.Value(principalKey{}).(AgentPrincipal)
		if !ok || (p.Kind != "user" && p.Kind != "app") {
			return nil
		}
		s := mcp.NewServer(&mcp.Implementation{Name: "capability-hub", Version: "1.0.0"}, &mcp.ServerOptions{
			Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
		})
		visible := make(map[string]bool)
		for _, t := range tools {
			if !slices.Contains(p.Scopes, t.Scope) || (p.Kind == "app" && t.Scope != knowledgeScope) {
				continue
			}
			visible[t.Name] = true
			s.AddTool(&mcp.Tool{Name: t.Name, Description: t.Description, InputSchema: t.Schema},
				func(callCtx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					// Earlier MCP versions may detach handlers from the HTTP
					// request. Keep both cancellation signals and our deadline.
					run, cancel := context.WithCancel(ctx)
					defer cancel()
					stop := context.AfterFunc(callCtx, cancel)
					defer stop()
					return invoke(run, p, t, req.Params.Arguments, auditor), nil
				})
		}
		s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(callCtx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				switch method {
				case "tools/call":
					call := req.(*mcp.CallToolRequest)
					if call.Params == nil || !visible[call.Params.Name] {
						// Never store caller-controlled tool names or reveal
						// whether a tool exists for another scope.
						name := "unknown"
						if call.Params != nil && names[call.Params.Name] {
							name = call.Params.Name
						}
						record(ctx, auditor, p, name, time.Now(), Result{Status: 403})
						return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "工具不可用。request_id=" + logx.RequestID(ctx)}
					}
				case "initialize", "notifications/initialized", "notifications/cancelled", "ping", "tools/list", "server/discover":
				default:
					return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "不支持此方法"}
				}
				return next(callCtx, method, req)
			}
		})
		return s
	}, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true,
		MaxRequestBodyBytes: 64 << 10, PropagateRequestCancellation: true,
	})
}

func invoke(ctx context.Context, p AgentPrincipal, tool Tool, args json.RawMessage, auditor Auditor) *mcp.CallToolResult {
	started := time.Now()
	result := callSafely(ctx, p, tool, args)
	if !record(ctx, auditor, p, tool.Name, started, result) {
		result = Result{Status: 503, Text: "审计服务暂不可用，请稍后重试。"}
	}
	failed := result.Status >= 400
	if failed {
		result.Text += " request_id=" + logx.RequestID(ctx)
		result.Data = nil
	}
	return &mcp.CallToolResult{IsError: failed, StructuredContent: result.Data, Content: []mcp.Content{&mcp.TextContent{Text: result.Text}}}
}

// SDK tool handlers run outside Gin's recovery middleware.
func callSafely(ctx context.Context, p AgentPrincipal, tool Tool, args json.RawMessage) (result Result) {
	defer func() {
		if recover() != nil {
			result = Result{Status: 500, Text: "工具执行失败。"}
		}
	}()
	return tool.Call(ctx, p, args)
}

func record(ctx context.Context, auditor Auditor, p AgentPrincipal, name string, start time.Time, result Result) bool {
	a := Audit{Principal: p, Tool: name, RequestID: logx.RequestID(ctx), Status: result.Status, Count: result.Count, Duration: time.Since(start)}
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := auditor.AuditAgentAccess(logCtx, a); err != nil {
		slog.Error("MCP audit failed", "request_id", a.RequestID)
		return false
	}
	return true
}
