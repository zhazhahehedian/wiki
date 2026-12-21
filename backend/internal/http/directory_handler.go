package http

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/zenith-wang/it-wiki/backend/internal/directory"
)

type DirectoryHandler struct{ service *directory.Service }

func NewDirectoryHandler(s *directory.Service) *DirectoryHandler { return &DirectoryHandler{s} }
func directoryHTTPError(w http.ResponseWriter, r *http.Request, e error) bool {
	switch {
	case errors.Is(e, directory.ErrAuthorization):
		WriteError(w, r, NewAPIError(403, "directory_authorization_required", "请联系管理员开通飞书通讯录用户权限，并重新授权登录；当前目录或部门不可访问。"))
	case errors.Is(e, directory.ErrInvalid):
		WriteError(w, r, NewAPIError(400, "invalid_directory_selection", "请选择当前账号可见的飞书部门和用户。"))
	case errors.Is(e, directory.ErrUnavailable):
		WriteError(w, r, NewAPIError(502, "directory_unavailable", "飞书通讯录暂时不可用，请稍后重试。"))
	default:
		return false
	}
	return true
}
func (h *DirectoryHandler) Departments(c *gin.Context) {
	w, r := c.Writer, c.Request
	user, ok := registryUser(w, r)
	if !ok {
		return
	}
	parent := r.URL.Query().Get("parent_id")
	if parent == "" {
		parent = "0"
	}
	page, e := h.service.Departments(r.Context(), user, parent, r.URL.Query().Get("page_token"))
	if e != nil {
		if !directoryHTTPError(w, r, e) {
			WriteError(w, r, e)
		}
		return
	}
	WriteJSON(w, 200, page)
}
func (h *DirectoryHandler) Users(c *gin.Context) {
	w, r := c.Writer, c.Request
	user, ok := registryUser(w, r)
	if !ok {
		return
	}
	department := r.URL.Query().Get("department_id")
	if department == "" {
		department = "0"
	}
	page, e := h.service.Users(r.Context(), user, department, r.URL.Query().Get("page_token"))
	if e != nil {
		if !directoryHTTPError(w, r, e) {
			WriteError(w, r, e)
		}
		return
	}
	WriteJSON(w, 200, page)
}
func (h *DirectoryHandler) Membership(c *gin.Context) {
	// The repository rejects expired membership if refreshing fails.
	ctx := c.Request.Context()
	_ = h.service.EnsureMembership(ctx, UserIDFromContext(ctx))
	c.Next()
}
