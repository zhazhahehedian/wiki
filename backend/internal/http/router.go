package http

import (
	"context"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/zenith-wang/it-wiki/backend/internal/agentaccess"
	"github.com/zenith-wang/it-wiki/backend/internal/mcphost"
)

type Handlers struct {
	Knowledge    *KnowledgeHandler
	Auth         *AuthHandler
	Playground   *PlaygroundHandler
	Registry     *RegistryHandler
	SkillBuilder *SkillBuilderHandler
	Directory    *DirectoryHandler
	Publishing   *PublishingHandler
	AgentAudit   agentaccess.Auditor
	Agents       *ManagedAgentHandler
	MCPHost      *mcphost.Service
}

// NewPlatformRouter exposes only the active Capability Hub surface.
func NewPlatformRouter(auth *AuthHandler, playground ...*PlaygroundHandler) http.Handler {
	h := Handlers{Auth: auth}
	if len(playground) > 0 {
		h.Playground = playground[0]
	}
	return newRouter(h)
}

// NewCapabilityHubRouter composes active modules without exposing legacy routes.
func NewCapabilityHubRouter(h Handlers) http.Handler { return newRouter(h) }

func newRouter(h Handlers) http.Handler {
	if h.Auth == nil {
		panic("http router requires an auth handler")
	}

	r := gin.New()
	r.RedirectTrailingSlash = false
	r.HandleMethodNotAllowed = true
	// Keep encoded separators within a single parameter, as in the original API.
	r.UseRawPath = true
	r.UnescapePathValues = false
	if err := r.SetTrustedProxies(nil); err != nil {
		panic(err)
	}
	r.Use(RequestID, SanitizedAccessLogger, recoverRequest, CORS(h.Auth.FrontendOrigin()))
	r.NoRoute(func(c *gin.Context) { http.NotFound(c.Writer, c.Request) })
	r.NoMethod(func(c *gin.Context) {
		// Preserve one Allow header per method and an empty 405 body.
		header := c.Writer.Header()
		header["Allow"] = strings.Split(header.Get("Allow"), ", ")
		c.Writer.WriteHeaderNow()
	})

	r.GET("/healthz", healthz)
	r.GET("/api/healthz", healthz)
	if h.AgentAudit != nil && h.Publishing != nil && h.Registry != nil {
		r.POST("/mcp", agentAccess(h))
	}

	// Model streams are bounded by playground.StreamTimeout in the service.
	streams := r.Group("/api/v1", h.Auth.Middleware)
	if h.Playground != nil {
		streams.POST("/playground/chat/stream", h.Playground.Stream)
	}
	if h.SkillBuilder != nil {
		streams.POST("/skill-builder/turn", h.SkillBuilder.Turn)
	}

	api := r.Group("/api/v1", requestTimeout)
	api.GET("/auth/feishu/start", h.Auth.Start)
	api.GET("/auth/feishu/callback", h.Auth.Callback)
	if h.Knowledge != nil {
		api.POST("/knowledge/search", h.Knowledge.MachineSearch)
		api.GET("/knowledge/images/:id", h.Knowledge.MachineImage)
	}
	if h.Publishing != nil && h.Registry != nil {
		registerOpenRoutes(api, h)
	}

	session := api.Group("", h.Auth.Middleware)
	if h.MCPHost != nil {
		registerRuntime(session, h.MCPHost)
	}
	if h.Agents != nil {
		registerManagedAgents(api, session, h.Agents)
	}
	session.GET("/auth/me", h.Auth.Me)
	session.POST("/auth/logout", h.Auth.Logout)
	if h.Directory != nil {
		session.GET("/directory/departments", h.Directory.Departments)
		session.GET("/directory/users", h.Directory.Users)
	}
	if h.Publishing != nil {
		session.GET("/publishing/credentials", h.Publishing.Credentials)
		session.POST("/publishing/credentials", h.Publishing.Credentials)
		session.DELETE("/publishing/credentials/:id", h.Publishing.Credentials)
	}
	if h.Playground != nil {
		session.GET("/playground/connection", h.Playground.Get)
		session.PUT("/playground/connection", h.Playground.Save)
		session.DELETE("/playground/connection", h.Playground.Delete)
		session.POST("/playground/models", h.Playground.Models)
	}
	if h.SkillBuilder != nil {
		session.POST("/skill-builder/drafts", h.SkillBuilder.Save)
	}
	if h.Knowledge != nil {
		registerKnowledgeRoutes(withMembership(session, h.Directory).Group("/knowledge"), h.Knowledge)
	}
	if h.Registry != nil {
		registerRegistryRoutes(session, h)
	}
	return r
}

// Refresh membership only for operations that consume directory permissions.
func withMembership(group *gin.RouterGroup, directory *DirectoryHandler) *gin.RouterGroup {
	if directory == nil {
		return group
	}
	return group.Group("", directory.Membership)
}

func registerOpenRoutes(api *gin.RouterGroup, h Handlers) {
	scoped := func(scope string) *gin.RouterGroup {
		group := api.Group("/open/capabilities", h.Publishing.Require(scope))
		return withMembership(group, h.Directory)
	}
	read := scoped("capabilities:read")
	write := scoped("capabilities:write")
	submit := scoped("capabilities:submit")
	// Both forms of the collection URL are used by existing clients.
	for _, path := range []string{"", "/"} {
		read.GET(path, h.Registry.List)
		write.POST(path, h.Registry.Save)
	}
	read.GET("/:slug", h.Registry.Get)
	read.GET("/:slug/versions/:versionID/bundle", h.Registry.Download)
	write.PUT("/:slug", h.Registry.Save)
	write.POST("/:slug/new-draft", h.Registry.Action("new-draft"))
	submit.POST("/:slug/submit", h.Registry.Action("submit"))
}

func registerKnowledgeRoutes(r *gin.RouterGroup, h *KnowledgeHandler) {
	r.GET("/bases", h.Bases)
	r.POST("/bases", h.Bases)
	r.PUT("/bases/:id", h.Bases)
	r.DELETE("/bases/:id", h.DeleteBase)
	r.GET("/bases/:id/documents", h.Documents)
	r.POST("/bases/:id/documents", h.Upload)
	r.POST("/bases/:id/documents/:documentID/versions", h.Upload)
	r.DELETE("/documents/:id", h.DeleteDocument)
	r.POST("/documents/:id/retry", h.Retry)
	r.GET("/versions/:versionID", h.Preview)
	r.GET("/versions/:versionID/images/:id", h.VersionImage)
	r.GET("/eval-capabilities", h.EvalCapabilities)
	r.GET("/bases/:id/eval-suites", h.EvalSuites)
	r.POST("/bases/:id/eval-suites", h.EvalSuites)
	r.GET("/eval-suites/:suiteID", h.EvalSuite)
	r.PUT("/eval-suites/:suiteID", h.EvalSuite)
	r.DELETE("/eval-suites/:suiteID", h.EvalSuite)
	r.GET("/eval-suites/:suiteID/runs", h.EvalRuns)
	r.POST("/eval-suites/:suiteID/runs", h.EvalRuns)
	r.GET("/eval-runs/:runID", h.EvalRun)
	r.POST("/bases/:id/eval-trace", h.EvalTrace)
	r.POST("/test-search", h.Search)
	r.GET("/applications", h.Applications)
	r.GET("/audit", h.Audit)
	r.POST("/applications", h.Applications)
	r.PUT("/applications/:id", h.Applications)
	r.POST("/applications/:id/credentials", h.Rotate)
	r.DELETE("/applications/:id/credentials", h.Revoke)
}

func registerRegistryRoutes(session *gin.RouterGroup, h Handlers) {
	members := withMembership(session, h.Directory)
	members.GET("/catalog", h.Registry.Catalog)
	members.GET("/catalog/:slug", h.Registry.Published)
	members.GET("/catalog/:slug/template", h.Registry.SkillTemplate)
	members.GET("/governance/me", h.Registry.Identity)
	session.GET("/governance/reviews", h.Registry.Reviews)
	session.GET("/governance/reviewers", h.Registry.Reviewers)
	session.GET("/governance/audit", h.Registry.Audit)
	session.GET("/governance/profiles", h.Registry.Profiles)
	session.PUT("/governance/profiles/:openID/department", h.Registry.SetDepartment)
	session.PUT("/governance/profiles/:openID/reviewer", h.Registry.SetReviewer)
	for _, action := range []string{"submit", "approve", "reject", "offline", "new-draft", "force-publish", "visibility"} {
		members.POST("/capabilities/:slug/"+action, h.Registry.Action(action))
	}
	members.GET("/capabilities/:slug/versions/:versionID/files", h.Registry.Files)
	members.GET("/capabilities/:slug/downloads", h.Registry.Downloaders)
	members.GET("/capabilities", h.Registry.List)
	members.POST("/capabilities", h.Registry.Save)
	members.GET("/capabilities/:slug", h.Registry.Get)
	members.PUT("/capabilities/:slug", h.Registry.Save)
	members.GET("/capabilities/:slug/versions/:versionID/bundle", h.Registry.Download)
	session.POST("/bundle-uploads", h.Registry.CreateUpload)
	session.GET("/bundle-uploads/:uploadID", h.Registry.Upload)
	session.PUT("/bundle-uploads/:uploadID/parts/:part", h.Registry.UploadPart)
	session.POST("/bundle-uploads/:uploadID/complete", h.Registry.CompleteUpload)
	session.DELETE("/bundle-uploads/:uploadID", h.Registry.CancelUpload)
}

// TransferTimeout covers single-request uploads (at most 100 MiB) and the
// inspection of an assembled part upload. Browsers send large packages in
// 8 MiB parts, each within the default timeout.
const TransferTimeout = 3 * time.Minute

// DownloadTimeout lets a 500 MiB package download finish on a slow office link.
const DownloadTimeout = 15 * time.Minute

func requestTimeout(c *gin.Context) {
	r := c.Request
	timeout := time.Minute
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/bundle"):
		timeout = DownloadTimeout
	case isTransfer(r):
		timeout = TransferTimeout
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	c.Request = r.WithContext(ctx)
	c.Next()
	if ctx.Err() == context.DeadlineExceeded && !c.Writer.Written() {
		c.Status(http.StatusGatewayTimeout)
	}
}

func isTransfer(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return r.Method == http.MethodPut && isMultipart(r)
	}
	return isMultipart(r) || (strings.HasPrefix(r.URL.Path, "/api/v1/bundle-uploads/") && strings.HasSuffix(r.URL.Path, "/complete"))
}

func isMultipart(r *http.Request) bool {
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return media == "multipart/form-data"
}

func healthz(c *gin.Context) {
	WriteJSON(c.Writer, http.StatusOK, gin.H{
		"status": "ok",
		"time":   time.Now().UTC().Format(time.RFC3339),
	})
}
