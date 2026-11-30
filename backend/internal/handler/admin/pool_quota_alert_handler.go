package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type PoolQuotaAlertHandler struct {
	service *service.PoolQuotaAlertService
}

func NewPoolQuotaAlertHandler(s *service.PoolQuotaAlertService) *PoolQuotaAlertHandler {
	return &PoolQuotaAlertHandler{service: s}
}
func (h *PoolQuotaAlertHandler) Snapshot(c *gin.Context) {
	st, err := h.service.Snapshot(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, st)
}
func (h *PoolQuotaAlertHandler) Update(c *gin.Context) {
	var cfg service.PoolQuotaConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		response.BadRequest(c, "Invalid configuration")
		return
	}
	if err := h.service.Update(c.Request.Context(), cfg); err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	h.Snapshot(c)
}
