package http

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/zenith-wang/it-wiki/backend/internal/logx"
)

func SanitizedAccessLogger(c *gin.Context) {
	r := c.Request
	startedAt := time.Now()
	defer func() {
		slog.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", c.Writer.Status(),
			"bytes", max(0, c.Writer.Size()),
			"duration", time.Since(startedAt).String(),
			"request_id", logx.RequestID(r.Context()),
		)
	}()
	c.Next()
}

// Never dump the request, query string or panic value, which may contain credentials.
func recoverRequest(c *gin.Context) {
	defer func() {
		if v := recover(); v != nil {
			c.Abort()
			if v == http.ErrAbortHandler {
				panic(v)
			}
			if c.Writer.Written() {
				// A partial stream or download must not look like a completed response.
				slog.Error("panic after response started", "request_id", logx.RequestID(c.Request.Context()))
				panic(http.ErrAbortHandler)
			}
			WriteError(c.Writer, c.Request, internalServerAPIError())
		}
	}()
	c.Next()
}
