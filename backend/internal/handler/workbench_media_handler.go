package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/xai"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// WorkbenchMediaHandler keeps user-session credentials outside the browser and
// delegates all billable operations to the existing API-key gateway pipeline.
type WorkbenchMediaHandler struct {
	keys         imageWorkbenchKeyReader
	gateway      http.Handler
	resolver     imageWorkbenchRouteResolver
	capabilities workbenchVideoCapabilityResolver
}

type workbenchVideoCapabilityResolver interface {
	WorkbenchVideoCapabilities(context.Context, int64, string, string) (service.WorkbenchVideoCapabilities, error)
}

func NewWorkbenchMediaHandler(keys imageWorkbenchKeyReader, gateway http.Handler, resolver imageWorkbenchRouteResolver, capabilities ...workbenchVideoCapabilityResolver) *WorkbenchMediaHandler {
	h := &WorkbenchMediaHandler{keys: keys, gateway: gateway, resolver: resolver}
	if len(capabilities) > 0 {
		h.capabilities = capabilities[0]
	}
	return h
}

func (h *GatewayHandler) WorkbenchVideoCapabilities(ctx context.Context, groupID int64, platform, model string) (service.WorkbenchVideoCapabilities, error) {
	if h == nil {
		return service.NativeGrokVideoCapabilities(""), nil
	}
	return h.gatewayService.WorkbenchVideoCapabilities(ctx, groupID, platform, model)
}

// Models projects the selected key's ordinary gateway-visible catalog. It never
// appends a locally invented model list or exposes upstream routing information.
func (h *WorkbenchMediaHandler) Models(c *gin.Context) {
	kind := c.Query("kind")
	if kind != "chat" && kind != "video" {
		response.BadRequest(c, "Workbench model kind must be chat or video")
		return
	}
	key := h.selectedKey(c, c.Query("key_id"), kind)
	if key == nil {
		return
	}
	out := &workbenchModelsResponse{header: make(http.Header)}
	h.gateway.ServeHTTP(out, workbenchModelsRequest(c.Request, key.Key))
	if !writeWorkbenchGatewayError(c, out) {
		return
	}
	var payload struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(out.body.Bytes(), &payload); err != nil || payload.Data == nil {
		response.Error(c, http.StatusBadGateway, "Gateway returned an invalid model list")
		return
	}
	models := make([]gin.H, 0, len(payload.Data))
	seen := make(map[string]bool)
	capabilityCtx := service.WithWorkbenchVideoCapabilitySnapshot(c.Request.Context(), key.Group.ID)
	for _, raw := range payload.Data {
		model := gjson.ParseBytes(raw)
		id := strings.TrimSpace(model.Get("id").String())
		if id == "" {
			id = strings.TrimPrefix(strings.TrimSpace(model.Get("name").String()), "models/")
		}
		if id == "" || len(id) > 256 || seen[id] {
			continue
		}
		item := gin.H{"id": id}
		if kind == "video" {
			caps, err := h.videoCapabilities(capabilityCtx, key, id)
			if err != nil {
				response.InternalError(c, "Failed to resolve channel model capabilities")
				return
			}
			if !caps.Known && !h.modelAllowed(c.Request.Context(), key, kind, id, model) {
				continue
			}
			item["capabilities"] = caps
		} else if !h.modelAllowed(c.Request.Context(), key, kind, id, model) {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(model.Get("display_name").String())
		if label == "" {
			label = id
		}
		item["label"] = label
		models = append(models, item)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": models})
}

func (h *WorkbenchMediaHandler) ChatCompletions(c *gin.Context) {
	key := h.selectedKey(c, c.GetHeader("X-API-Key-ID"), "chat")
	if key == nil {
		return
	}
	c.Header("Cache-Control", "no-store")
	// SSE is not buffered or parsed here: cancellation, usage chunks, errors,
	// safety checks, rate limits and billing retain their gateway behavior.
	h.gateway.ServeHTTP(c.Writer, workbenchGatewayRequest(c.Request, "/v1/chat/completions", key.Key))
}

func (h *WorkbenchMediaHandler) CreateVideo(c *gin.Context) {
	key := h.selectedKey(c, c.GetHeader("X-API-Key-ID"), "video")
	if key == nil {
		return
	}
	body, target, ok := h.prepareVideo(c, key)
	if !ok {
		return
	}
	req := workbenchGatewayRequest(c.Request, target, key.Key)
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Del("Content-Encoding")
	req.Header.Del("Content-Length")
	h.writeVideoResponse(c, req, "", key.Key)
}

func (h *WorkbenchMediaHandler) VideoStatus(c *gin.Context) {
	taskID, ok := workbenchVideoTaskID(c)
	if !ok {
		return
	}
	h.videoResponse(c, taskID)
}

func (h *WorkbenchMediaHandler) videoResponse(c *gin.Context, taskID string) {
	key := h.selectedKey(c, c.GetHeader("X-API-Key-ID"), "video")
	if key == nil {
		return
	}
	target := "/v1/videos/generations"
	if taskID != "" {
		target = "/v1/videos/" + url.PathEscape(taskID)
	}
	h.writeVideoResponse(c, workbenchGatewayRequest(c.Request, target, key.Key), taskID, key.Key)
}

func (h *WorkbenchMediaHandler) writeVideoResponse(c *gin.Context, req *http.Request, taskID, credential string) {
	out := &workbenchModelsResponse{header: make(http.Header)}
	h.gateway.ServeHTTP(out, req)
	if !writeWorkbenchGatewayError(c, out) {
		return
	}
	payload, ok := workbenchVideoResponse(out.body.Bytes(), taskID, credential)
	if !ok {
		response.Error(c, http.StatusBadGateway, "Gateway returned an invalid video task")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(out.status, payload)
}

func (h *WorkbenchMediaHandler) VideoContent(c *gin.Context) {
	taskID, ok := workbenchVideoTaskID(c)
	if !ok {
		return
	}
	key := h.selectedKey(c, c.GetHeader("X-API-Key-ID"), "video")
	if key == nil {
		return
	}
	c.Header("Cache-Control", "no-store")
	// The gateway checks its durable user+key+task binding before resolving the
	// upstream account and signed URL. Never fetch a caller-supplied content URL.
	h.gateway.ServeHTTP(c.Writer, workbenchGatewayRequest(c.Request, "/v1/videos/"+url.PathEscape(taskID)+"/content", key.Key))
}

func (h *WorkbenchMediaHandler) selectedKey(c *gin.Context, rawID, kind string) *service.APIKey {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return nil
	}
	id, err := strconv.ParseInt(strings.TrimSpace(rawID), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Select an API key for the workbench")
		return nil
	}
	key, err := h.keys.GetByID(c.Request.Context(), id)
	if errors.Is(err, service.ErrAPIKeyNotFound) || (err == nil && (key == nil || key.UserID != subject.UserID)) {
		response.NotFound(c, "API key not found")
		return nil
	}
	if err != nil {
		response.InternalError(c, "Failed to load API key")
		return nil
	}
	if !key.IsActive() || key.IsExpired() || key.IsQuotaExhausted() {
		response.Forbidden(c, "This API key is inactive, expired or has exhausted its quota")
		return nil
	}
	if key.Trial != nil && kind != "chat" {
		response.Forbidden(c, "此体验道具仅支持文字 API")
		return nil
	}
	group := key.Group
	if group == nil || group.Status != service.StatusActive || !domain.IsGroupPlatform(group.Platform) {
		response.Forbidden(c, "Select an active workbench group")
		return nil
	}
	if kind == "video" && (!group.AllowImageGeneration || (group.Platform != service.PlatformGrok && group.Platform != service.PlatformComposite)) {
		response.Forbidden(c, "Select a Grok or composite group with video generation enabled")
		return nil
	}
	if kind == "chat" && (group.Platform == service.PlatformTypeSafe || (group.ClaudeCodeOnly && group.FallbackGroupID == nil)) {
		response.Forbidden(c, "This group does not support the Chat Completions endpoint")
		return nil
	}
	if strings.TrimSpace(key.Key) == "" {
		if key.Trial != nil && kind == "chat" {
			if reader, ok := h.keys.(interface {
				TrialCredentialForOwner(context.Context, int64, int64) (string, error)
			}); ok {
				credential, e := reader.TrialCredentialForOwner(c.Request.Context(), subject.UserID, key.ID)
				if e == nil && credential != "" {
					key.Key = credential
					return key
				}
			}
			response.Forbidden(c, "体验 Key 已失效或暂不可用")
			return nil
		}
		response.ErrorWithDetails(c, http.StatusBadRequest,
			"This historical key cannot be used in the workbench. Create a new API key in the same group.", "WORKBENCH_LEGACY_KEY", nil)
		return nil
	}
	return key
}

func (h *WorkbenchMediaHandler) modelAllowed(ctx context.Context, key *service.APIKey, kind, model string, metadata gjson.Result) bool {
	if key.Trial != nil {
		if kind != "chat" || key.Trial.TrialConfig == nil {
			return false
		}
		allowed := false
		for _, candidate := range key.Trial.TrialConfig.Models {
			if candidate == model {
				allowed = true
				break
			}
		}
		if !allowed {
			return false
		}
	}
	platform, upstreamModel := key.Group.Platform, model
	if platform == service.PlatformComposite {
		if h.resolver == nil {
			return false
		}
		endpoint := service.CompositeRouteEndpointChatCompletions
		if kind == "video" {
			// Existing /v1/videos uses the generic composite endpoint scope.
			endpoint = service.CompositeRouteEndpointAny
		}
		decision, err := h.resolver.Resolve(ctx, key.Group.ID, model, endpoint)
		if err != nil || !decision.Matched {
			return false
		}
		platform, upstreamModel = decision.TargetPlatform, decision.UpstreamModel
	}
	if kind == "video" {
		return platform == service.PlatformGrok && (workbenchVideoModel(upstreamModel) || workbenchModelHasOutput(metadata, "video"))
	}
	if !domain.IsConcretePlatform(platform) || platform == service.PlatformTypeSafe || !workbenchChatModel(upstreamModel) {
		return false
	}
	if output := workbenchModelOutput(metadata); output.IsArray() && !workbenchModelHasOutput(metadata, "text") {
		return false
	}
	if capability := metadata.Get("capabilities.chat_completions"); capability.Type == gjson.False {
		return false
	}
	for _, path := range []string{"supported_endpoint_types", "endpoints"} {
		if endpoints := metadata.Get(path); endpoints.IsArray() && len(endpoints.Array()) > 0 {
			compatible := false
			for _, endpoint := range endpoints.Array() {
				name := strings.ToLower(endpoint.String())
				compatible = compatible || strings.Contains(name, "chat") || strings.Contains(name, "responses") || strings.Contains(name, "messages") || strings.Contains(name, "generatecontent")
			}
			if !compatible {
				return false
			}
		}
	}
	return true
}

func workbenchModelOutput(metadata gjson.Result) gjson.Result {
	if output := metadata.Get("output_modalities"); output.Exists() {
		return output
	}
	return metadata.Get("modalities.output")
}

func workbenchModelHasOutput(metadata gjson.Result, modality string) bool {
	for _, value := range workbenchModelOutput(metadata).Array() {
		if value.String() == modality {
			return true
		}
	}
	return false
}

func workbenchVideoModel(model string) bool {
	model = strings.ToLower(xai.StripGrokProviderPrefix(strings.TrimSpace(model)))
	return strings.HasPrefix(model, "grok-imagine-video") || model == "grok-video" || model == "grok-video-latest" || model == "grok-video-1.5"
}

func workbenchChatModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	if slash := strings.LastIndexByte(model, '/'); slash >= 0 {
		model = model[slash+1:]
	}
	if model == "" || workbenchImageModel(model) || xai.IsGrokImagineModel(model) || workbenchVideoModel(model) {
		return false
	}
	for _, marker := range []string{"embedding", "rerank", "moderation", "dall-e", "whisper", "tts-", "-tts", "sora", "seedance", "imagen", "veo-"} {
		if strings.Contains(model, marker) {
			return false
		}
	}
	return true
}

var workbenchVideoIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,199}$`)

func workbenchVideoTaskID(c *gin.Context) (string, bool) {
	id := c.Param("task_id")
	if !workbenchVideoIDPattern.MatchString(id) {
		response.BadRequest(c, "Invalid video task ID")
		return "", false
	}
	return id, true
}

// Successful task responses are an explicit public projection: upstream signed
// URLs, credential-bearing metadata and arbitrary nested fields stay server-side.
func workbenchVideoResponse(body []byte, taskID, credential string) (gin.H, bool) {
	if !gjson.ValidBytes(body) {
		return nil, false
	}
	value := gjson.ParseBytes(body)
	first := func(paths ...string) gjson.Result {
		for _, path := range paths {
			if got := value.Get(path); got.Exists() && got.String() != "" {
				return got
			}
		}
		return gjson.Result{}
	}
	id := first("request_id", "id", "task_id", "data.request_id", "data.id", "data.task_id", "video.request_id", "video.id").String()
	if taskID != "" {
		if id != "" && id != taskID {
			return nil, false
		}
		id = taskID
	}
	if !workbenchVideoIDPattern.MatchString(id) || (credential != "" && strings.Contains(id, credential)) {
		return nil, false
	}
	status := first("status", "state", "data.status", "video.status").String()
	if status == "" {
		status = "pending"
	}
	safe := func(text string) string {
		if credential != "" {
			text = strings.ReplaceAll(text, credential, "[redacted]")
		}
		if len(text) > 2000 {
			text = text[:2000]
		}
		return text
	}
	out := gin.H{"id": id, "request_id": id, "status": safe(status), "content_url": "/api/v1/workbench/videos/" + url.PathEscape(id) + "/content"}
	for name, paths := range map[string][]string{
		"model":      {"model", "data.model", "video.model"},
		"resolution": {"resolution", "data.resolution", "video.resolution"},
		"message":    {"message", "data.message", "error.message", "data.error.message"},
	} {
		if text := first(paths...).String(); text != "" {
			out[name] = safe(text)
		}
	}
	for name, paths := range map[string][]string{
		"progress":   {"progress", "data.progress", "video.progress"},
		"duration":   {"duration", "data.duration", "video.duration"},
		"created_at": {"created_at", "data.created_at", "video.created_at"},
	} {
		if number := first(paths...); number.Type == gjson.Number {
			out[name] = number.Value()
		}
	}
	return out, true
}

// true means the buffered gateway response is successful and may be projected.
func writeWorkbenchGatewayError(c *gin.Context, out *workbenchModelsResponse) bool {
	c.Header("Cache-Control", "no-store")
	if out.overflow {
		response.Error(c, http.StatusBadGateway, "Gateway response is too large")
		return false
	}
	if out.status < 200 || out.status >= 300 {
		for _, name := range []string{"Retry-After", "X-Request-Id"} {
			if value := out.header.Get(name); value != "" {
				c.Header(name, value)
			}
		}
		status := out.status
		if status < 200 {
			status = http.StatusBadGateway
		}
		c.Data(status, out.header.Get("Content-Type"), out.body.Bytes())
		return false
	}
	return true
}
