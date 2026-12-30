package http

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/zenith-wang/it-wiki/backend/internal/mcphost"
)

func registerRuntime(session *gin.RouterGroup, s *mcphost.Service) {
	g := session.Group("/registry/:slug/runtime")
	g.GET("", func(c *gin.Context) {
		user, ok := registryUser(c.Writer, c.Request)
		if !ok {
			return
		}
		view, err := s.View(c.Request.Context(), user, c.Param("slug"))
		if err != nil {
			registryHTTPError(c.Writer, c.Request, err)
			return
		}
		WriteJSON(c.Writer, http.StatusOK, view)
	})
	g.POST("/:action", func(c *gin.Context) {
		user, ok := registryUser(c.Writer, c.Request)
		if !ok {
			return
		}
		var in mcphost.Change
		if !agentBody(c, &in) {
			return
		}
		err := s.Change(c.Request.Context(), user, c.Param("slug"), c.Param("action"), in)
		if errors.Is(err, mcphost.ErrDisabled) {
			WriteError(c.Writer, c.Request, NewAPIError(503, "mcp_runtime_disabled", "请先配置 MCP 运行节点"))
			return
		}
		if err != nil {
			registryHTTPError(c.Writer, c.Request, err)
			return
		}
		WriteJSON(c.Writer, http.StatusAccepted, gin.H{"accepted": true})
	})
}
