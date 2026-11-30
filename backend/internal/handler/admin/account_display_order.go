package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

func (h *AccountHandler) GetDisplayOrder(c *gin.Context) {
	result, err := h.displayOrder.Get(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}
func (h *AccountHandler) SaveDisplayOrder(c *gin.Context) {
	var req struct {
		IDs      []int64 `json:"ids"`
		Revision string  `json:"revision" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid account order")
		return
	}
	if err := h.displayOrder.Save(c.Request.Context(), req.IDs, req.Revision); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"saved": true})
}
