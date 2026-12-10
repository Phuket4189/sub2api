package admin

import (
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Platform credential and API key endpoints for the Account Desk.
//
// Every handler reuses deskActor so the same interactive-administrator gate
// applies: a JWT session, an admin/super_admin role, no scoped admin key and no
// observer. Mutating routes additionally receive the shared step-up middleware
// at registration time.
//
// No handler in this file ever echoes an admin key or a stored project key.
// The single exception is CreateProjectKey, whose response contains the
// one-time plaintext of a key the caller just created.

func (h *AccountDeskHandler) PlatformCredentials(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	if h.svc == nil {
		response.Error(c, 503, "Account desk unavailable")
		return
	}
	creds, err := h.svc.ListPlatformCredentials(c.Request.Context(), owner)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	keys, err := h.svc.ListProjectKeys(c.Request.Context(), owner)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"credentials": creds, "keys": keys})
}

func (h *AccountDeskHandler) SavePlatformCredential(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	var req struct {
		Label    string `json:"label"`
		AdminKey string `json:"admin_key"`
	}
	if !deskBody(c, &req) {
		return
	}
	cred, err := h.svc.SavePlatformCredential(c.Request.Context(), owner, req.Label, req.AdminKey)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"credential": cred})
}

func (h *AccountDeskHandler) DeletePlatformCredential(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid credential id")
		return
	}
	if err := h.svc.DeletePlatformCredential(c.Request.Context(), owner, id); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

func (h *AccountDeskHandler) SyncPlatformProjects(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid credential id")
		return
	}
	cred, err := h.svc.SyncPlatformProjects(c.Request.Context(), owner, id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"credential": cred})
}

func (h *AccountDeskHandler) CreateProjectKey(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	var req struct {
		CredentialID int64  `json:"credential_id"`
		ProjectID    string `json:"project_id"`
		Name         string `json:"name"`
		Confirm      bool   `json:"confirm"`
	}
	if !deskBody(c, &req) {
		return
	}
	if !req.Confirm {
		response.BadRequest(c, "Sending confirm=true is required to create a provider key")
		return
	}
	created, err := h.svc.CreateProjectKey(c.Request.Context(), owner, req.CredentialID, req.ProjectID, req.Name)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	// plaintext_once is shown once and never persisted in this response shape
	// after the request completes.
	response.Success(c, gin.H{
		"key":            created.Key,
		"plaintext_once": created.PlaintextOnce,
	})
}

// DeskQuota reports subscription usage for one staged desk entry. It is a
// read-only provider call; it never mutates desk or account state.
func (h *AccountDeskHandler) DeskQuota(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid desk id")
		return
	}
	usage, err := h.svc.QueryDeskQuota(c.Request.Context(), owner, id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, usage)
}

// ClaimDeskQuota consumes exactly one provider reset credit. confirm=true is
// mandatory so a stray click cannot spend a one-shot entitlement.
func (h *AccountDeskHandler) ClaimDeskQuota(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid desk id")
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if !deskBody(c, &req) {
		return
	}
	usage, err := h.svc.ClaimDeskQuota(c.Request.Context(), owner, id, req.Confirm)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, usage)
}

// UpdateIntakeLedger edits operator-owned columns on one imported record.
func (h *AccountDeskHandler) UpdateIntakeLedger(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	var req service.DeskIntakeEdit
	if !deskBody(c, &req) {
		return
	}
	row, err := h.svc.UpdateIntakeLedger(c.Request.Context(), owner, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"record": row})
}

// RefreshIntakeQuota pulls provider usage for one record's linked authorization.
func (h *AccountDeskHandler) RefreshIntakeQuota(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid intake id")
		return
	}
	row, err := h.svc.RefreshIntakeQuota(c.Request.Context(), owner, id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"record": row})
}
