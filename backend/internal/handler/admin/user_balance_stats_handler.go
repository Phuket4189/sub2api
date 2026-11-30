package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// UserBalanceStatsHandler 管理员查看活跃用户余额统计。
type UserBalanceStatsHandler struct {
	service *service.UserBalanceStatsService
}

func NewUserBalanceStatsHandler(s *service.UserBalanceStatsService) *UserBalanceStatsHandler {
	return &UserBalanceStatsHandler{service: s}
}

// Get GET /api/v1/admin/dashboard/user-balance-stats?refresh=1
func (h *UserBalanceStatsHandler) Get(c *gin.Context) {
	stats, err := h.service.Stats(c.Request.Context(), c.Query("refresh") == "1")
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, stats)
}
