package routes

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func registerUserAgreementRoutes(authenticated *gin.RouterGroup, settings *service.SettingService) {
	authenticated.GET("/user/agreement", func(c *gin.Context) {
		subject, ok := middleware.GetAuthSubjectFromContext(c)
		if !ok || subject.UserID <= 0 {
			response.Unauthorized(c, "User authentication is required")
			return
		}
		c.Header("Cache-Control", "no-store")
		status, err := settings.GetUserAgreementStatus(c.Request.Context(), subject.UserID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, status)
	})
	authenticated.POST("/user/agreement/accept", func(c *gin.Context) {
		subject, ok := middleware.GetAuthSubjectFromContext(c)
		if !ok || subject.UserID <= 0 {
			response.Unauthorized(c, "User authentication is required")
			return
		}
		var request struct {
			Revision string `json:"revision"`
			Accepted bool   `json:"accepted"`
			Language string `json:"language"`
		}
		if err := c.ShouldBindJSON(&request); err != nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid agreement acceptance request", "USER_AGREEMENT_REQUEST_INVALID", nil)
			return
		}
		c.Header("Cache-Control", "no-store")
		status, err := settings.AcceptUserAgreement(c.Request.Context(), service.UserAgreementAcceptInput{
			UserID: subject.UserID, Revision: request.Revision, Accepted: request.Accepted, Language: request.Language,
		})
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, status)
	})
}
