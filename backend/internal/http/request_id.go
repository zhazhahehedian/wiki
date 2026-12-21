package http

import (
	"github.com/gin-gonic/gin"
	"github.com/zenith-wang/it-wiki/backend/internal/logx"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
)

// RequestID binds the same safe identifier to logs, jobs and governance audits.
func RequestID(c *gin.Context) {
	r := c.Request
	id, ok := logx.SanitizeRequestID(r.Header.Get("X-Request-Id"))
	if !ok {
		id = logx.NewRequestID()
	}
	ctx := logx.WithRequestID(r.Context(), id)
	c.Request = r.WithContext(registry.WithRequestID(ctx, id))
	c.Header("X-Request-Id", id)
	c.Next()
}
