package http

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func CORS(origin string) gin.HandlerFunc {
	allowedOrigin := strings.TrimRight(origin, "/")
	return func(c *gin.Context) {
		w, r := c.Writer, c.Request
		origin := r.Header.Get("Origin")
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-CSRF-Token")
		w.Header().Set("Access-Control-Expose-Headers", "X-Total-Count, X-Request-Id")
		if r.URL.Path == "/mcp" {
			w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, MCP-Protocol-Version, MCP-Method, MCP-Name, X-Request-Id")
			if origins := r.Header.Values("Origin"); len(origins) > 1 || (len(origins) == 1 && origin == "") {
				c.Abort()
				WriteError(w, r, NewAPIError(http.StatusForbidden, CodeCSRFRejected, "origin is not allowed"))
				return
			}
		}

		if origin != "" {
			if allowedOrigin == "" || origin != allowedOrigin {
				c.Abort()
				w.Header().Del("Allow")
				WriteError(w, r, NewAPIError(http.StatusForbidden, CodeCSRFRejected, "origin is not allowed"))
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", allowedOrigin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		if r.Method == http.MethodOptions {
			// Gin has already populated Allow for a method mismatch.
			w.Header().Del("Allow")
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}
