package http

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

const publicErrorSecret = "token=secret-token provider_body=private-content"

type secretPublicError struct{}

func (secretPublicError) Error() string { return publicErrorSecret }

func TestWriteErrorRedactsUnmappedErrorsAndLogsSafeContext(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	recorder := httptest.NewRecorder()
	handler := testHandler(RequestID, func(c *gin.Context) {
		WriteError(c.Writer, c.Request, secretPublicError{})
	})
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/failure", nil))

	body := recorder.Body.String()
	if recorder.Code != http.StatusInternalServerError || !strings.Contains(body, `"code":"internal_error"`) || !strings.Contains(body, `"message":"internal server error"`) {
		t.Fatalf("status=%d body=%s", recorder.Code, body)
	}
	requestID := recorder.Header().Get("X-Request-Id")
	if requestID == "" || !strings.Contains(logs.String(), "request_id="+requestID) || !strings.Contains(logs.String(), "error_type=http.secretPublicError") {
		t.Fatalf("request_id=%q logs=%q", requestID, logs.String())
	}
	if strings.Contains(body, publicErrorSecret) || strings.Contains(logs.String(), publicErrorSecret) {
		t.Fatalf("secret leaked: body=%q logs=%q", body, logs.String())
	}
}

func TestRecoveryKeepsSecretsOutOfLogsAndResponse(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	handler := testHandler(RequestID, SanitizedAccessLogger, recoverRequest, func(*gin.Context) {
		panic(publicErrorSecret)
	})
	req := httptest.NewRequest("GET", "/failure?sig=private-signature", nil)
	req.Header.Set("X-Request-Id", "panic-check")
	req.Header.Set("Authorization", "Bearer private-header")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "panic-check") || !strings.Contains(logs.String(), "status=500") {
		t.Fatalf("unexpected recovery: %d %s %s", rec.Code, rec.Body, logs.String())
	}
	for _, secret := range []string{publicErrorSecret, "private-signature", "private-header"} {
		if strings.Contains(logs.String(), secret) || strings.Contains(rec.Body.String(), secret) {
			t.Fatal("sensitive information in logs or response")
		}
	}
}
