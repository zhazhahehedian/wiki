package http

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/zenith-wang/it-wiki/backend/internal/domain"
)

func testHandler(handlers ...gin.HandlerFunc) http.Handler {
	r := gin.New()
	r.Any("/*path", handlers...)
	return r
}

func TestPlatformRoutesRetireKnowledgeBaseProducts(t *testing.T) {
	user := domain.User{ID: "11111111-1111-4111-8111-111111111111", DisplayName: "Ada"}
	sessions := &fakeSessionStore{session: domain.Session{UserID: user.ID}}
	auth := newTestAuthHandler(t, &fakeAuthFlow{}, sessions, fakeUserResolver{user: user})
	router := NewPlatformRouter(auth)
	for _, path := range []string{"/api/v1/kbs", "/api/v1/kbs/kb/docs", "/api/v1/kbs/kb/feishu-imports", "/api/v1/docs/doc", "/api/v1/docs/doc/sync", "/api/v1/conversations/chat/messages/stream"} {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			req := httptest.NewRequest(method, path, nil)
			req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session"})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s %s = %d, want 404", method, path, rec.Code)
			}
		}
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session"})
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated me = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPlatformLogoutPreservesCSRFAndRevocation(t *testing.T) {
	user := domain.User{ID: "11111111-1111-4111-8111-111111111111"}
	hash := sha256.Sum256([]byte("csrf"))
	sessions := &fakeSessionStore{session: domain.Session{UserID: user.ID, CSRFTokenHash: hash[:]}}
	router := NewPlatformRouter(newTestAuthHandler(t, &fakeAuthFlow{}, sessions, fakeUserResolver{user: user}))
	for _, tc := range []struct {
		origin, csrf string
		want         int
	}{
		{"", "", http.StatusForbidden},
		{"https://evil.test", "csrf", http.StatusForbidden},
		{"https://app.example.test", "bad", http.StatusForbidden},
		{"https://app.example.test", "csrf", http.StatusNoContent},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
		req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "session"})
		req.Header.Set("Origin", tc.origin)
		req.Header.Set(CSRFHeaderName, tc.csrf)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("logout = %d, want %d", rec.Code, tc.want)
		}
		if tc.want == http.StatusForbidden && sessions.revoked != "" {
			t.Fatal("invalid CSRF revoked session")
		}
	}
	if sessions.revoked != "session" {
		t.Fatal("valid logout did not revoke session")
	}
}

func TestRouterMethodAndPathContracts(t *testing.T) {
	auth := newTestAuthHandler(t, &fakeAuthFlow{}, &fakeSessionStore{}, fakeUserResolver{})
	router := NewCapabilityHubRouter(Handlers{Auth: auth, Registry: &RegistryHandler{}, Publishing: &PublishingHandler{}})
	for _, tc := range []struct {
		method, path string
		status       int
		code         string
	}{
		{"GET", "/api/v1/auth/me/", 404, ""},
		{"POST", "/api/v1/open/capabilities", 401, "invalid_api_credential"},
		{"POST", "/api/v1/open/capabilities/", 401, "invalid_api_credential"},
		{"GET", "/api/v1/open/capabilities/", 401, "invalid_api_credential"},
		{"HEAD", "/api/v1/open/capabilities", 405, ""},
		{"OPTIONS", "/api/v1/open/capabilities", 204, ""},
		{"GET", "/api/v1/catalog/part%2Fother", 401, "unauthenticated"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("X-Request-Id", "route-check")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.status || rec.Header().Get("Location") != "" || rec.Header().Get("X-Request-Id") != "route-check" {
			t.Fatalf("%s %s returned %d %v", tc.method, tc.path, rec.Code, rec.Header())
		}
		switch tc.status {
		case 404:
			if rec.Body.String() != "404 page not found\n" {
				t.Fatalf("unexpected 404: %q", rec.Body)
			}
		case 405:
			allow := rec.Header().Values("Allow")
			slices.Sort(allow)
			if !slices.Equal(allow, []string{"GET", "POST"}) || rec.Body.Len() != 0 {
				t.Fatalf("method mismatch: Allow=%q body=%q", allow, rec.Body)
			}
		case 204:
			if rec.Header().Get("Allow") != "" || rec.Body.Len() != 0 {
				t.Fatal("preflight returned method error")
			}
		case 401:
			var body errorEnvelope
			if json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Error.RequestID != "route-check" || body.Error.Code != tc.code {
				t.Fatalf("%s %s returned %q", tc.method, tc.path, rec.Body)
			}
		}
	}
}
