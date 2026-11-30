package middleware

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// OperatingNewOrderGuard only protects creating a new payment order. Existing
// orders, provider callbacks and refund requests retain their ordinary routes.
func OperatingNewOrderGuard(settings *service.SettingService) gin.HandlerFunc {
	return func(c *gin.Context) {
		policy, err := settings.GetOperatingPolicy(c.Request.Context())
		if err != nil {
			response.ErrorWithDetails(c, http.StatusServiceUnavailable, "运营状态暂不可用，请稍后再创建订单", "OPERATING_POLICY_UNAVAILABLE", nil)
			c.Abort()
			return
		}
		if policy.Mode == "closed" {
			response.ErrorWithDetails(c, http.StatusServiceUnavailable, "平台已停止对外运营，暂不接受新的充值或订阅订单；历史订单与退款申请仍可查询", "OPERATING_CLOSED", nil)
			c.Abort()
			return
		}
		c.Next()
	}
}
