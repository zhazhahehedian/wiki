package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	authstore "github.com/zenith-wang/it-wiki/backend/internal/auth"
	"github.com/zenith-wang/it-wiki/backend/internal/config"
	"github.com/zenith-wang/it-wiki/backend/internal/domain"
	httpx "github.com/zenith-wang/it-wiki/backend/internal/http"
	"github.com/zenith-wang/it-wiki/backend/internal/repo"
	"github.com/zenith-wang/it-wiki/backend/internal/service"
)

type noopAuthDB struct{}

type successfulRedirectFlow struct{}

func (successfulRedirectFlow) BeginOAuth(context.Context) (string, error) { return "test-state", nil }
func (successfulRedirectFlow) CompleteOAuth(context.Context, string, string) (service.AuthResult, error) {
	return service.AuthResult{
		Session:      domain.Session{ExpiresAt: time.Now().Add(time.Hour)},
		SessionToken: "test-session", CSRFToken: "test-csrf",
	}, nil
}

func TestProductionOAuthSuccessRedirectsDirectlyToWorkspace(t *testing.T) {
	cfg := &config.Config{FrontendOrigin: "https://app.example.test", SessionCookieSecure: true, SessionTTL: time.Hour}
	h, err := httpx.NewAuthHandler(platformAuthHandlerConfig(cfg), successfulRedirectFlow{}, authstore.NewMemorySessionStore(nil), repo.NewAuthRepository(noopAuthDB{}))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/feishu/callback?state=test-state&code=test-code&redirect=https://evil.test", nil)
	req.AddCookie(&http.Cookie{Name: httpx.OAuthStateCookieName, Value: "test-state"})
	rec := httptest.NewRecorder()
	httpx.NewPlatformRouter(h).ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://app.example.test/hub" {
		t.Fatalf("callback status/location = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	var session *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == httpx.SessionCookieName {
			session = cookie
		}
	}
	if session == nil || session.Value == "" || !session.Secure || !session.HttpOnly {
		t.Fatal("callback did not establish a secure session before redirecting")
	}
}

func (noopAuthDB) Exec(context.Context, string, ...interface{}) (pgconn.CommandTag, error) {
	panic("unexpected database call during composition")
}
func (noopAuthDB) Query(context.Context, string, ...interface{}) (pgx.Rows, error) {
	panic("unexpected database call during composition")
}
func (noopAuthDB) QueryRow(context.Context, string, ...interface{}) pgx.Row {
	panic("unexpected database call during composition")
}

func TestBuildAuthHandlerConstructsProductionRouter(t *testing.T) {
	cfg := &config.Config{
		FeishuEnabled: true, FeishuAppID: "app-id", FeishuAppSecret: "app-secret",
		FeishuRedirectURL: "https://api.example.test/api/v1/auth/feishu/callback",
		FeishuTenantKey:   "tenant", OAuthEncryptionKey: "0123456789abcdef0123456789abcdef",
		SessionCookieSecure: true, SessionTTL: time.Hour, FrontendOrigin: "https://app.example.test",
	}
	authHandler, err := buildAuthHandler(cfg, noopAuthDB{})
	if err != nil {
		t.Fatalf("buildAuthHandler() error = %v", err)
	}
	router := httpx.NewPlatformRouter(authHandler)

	start := httptest.NewRecorder()
	router.ServeHTTP(start, httptest.NewRequest(http.MethodGet, "/api/v1/auth/feishu/start", nil))
	if start.Code != http.StatusFound {
		t.Fatalf("OAuth start status = %d, want 302", start.Code)
	}
	location, err := url.Parse(start.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse OAuth start location: %v", err)
	}
	query := location.Query()
	if query.Get("client_id") != "app-id" || query.Get("response_type") != "code" {
		t.Fatalf("OAuth start query = %v", query)
	}
	if got, want := query.Get("scope"), strings.Join(platformAuthHandlerConfig(cfg).Scopes, " "); got != want {
		t.Fatalf("OAuth start scope = %q, want %q", got, want)
	}
}

func TestBuildAuthHandlerFailsClosedWhenFeishuDisabled(t *testing.T) {
	authHandler, err := buildAuthHandler(&config.Config{}, noopAuthDB{})
	if err != nil {
		t.Fatalf("buildAuthHandler() error = %v", err)
	}
	router := httpx.NewPlatformRouter(authHandler)

	health := httptest.NewRecorder()
	router.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if health.Code != http.StatusOK {
		t.Fatalf("health status = %d", health.Code)
	}
	business := httptest.NewRecorder()
	router.ServeHTTP(business, httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil))
	if business.Code != http.StatusUnauthorized {
		t.Fatalf("business status = %d, want 401", business.Code)
	}
}

type authRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f authRoundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRequiredFeishuScopesOnlyRequireIdentity(t *testing.T) {
	want := []string{
		"offline_access",
		"contact:user.base:readonly",
		"contact:user.email:readonly",
	}
	if !slices.Equal(requiredFeishuScopes(), want) {
		t.Fatalf("requiredFeishuScopes() = %#v, want %#v", requiredFeishuScopes(), want)
	}
}

func TestProductionAuthRejectsMissingRequiredScopeBeforeSession(t *testing.T) {
	cfg := &config.Config{
		FeishuEnabled: true, FeishuAppID: "app-id", FeishuAppSecret: "app-secret",
		FeishuRedirectURL: "https://api.example.test/api/v1/auth/feishu/callback",
		FeishuTenantKey:   "tenant", OAuthEncryptionKey: "0123456789abcdef0123456789abcdef",
		SessionCookieSecure: true, SessionTTL: time.Hour, FrontendOrigin: "https://app.example.test",
	}
	granted := requiredFeishuScopes()
	granted = granted[:len(granted)-1]
	client := &http.Client{Transport: authRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		body := "{\"code\":0,\"access_token\":\"access\",\"refresh_token\":\"refresh\",\"expires_in\":3600,\"scope\":\"" + strings.Join(granted, " ") + "\"}"
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	})}
	authHandler, err := buildAuthHandlerWithClient(cfg, noopAuthDB{}, client)
	if err != nil {
		t.Fatalf("buildAuthHandlerWithClient() error = %v", err)
	}

	start := httptest.NewRecorder()
	router := httpx.NewPlatformRouter(authHandler)
	router.ServeHTTP(start, httptest.NewRequest(http.MethodGet, "/api/v1/auth/feishu/start", nil))
	location, err := url.Parse(start.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse OAuth location: %v", err)
	}
	state := location.Query().Get("state")
	var stateCookie *http.Cookie
	for _, cookie := range start.Result().Cookies() {
		if cookie.Name == httpx.OAuthStateCookieName {
			stateCookie = cookie
		}
	}
	if state == "" || stateCookie == nil {
		t.Fatalf("state/cookie = %q %#v", state, stateCookie)
	}

	callback := httptest.NewRequest(http.MethodGet, "/api/v1/auth/feishu/callback?state="+url.QueryEscape(state)+"&code=code", nil)
	callback.AddCookie(stateCookie)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, callback)

	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://app.example.test/login?error=feishu_reauth_required" {
		t.Fatalf("callback status/location = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == httpx.SessionCookieName && cookie.Value != "" {
			t.Fatalf("callback issued session cookie after scope failure: %#v", cookie)
		}
	}
}
