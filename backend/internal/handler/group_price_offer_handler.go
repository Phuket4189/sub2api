package handler

import (
	"database/sql"
	"errors"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

type GroupPriceOfferHandler struct {
	service *service.GroupPriceOfferService
}

func NewGroupPriceOfferHandler(db *sql.DB, apiKeys *service.APIKeyService) (*GroupPriceOfferHandler, error) {
	svc, err := service.NewGroupPriceOfferService(db, apiKeys)
	if err != nil {
		return nil, err
	}
	return &GroupPriceOfferHandler{service: svc}, nil
}

func (h *GroupPriceOfferHandler) RegisterAdmin(r *gin.RouterGroup) {
	offers := r.Group("/operations/group-offers")
	offers.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		// Restricted group permissions only grant model configuration, never prices.
		if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
			response.Forbidden(c, "管理密钥未获价格方案管理权限")
			c.Abort()
			return
		}
		subject, ok := middleware.GetAuthSubjectFromContext(c)
		if !ok || subject.UserID <= 0 {
			response.Unauthorized(c, "请先登录")
			c.Abort()
			return
		}
		role, _ := middleware.GetUserRoleFromContext(c)
		if role != service.RoleSuperAdmin {
			response.Forbidden(c, "只有超级管理员可以管理价格方案")
			c.Abort()
			return
		}
		c.Next()
	})
	offers.GET("", func(c *gin.Context) {
		out, err := h.service.Offers(c.Request.Context())
		groupPriceOfferRespond(c, out, err)
	})
	offers.POST("", func(c *gin.Context) {
		var offer service.GroupPriceOffer
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		if err := c.ShouldBindJSON(&offer); err != nil {
			response.BadRequest(c, "请求格式不正确或内容过大")
			return
		}
		subject, _ := middleware.GetAuthSubjectFromContext(c)
		out, err := h.service.SaveOffer(c.Request.Context(), subject.UserID, offer)
		groupPriceOfferRespond(c, out, err)
	})
}

func groupPriceOfferRespond(c *gin.Context, out any, err error) {
	if err != nil {
		var databaseError *pq.Error
		if errors.As(err, &databaseError) {
			response.InternalError(c, "业务数据暂时不可用，请稍后重试")
		} else {
			response.ErrorFrom(c, err)
		}
		return
	}
	response.Success(c, out)
}
