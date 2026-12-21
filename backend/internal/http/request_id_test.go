package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/zenith-wang/it-wiki/backend/internal/logx"
)

func TestRequestIDRejectsInjectionAndKeepsSafeIDs(t *testing.T) {
	var seen string
	h := testHandler(RequestID, func(c *gin.Context) {
		seen = logx.RequestID(c.Request.Context())
		c.Status(http.StatusNoContent)
	})

	safe := httptest.NewRequest(http.MethodGet, "/", nil)
	safe.Header.Set("X-Request-Id", "client-123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, safe)
	if seen != "client-123" || rec.Header().Get("X-Request-Id") != "client-123" {
		t.Fatalf("safe id seen=%q header=%q", seen, rec.Header().Get("X-Request-Id"))
	}

	bad := httptest.NewRequest(http.MethodGet, "/", nil)
	bad.Header.Set("X-Request-Id", "ok\nlevel=error forged")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, bad)
	if seen == "" || strings.Contains(seen, "\n") || strings.Contains(seen, "forged") || rec.Header().Get("X-Request-Id") != seen {
		t.Fatalf("unsafe id kept: seen=%q header=%q", seen, rec.Header().Get("X-Request-Id"))
	}
}
