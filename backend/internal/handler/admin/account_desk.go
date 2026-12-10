package admin

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type AccountDeskHandler struct{ svc *service.AccountDeskService }

func NewAccountDeskHandler(svc *service.AccountDeskService) *AccountDeskHandler {
	return &AccountDeskHandler{svc}
}
func deskActor(c *gin.Context) (int64, string, bool) {
	c.Header("Cache-Control", "no-store")
	ctx := c.Request.Context()
	a, ok := middleware.GetAuthSubjectFromContext(c)
	_, observer := service.ObserverGroupIDs(ctx)
	sid := c.GetString(middleware.ContextKeySessionID)
	if !ok || a.UserID <= 0 || sid == "" || c.GetString("auth_method") != service.AuditAuthMethodJWT || !service.IsAdminRole(c.GetString(string(middleware.ContextKeyUserRole))) || observer || adminaccess.FromContext(ctx) != nil {
		response.Error(c, 403, "An administrator JWT session is required")
		return 0, "", false
	}
	return a.UserID, sid, true
}
func deskBody(c *gin.Context, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
	dec.DisallowUnknownFields()
	if e := dec.Decode(v); e != nil || dec.Decode(&struct{}{}) != io.EOF {
		response.BadRequest(c, "Invalid desk request")
		return false
	}
	return true
}
func deskResult(c *gin.Context, row any, e error) {
	if e != nil {
		response.ErrorFrom(c, e)
		return
	}
	response.Success(c, row)
}
func (h *AccountDeskHandler) List(c *gin.Context) {
	a, _, ok := deskActor(c)
	if !ok {
		return
	}
	r, e := h.svc.List(c.Request.Context(), a)
	deskResult(c, gin.H{"items": r}, e)
}
func (h *AccountDeskHandler) OAuthStart(c *gin.Context) {
	a, s, ok := deskActor(c)
	if !ok {
		return
	}
	var req struct {
		Name          string `json:"name"`
		ExpectedEmail string `json:"expected_email"`
		DeskID        int64  `json:"desk_id"`
	}
	if !deskBody(c, &req) {
		return
	}
	r, e := h.svc.Start(c.Request.Context(), a, s, req.Name, req.DeskID, req.ExpectedEmail)
	deskResult(c, r, e)
}
func (h *AccountDeskHandler) OAuthFinish(c *gin.Context) {
	a, s, ok := deskActor(c)
	if !ok {
		return
	}
	var req struct {
		SessionID string `json:"session_id"`
		Code      string `json:"code"`
		State     string `json:"state"`
	}
	if !deskBody(c, &req) {
		return
	}
	r, e := h.svc.Finish(c.Request.Context(), a, s, req.SessionID, req.Code, req.State)
	deskResult(c, r, e)
}
func deskIDs(c *gin.Context) (int64, int64, bool) {
	a, _, ok := deskActor(c)
	if !ok {
		return 0, 0, false
	}
	id, e := strconv.ParseInt(c.Param("id"), 10, 64)
	if e != nil || id <= 0 {
		response.BadRequest(c, "Invalid desk id")
		return 0, 0, false
	}
	return a, id, true
}
func (h *AccountDeskHandler) Check(c *gin.Context) {
	a, id, ok := deskIDs(c)
	if !ok {
		return
	}
	r, e := h.svc.Check(c.Request.Context(), a, id)
	deskResult(c, r, e)
}
func (h *AccountDeskHandler) Refresh(c *gin.Context) {
	a, id, ok := deskIDs(c)
	if !ok {
		return
	}
	r, e := h.svc.Refresh(c.Request.Context(), a, id)
	deskResult(c, r, e)
}
func (h *AccountDeskHandler) Publish(c *gin.Context) {
	a, id, ok := deskIDs(c)
	if !ok {
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if !deskBody(c, &req) {
		return
	}
	r, e := h.svc.Publish(c.Request.Context(), a, id, req.Confirm)
	deskResult(c, r, e)
}
