package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"
)

const nativeExcelSocket = "/run/native-excel/admin.sock"
const nativeExcelOrigin = "http://excel-sub2api:8000/v1"

type nativeExcelBridgeStatus struct {
	Healthy           bool    `json:"healthy"`
	Configured        bool    `json:"configured"`
	Expired           bool    `json:"expired"`
	ExpiresAt         float64 `json:"expires_at"`
	SourceAccountID   int64   `json:"source_account_id"`
	ActiveRequests    int     `json:"active_requests"`
	AcceptingRequests bool    `json:"accepting_requests"`
}
type nativeExcelBridgeModels struct {
	Models       []string `json:"models"`
	DefaultModel string   `json:"default_model"`
}
type nativeExcelBootstrap struct {
	APIKey  string   `json:"api_key"`
	BaseURL string   `json:"base_url"`
	Models  []string `json:"models"`
}
type nativeExcelSession struct {
	SourceAccountID int64  `json:"source_account_id"`
	AccessToken     string `json:"access_token"`
	AccountID       string `json:"account_id"`
	ExpiresAt       int64  `json:"expires_at"`
}
type nativeExcelBridge interface {
	Status(context.Context) (nativeExcelBridgeStatus, error)
	Models(context.Context) (nativeExcelBridgeModels, error)
	Bootstrap(context.Context) (nativeExcelBootstrap, error)
	Session(context.Context, nativeExcelSession) (nativeExcelBridgeStatus, error)
	Clear(context.Context) (nativeExcelBridgeStatus, error)
}
type nativeExcelUDSBridge struct{ client *http.Client }

func newNativeExcelUDSBridge() nativeExcelBridge {
	transport := &http.Transport{Proxy: nil, DisableCompression: true, MaxIdleConns: 4, MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", nativeExcelSocket)
		},
	}
	return &nativeExcelUDSBridge{&http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("Excel control redirects forbidden") }}}
}
func (b *nativeExcelUDSBridge) call(ctx context.Context, method, path string, payload any, out any) error {
	var body io.Reader
	if payload != nil {
		raw, e := json.Marshal(payload)
		if e != nil {
			return errors.New("Excel控制请求无效")
		}
		body = bytes.NewReader(raw)
	}
	req, e := http.NewRequestWithContext(ctx, method, "http://native-excel"+path, body)
	if e != nil {
		return errors.New("Excel控制请求无效")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, e := b.client.Do(req)
	if e != nil {
		return errors.New("Excel会话桥暂不可用")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return errors.New("Excel仍有在途请求，选路已暂停，请稍后重试")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("Excel会话桥拒绝操作，请检查服务状态")
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, (128<<10)+1))
	if e != nil || len(raw) > 128<<10 {
		return errors.New("Excel会话桥响应无效")
	}
	if json.Unmarshal(raw, out) != nil {
		return errors.New("Excel会话桥响应格式无效")
	}
	return nil
}
func (b *nativeExcelUDSBridge) Status(c context.Context) (out nativeExcelBridgeStatus, e error) {
	e = b.call(c, "GET", "/status", nil, &out)
	return
}
func (b *nativeExcelUDSBridge) Models(c context.Context) (out nativeExcelBridgeModels, e error) {
	e = b.call(c, "GET", "/models", nil, &out)
	return
}
func (b *nativeExcelUDSBridge) Bootstrap(c context.Context) (out nativeExcelBootstrap, e error) {
	e = b.call(c, "GET", "/bootstrap", nil, &out)
	return
}
func (b *nativeExcelUDSBridge) Session(c context.Context, s nativeExcelSession) (out nativeExcelBridgeStatus, e error) {
	e = b.call(c, "POST", "/session", s, &out)
	return
}
func (b *nativeExcelUDSBridge) Clear(c context.Context) (out nativeExcelBridgeStatus, e error) {
	e = b.call(c, "DELETE", "/session", nil, &out)
	return
}
