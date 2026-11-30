package service

import (
	"context"
	"encoding/json"
	"github.com/gin-gonic/gin"
	"net/http"
	"sync/atomic"
)

type nativeExcelIngressKey struct{}
type nativeExcelIngress struct {
	Method, Path string
	selected     atomic.Bool
	attempted    atomic.Bool
	generation   atomic.Int64
}

// Install before request path normalization or protocol conversion. Keeping this
// in context means cloned requests cannot reinterpret Chat/Messages/WS as Responses.
func NativeExcelIngressMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request != nil && c.Request.URL != nil {
			ctx := context.WithValue(c.Request.Context(), nativeExcelIngressKey{}, &nativeExcelIngress{Method: c.Request.Method, Path: c.Request.URL.Path})
			c.Request = c.Request.WithContext(ctx)
		}
		c.Next()
	}
}
func NativeExcelOriginalPath(ctx context.Context) string {
	ingress, ok := ctx.Value(nativeExcelIngressKey{}).(*nativeExcelIngress)
	if !ok || ingress.Method != http.MethodPost {
		return ""
	}
	switch ingress.Path {
	case "/v1/responses", "/openai/v1/responses", "/responses", "/backend-api/codex/responses":
		return "/v1/responses"
	default:
		return ingress.Path
	}
}

// Selected remains true for the entire ingress request. Upstream failure handlers
// must preserve the sidecar error and never switch accounts after this marker.
func NativeExcelSelected(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, ok := ctx.Value(nativeExcelIngressKey{}).(*nativeExcelIngress)
	return ok && v.selected.Load()
}
func markNativeExcelSelected(ctx context.Context) {
	if v, ok := ctx.Value(nativeExcelIngressKey{}).(*nativeExcelIngress); ok {
		v.selected.Store(true)
	}
}

func nativeExcelTryAttempt(ctx context.Context) bool {
	v, ok := ctx.Value(nativeExcelIngressKey{}).(*nativeExcelIngress)
	return ok && v.attempted.CompareAndSwap(false, true)
}

type NativeExcelTransportError struct {
	Message     string
	StatusCode  int
	Body        []byte
	ContentType string
	Headers     http.Header
}

func nativeExcelError(code int, message string) *NativeExcelTransportError {
	body, _ := json.Marshal(map[string]any{"error": map[string]string{"type": "native_excel_error", "message": message}})
	return &NativeExcelTransportError{Message: message, StatusCode: code, Body: body, ContentType: "application/json", Headers: make(http.Header)}
}

func (e *NativeExcelTransportError) Error() string { return e.Message }
