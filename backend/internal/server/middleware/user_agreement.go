package middleware

import (
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// UserAgreementGuard applies to platform mutations only. External inference,
// callbacks, records, refunds and account security remain independently usable.
func UserAgreementGuard(settings *service.SettingService) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !requiresUserAgreement(c.Request.Method, c.Request.URL.Path) {
			c.Next()
			return
		}
		subject, ok := GetAuthSubjectFromContext(c)
		if !ok || subject.UserID <= 0 {
			response.ErrorWithDetails(c, http.StatusUnauthorized, "User authentication is required", "UNAUTHORIZED", nil)
			c.Abort()
			return
		}
		status, err := settings.GetUserAgreementStatus(c.Request.Context(), subject.UserID)
		if err != nil {
			response.ErrorFrom(c, err)
			c.Abort()
			return
		}
		if status.Required {
			response.ErrorWithDetails(c, http.StatusLocked, "条款已更新，请刷新页面后阅读并确认。 Agreements updated; refresh this page to review and accept.", "USER_AGREEMENT_REQUIRED", map[string]string{"revision": status.Revision})
			c.Abort()
			return
		}
		c.Next()
	}
}

func requiresUserAgreement(method, path string) bool {
	if method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions {
		return false
	}
	path = strings.TrimSuffix(path, "/")
	if !strings.HasPrefix(path, "/api/v1/") || strings.HasPrefix(path, "/api/v1/admin/") || strings.HasPrefix(path, "/api/v1/auth/") {
		return false
	}
	if strings.HasPrefix(path, "/api/v1/payment/") {
		return method == http.MethodPost && path == "/api/v1/payment/orders"
	}
	// Confirmation itself, locale/profile and credential-security operations may
	// be needed to review agreements or recover an account. Deleting an existing
	// API key is also a security operation, while creating/rebinding one is gated.
	if path == "/api/v1/user" || path == "/api/v1/operating-policy/locale" || path == "/api/v1/user/notify-email" || strings.HasPrefix(path, "/api/v1/user/agreement") || strings.HasPrefix(path, "/api/v1/user/password") || strings.HasPrefix(path, "/api/v1/user/totp/") || strings.HasPrefix(path, "/api/v1/user/passkeys/") || strings.HasPrefix(path, "/api/v1/user/account-bindings/") || strings.HasPrefix(path, "/api/v1/user/auth-identities/") || strings.HasPrefix(path, "/api/v1/user/notify-email/") {
		return false
	}
	if method == http.MethodDelete && strings.HasPrefix(path, "/api/v1/keys/") {
		return false
	}
	// POST is also used for read aggregation and support/accounting workflows.
	if strings.HasPrefix(path, "/api/v1/usage/") || strings.HasPrefix(path, "/api/v1/tickets") || strings.HasPrefix(path, "/api/v1/billing/") || strings.HasPrefix(path, "/api/v1/announcements/") {
		return false
	}
	return true
}
