package http

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/zenith-wang/it-wiki/backend/internal/agentaccess"
	"github.com/zenith-wang/it-wiki/backend/internal/knowledge"
	"github.com/zenith-wang/it-wiki/backend/internal/publishing"
	"github.com/zenith-wang/it-wiki/backend/internal/registry"
)

func agentAccess(h Handlers) gin.HandlerFunc {
	var k *knowledge.Service
	if h.Knowledge != nil {
		k = h.Knowledge.service
	}
	handler := agentaccess.NewHandler(agentaccess.Tools(k, h.Registry.service), h.AgentAudit)
	return func(c *gin.Context) {
		w, r := c.Writer, c.Request
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		// Context cancellation alone does not unblock a slow request body.
		control := http.NewResponseController(w)
		deadline, _ := ctx.Deadline()
		if control.SetReadDeadline(deadline) == nil {
			defer control.SetReadDeadline(time.Time{})
		}
		p, err := agentCaller(ctx, r, h.Publishing.service, k)
		if err != nil {
			c.Abort()
			switch {
			case errors.Is(err, publishing.ErrUnauthenticated), errors.Is(err, knowledge.ErrUnauthenticated):
				w.Header().Set("WWW-Authenticate", "Bearer")
				WriteError(w, r, NewAPIError(http.StatusUnauthorized, "invalid_credential", "凭证无效、已过期或已撤销。"))
			case errors.Is(err, knowledge.ErrForbidden):
				publishingHTTPError(w, r, publishing.ErrForbidden)
			default:
				WriteError(w, r, err)
			}
			return
		}
		if p.Kind == "user" {
			ctx = registry.WithCredentialID(ctx, p.CredentialID)
			if h.Directory != nil {
				// As in DirectoryHandler.Membership, expired memberships
				// cannot grant access when the directory refresh fails.
				_ = h.Directory.service.EnsureMembership(ctx, p.UserID)
			}
		}
		handler.ServeHTTP(w, r.WithContext(agentaccess.WithPrincipal(ctx, p)))
	}
}

func agentCaller(ctx context.Context, r *http.Request, pub *publishing.Service, k *knowledge.Service) (agentaccess.AgentPrincipal, error) {
	auth := strings.Fields(r.Header.Get("Authorization"))
	if len(r.Header.Values("Authorization")) != 1 || len(auth) != 2 || !strings.EqualFold(auth[0], "Bearer") {
		return agentaccess.AgentPrincipal{}, publishing.ErrUnauthenticated
	}
	if strings.HasPrefix(auth[1], "chp_") {
		p, err := pub.AuthenticateCredential(ctx, auth[1])
		return agentaccess.AgentPrincipal{Kind: "user", UserID: p.UserID, CredentialID: p.CredentialID, Scopes: p.Scopes}, err
	}
	if k == nil {
		return agentaccess.AgentPrincipal{}, knowledge.ErrUnauthenticated
	}
	p, err := k.Authenticate(ctx, auth[1])
	return agentaccess.AgentPrincipal{
		Kind: "app", ApplicationID: p.ApplicationID, CredentialID: p.CredentialID, Scopes: []string{"knowledge:search"},
	}, err
}
