package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/proxykernel"
	"github.com/gin-gonic/gin"
)

// Close stops the managed child process after HTTP shutdown has drained requests.
func (h *SystemHandler) Close() error {
	if h.kernel == nil {
		return nil
	}
	return h.kernel.Close()
}

func (h *SystemHandler) GetProxyKernel(c *gin.Context) {
	response.Success(c, h.kernel.Status())
}
func (h *SystemHandler) UpdateProxyKernel(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
	var change proxykernel.Change
	if err := c.ShouldBindJSON(&change); err != nil {
		response.BadRequest(c, "invalid proxy management request")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	status, err := h.kernel.Change(ctx, change)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	response.Success(c, status)
}
func (h *SystemHandler) TestProxyKernelNode(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	delay, err := h.kernel.Delay(ctx, c.Param("name"))
	if err != nil {
		response.Success(c, gin.H{"success": false, "message": err.Error()})
		return
	}
	response.Success(c, gin.H{"success": true, "latency_ms": delay})
}
