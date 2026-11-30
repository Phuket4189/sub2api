package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// Only the explicitly authorized account-test entry points call this adapter.
// The administrative HTTP path remains unchanged; its internal probe alone gets
// a Responses ingress, and can never fall through to Chat, Codex or another account.
func (s *AccountTestService) testNativeExcelAccountConnection(c *gin.Context, account *Account, modelID, prompt, mode string) error {
	if s.nativeExcel == nil {
		return s.sendErrorAndEnd(c, "Excel工具测试服务尚未初始化")
	}
	if !isNativeExcelManagedBillingAccount(account) {
		return s.sendErrorAndEnd(c, "Excel托管账号类型已改变，请重新连接")
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", AccountTestModeDefault:
	default:
		return s.sendErrorAndEnd(c, "Excel托管账号仅支持Responses连接测试")
	}
	ctx := context.WithValue(c.Request.Context(), nativeExcelIngressKey{}, &nativeExcelIngress{Method: http.MethodPost, Path: "/v1/responses"})
	selected, err := s.nativeExcel.GuardIngress(ctx, account)
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	if !selected {
		return s.sendErrorAndEnd(c, "Excel托管账号不是当前工具绑定")
	}
	config, err := s.nativeExcel.Config(ctx)
	if err != nil || config.Mode != "managed" || config.ManagedAccountID != account.ID {
		return s.sendErrorAndEnd(c, "Excel托管账号绑定已改变，请重新连接")
	}
	model := strings.TrimSpace(modelID)
	if model == "" && len(config.Models) > 0 {
		model = config.Models[0]
	}
	allowed := false
	for _, candidate := range config.Models {
		if candidate == model {
			allowed = true
			break
		}
	}
	if _, known := nativeExcelBillingBaseModel(model); !known || !allowed {
		return s.sendErrorAndEnd(c, "测试模型不在当前Excel工具白名单中")
	}
	// Preserve the sidecar alias exactly; account model_mapping is not a
	// substitute for a native Excel billing or protocol adapter.
	payload := createPelicanOpenAIPayload(model, false, prompt, "")
	if options, ok := pelicanTestOptionsFromContext(ctx); ok {
		payload = createPelicanOpenAIPayload(model, false, options.prompt, options.reasoningEffort)
	}
	applyIntelligentPayloadPrompt(ctx, payload)
	body, err := json.Marshal(payload)
	if err != nil {
		return s.sendErrorAndEnd(c, "Excel测试请求无效")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, config.SidecarURL+"/responses", bytes.NewReader(body))
	if err != nil {
		return s.sendErrorAndEnd(c, "无法构建Excel测试请求")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	request = WithAccountTrafficRequest(request, account)
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	s.sendEvent(c, TestEvent{Type: "test_start", Model: model})
	response, err := accountTrafficController(s.httpUpstream).DoHTTP(request, func(controlled *http.Request) (*http.Response, error) {
		response, handled, err := s.nativeExcel.RoundTrip(controlled.Context(), controlled, account, "/v1/responses", model)
		if !handled {
			return nil, errors.New("Excel工具绑定已改变，测试未转发")
		}
		return response, err
	})
	if err != nil {
		return s.sendErrorAndEnd(c, err.Error())
	}
	if response == nil || response.Body == nil {
		return s.sendErrorAndEnd(c, "Excel测试未收到有效响应")
	}
	defer response.Body.Close()
	return s.processOpenAIStream(c, response.Body)
}
