package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

// The host adapter exposes no TCP listener and never returns credentials.
var recoveryHTTP = &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
	DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", "/run/customer-recovery/bridge.sock")
	},
}}

func (h *AccountHandler) CustomerRecoveryStatus(c *gin.Context) {
	h.customerRecovery(c, "/status", false)
}
func (h *AccountHandler) CustomerRecoveryStart(c *gin.Context) { h.customerRecovery(c, "/start", true) }
func (h *AccountHandler) CustomerRecoveryApply(c *gin.Context) { h.customerRecovery(c, "/apply", true) }
func (h *AccountHandler) customerRecovery(c *gin.Context, path string, mutate bool) {
	if _, ok := intelligentAdminActor(c); !ok {
		return
	}
	var body []byte
	method := http.MethodGet
	if mutate {
		method = http.MethodPost
		var v struct {
			AccountID int64  `json:"account_id"`
			Action    string `json:"action,omitempty"`
			RequestID string `json:"request_id,omitempty"`
			JobID     string `json:"job_id,omitempty"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2048)
		if err := c.ShouldBindJSON(&v); err != nil || v.AccountID <= 0 {
			response.BadRequest(c, "invalid_request")
			return
		}
		body, _ = json.Marshal(v)
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), method, "http://recovery"+path, bytes.NewReader(body))
	if err != nil {
		response.BadRequest(c, "invalid_request")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := recoveryHTTP.Do(req)
	if err != nil {
		response.Error(c, http.StatusServiceUnavailable, "复活服务暂不可用，请稍后刷新")
		return
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 262145))
	if err != nil || len(raw) > 262144 || !json.Valid(raw) {
		response.Error(c, http.StatusBadGateway, "复活服务返回异常")
		return
	}
	c.Header("Cache-Control", "no-store")
	if res.StatusCode != 200 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		response.Error(c, res.StatusCode, e.Error)
		return
	}
	response.Success(c, json.RawMessage(raw))
}
