package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *IntelligentTestHandler) QualityGuard(c *gin.Context) {
	actor, ok := intelligentAdminActor(c)
	if !ok {
		return
	}
	out, err := h.svc.QualityGuard(c.Request.Context(), actor)
	if !response.ErrorFrom(c, err) {
		response.Success(c, out)
	}
}
func (h *IntelligentTestHandler) SaveQualityGuard(c *gin.Context) {
	actor, ok := intelligentAdminActor(c)
	if !ok {
		return
	}
	var config service.QualityGuardConfig
	if err := c.ShouldBindJSON(&config); err != nil {
		response.BadRequest(c, "无效的自动检测设置")
		return
	}
	if err := h.svc.SaveQualityGuard(c.Request.Context(), actor, config); !response.ErrorFrom(c, err) {
		response.Success(c, config)
	}
}
func (h *IntelligentTestHandler) ReleaseQualityGuard(c *gin.Context) {
	actor, ok := intelligentAdminActor(c)
	if !ok {
		return
	}
	id, ok := IntelligentTestParamID(c, "id")
	if !ok {
		return
	}
	if err := h.svc.ReleaseQualityGuard(c.Request.Context(), actor, id); !response.ErrorFrom(c, err) {
		response.Success(c, gin.H{"released": true})
	}
}

func (h *IntelligentTestHandler) RejoinQualityGuard(c *gin.Context) {
	actor, ok := intelligentAdminActor(c)
	if !ok {
		return
	}
	id, ok := IntelligentTestParamID(c, "id")
	if !ok {
		return
	}
	if err := h.svc.RejoinQualityGuard(c.Request.Context(), actor, id); !response.ErrorFrom(c, err) {
		response.Success(c, gin.H{"rejoined": true})
	}
}
