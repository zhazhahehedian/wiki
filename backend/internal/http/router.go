package http

import (
	"encoding/json"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

type Handlers struct {
	Knowledge    *KnowledgeHandler
	Auth         *AuthHandler
	Playground   *PlaygroundHandler
	Registry     *RegistryHandler
	SkillBuilder *SkillBuilderHandler
	Directory    *DirectoryHandler
	Publishing   *PublishingHandler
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

	r := chi.NewRouter()
	r.Use(RequestID)
	r.Use(middleware.RealIP)
	r.Use(SanitizedAccessLogger)
	r.Use(middleware.Recoverer)
	r.Use(func(next http.Handler) http.Handler {
		return CORS(next, h.Auth.FrontendOrigin())
	})

	r.Get("/healthz", healthz)
	r.Get("/api/healthz", healthz)

	r.Route("/api/v1", func(r chi.Router) {
		// Model streams are bounded by playground.StreamTimeout inside the
		// service; every other API route keeps the default request timeout.
		r.Group(func(r chi.Router) {
			r.Use(h.Auth.Middleware)
			if h.Playground != nil {
				r.Post("/playground/chat/stream", h.Playground.Stream)
			}
			if h.SkillBuilder != nil {
				r.Post("/skill-builder/turn", h.SkillBuilder.Turn)
			}
		})
		r = r.With(requestTimeout)

		if h.Publishing != nil && h.Registry != nil {
			r.Route("/open/capabilities", func(r chi.Router) {
				read := r.With(h.Publishing.Require("capabilities:read"))
				write := r.With(h.Publishing.Require("capabilities:write"))
				submit := r.With(h.Publishing.Require("capabilities:submit"))
				if h.Directory != nil {
					read = read.With(h.Directory.Membership)
					write = write.With(h.Directory.Membership)
					submit = submit.With(h.Directory.Membership)
				}
				read.Get("/", h.Registry.List)
				read.Get("/{slug}", h.Registry.Get)
				read.Get("/{slug}/versions/{versionID}/bundle", h.Registry.Download)
				write.Post("/", h.Registry.Save)
				write.Put("/{slug}", h.Registry.Save)
				write.Post("/{slug}/new-draft", h.Registry.Action("new-draft"))
				submit.Post("/{slug}/submit", h.Registry.Action("submit"))
			})
		}

		if h.Knowledge != nil {
			r.Post("/knowledge/search", h.Knowledge.MachineSearch)
			r.Get("/knowledge/images/{id}", h.Knowledge.MachineImage)
		}
		r.Route("/auth/feishu", func(r chi.Router) {
			r.Get("/start", h.Auth.Start)
			r.Get("/callback", h.Auth.Callback)
		})

		r.Group(func(r chi.Router) {
			r.Use(h.Auth.Middleware)
			r.Get("/auth/me", h.Auth.Me)
			if h.Directory != nil {
				r.Get("/directory/departments", h.Directory.Departments)
				r.Get("/directory/users", h.Directory.Users)
			}
			if h.Publishing != nil {
				r.Get("/publishing/credentials", h.Publishing.Credentials)
				r.Post("/publishing/credentials", h.Publishing.Credentials)
				r.Delete("/publishing/credentials/{id}", h.Publishing.Credentials)
			}
			r.Post("/auth/logout", h.Auth.Logout)
			if h.Knowledge != nil {
				r := r
				if h.Directory != nil {
					r = r.With(h.Directory.Membership)
				}
				r.Get("/knowledge/bases", h.Knowledge.Bases)
				r.Post("/knowledge/bases", h.Knowledge.Bases)
				r.Put("/knowledge/bases/{id}", h.Knowledge.Bases)
				r.Delete("/knowledge/bases/{id}", h.Knowledge.DeleteBase)
				r.Get("/knowledge/bases/{id}/documents", h.Knowledge.Documents)
				r.Post("/knowledge/bases/{id}/documents", h.Knowledge.Upload)
				r.Post("/knowledge/bases/{id}/documents/{documentID}/versions", h.Knowledge.Upload)
				r.Delete("/knowledge/documents/{id}", h.Knowledge.DeleteDocument)
				r.Post("/knowledge/documents/{id}/retry", h.Knowledge.Retry)
				r.Get("/knowledge/versions/{id}", h.Knowledge.Preview)
				r.Get("/knowledge/versions/{versionID}/images/{id}", h.Knowledge.VersionImage)
				r.Get("/knowledge/bases/{id}/eval-suites", h.Knowledge.EvalSuites)
				r.Post("/knowledge/bases/{id}/eval-suites", h.Knowledge.EvalSuites)
				r.Get("/knowledge/eval-suites/{suiteID}", h.Knowledge.EvalSuite)
				r.Put("/knowledge/eval-suites/{suiteID}", h.Knowledge.EvalSuite)
				r.Delete("/knowledge/eval-suites/{suiteID}", h.Knowledge.EvalSuite)
				r.Get("/knowledge/eval-suites/{suiteID}/runs", h.Knowledge.EvalRuns)
				r.Post("/knowledge/eval-suites/{suiteID}/runs", h.Knowledge.EvalRuns)
				r.Get("/knowledge/eval-runs/{runID}", h.Knowledge.EvalRun)
				r.Post("/knowledge/bases/{id}/eval-trace", h.Knowledge.EvalTrace)
				r.Post("/knowledge/test-search", h.Knowledge.Search)
				r.Get("/knowledge/applications", h.Knowledge.Applications)
				r.Get("/knowledge/audit", h.Knowledge.Audit)
				r.Post("/knowledge/applications", h.Knowledge.Applications)
				r.Put("/knowledge/applications/{id}", h.Knowledge.Applications)
				r.Post("/knowledge/applications/{id}/credentials", h.Knowledge.Rotate)
				r.Delete("/knowledge/applications/{id}/credentials", h.Knowledge.Revoke)
			}
			if h.Playground != nil {
				r.Get("/playground/connection", h.Playground.Get)
				r.Put("/playground/connection", h.Playground.Save)
				r.Delete("/playground/connection", h.Playground.Delete)
				r.Post("/playground/models", h.Playground.Models)
			}

			if h.Registry != nil {
				r := r
				if h.Directory != nil {
					r = r.With(h.Directory.Membership)
				}
				r.Get("/catalog", h.Registry.Catalog)
				r.Get("/catalog/{slug}", h.Registry.Published)
				r.Get("/catalog/{slug}/template", h.Registry.SkillTemplate)
				r.Get("/governance/me", h.Registry.Identity)
				r.Get("/governance/reviews", h.Registry.Reviews)
				r.Get("/governance/reviewers", h.Registry.Reviewers)
				r.Get("/governance/audit", h.Registry.Audit)
				r.Get("/governance/profiles", h.Registry.Profiles)
				r.Put("/governance/profiles/{openID}/department", h.Registry.SetDepartment)
				r.Put("/governance/profiles/{openID}/reviewer", h.Registry.SetReviewer)
				for _, action := range []string{"submit", "approve", "reject", "offline", "new-draft", "force-publish", "visibility"} {
					r.Post("/capabilities/{slug}/"+action, h.Registry.Action(action))
				}
				r.Get("/capabilities/{slug}/versions/{versionID}/files", h.Registry.Files)
				r.Get("/capabilities/{slug}/downloads", h.Registry.Downloaders)
				r.Get("/capabilities", h.Registry.List)
				r.Post("/capabilities", h.Registry.Save)
				r.Get("/capabilities/{slug}", h.Registry.Get)
				r.Put("/capabilities/{slug}", h.Registry.Save)
				r.Get("/capabilities/{slug}/versions/{versionID}/bundle", h.Registry.Download)
				r.Post("/bundle-uploads", h.Registry.CreateUpload)
				r.Get("/bundle-uploads/{uploadID}", h.Registry.Upload)
				r.Put("/bundle-uploads/{uploadID}/parts/{part}", h.Registry.UploadPart)
				r.Post("/bundle-uploads/{uploadID}/complete", h.Registry.CompleteUpload)
				r.Delete("/bundle-uploads/{uploadID}", h.Registry.CancelUpload)
			}

			if h.SkillBuilder != nil {
				r.Post("/skill-builder/drafts", h.SkillBuilder.Save)
			}
		})
	})

	return r
}

// TransferTimeout covers single-request uploads (at most 100 MiB) and the
// inspection of an assembled part upload. Browsers send large packages in
// 8 MiB parts, each within the default timeout.
const TransferTimeout = 3 * time.Minute

// DownloadTimeout lets a 500 MiB package download finish on a slow office link.
const DownloadTimeout = 15 * time.Minute

func requestTimeout(next http.Handler) http.Handler {
	normal := middleware.Timeout(time.Minute)(next)
	transfer := middleware.Timeout(TransferTimeout)(next)
	download := middleware.Timeout(DownloadTimeout)(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/bundle"):
			download.ServeHTTP(w, r)
		case isTransfer(r):
			transfer.ServeHTTP(w, r)
		default:
			normal.ServeHTTP(w, r)
		}
	})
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

func healthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok",
		"time":   time.Now().UTC().Format(time.RFC3339),
	})
}
