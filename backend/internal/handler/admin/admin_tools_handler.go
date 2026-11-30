package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type AdminToolsHandler struct {
	grants *service.AdminBalanceGrantService
}

func NewAdminToolsHandler(grants *service.AdminBalanceGrantService) *AdminToolsHandler {
	return &AdminToolsHandler{grants: grants}
}
func (h *AdminToolsHandler) Preview(c *gin.Context) {
	actor, ok := userCleanupActorID(c)
	if !ok {
		return
	}
	var req service.BalanceGrantRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "请检查金额和筛选条件格式")
		return
	}
	out, err := h.grants.Preview(c.Request.Context(), actor, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, out)
}
func (h *AdminToolsHandler) Execute(c *gin.Context) {
	actor, ok := userCleanupActorID(c)
	if !ok {
		return
	}
	var req struct {
		PreviewID     string `json:"preview_id" binding:"required,uuid"`
		Confirm       bool   `json:"confirm"`
		ExpectedCount int    `json:"expected_count" binding:"required,min=1,max=10000"`
		ExpectedTotal string `json:"expected_total" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "请核对发放确认信息")
		return
	}
	out, err := h.grants.Execute(c.Request.Context(), actor, req.PreviewID, req.Confirm, req.ExpectedCount, req.ExpectedTotal, userCleanupAudit(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if out.Replayed {
		c.Header("X-Idempotency-Replayed", "true")
	}
	middleware.SetAuditAction(c, "admin.tools.balance_grant.request")
	middleware.SetAuditExtra(c, map[string]any{"grant_id": out.PreviewID, "count": out.Count, "total": out.Total, "replayed": out.Replayed})
	response.Success(c, out)
}
func (h *AdminToolsHandler) History(c *gin.Context) {
	actor, ok := userCleanupActorID(c)
	if !ok {
		return
	}
	out, err := h.grants.History(c.Request.Context(), actor)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, out)
}
