package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type imageWorkbenchKeyReader interface {
	GetByID(context.Context, int64) (*service.APIKey, error)
}

type imageWorkbenchRouteResolver interface {
	Resolve(context.Context, int64, string, string) (service.CompositeRouteDecision, error)
}

// ImageWorkbenchHandler lets an authenticated owner use an existing key without
// disclosing the credential to the browser. Dispatch stays inside this process
// and traverses the ordinary gateway's authentication, ACL, limits and billing.
type ImageWorkbenchHandler struct {
	keys     imageWorkbenchKeyReader
	gateway  http.Handler
	resolver imageWorkbenchRouteResolver
}

func NewImageWorkbenchHandler(keys imageWorkbenchKeyReader, gateway http.Handler, resolver imageWorkbenchRouteResolver) *ImageWorkbenchHandler {
	return &ImageWorkbenchHandler{keys: keys, gateway: gateway, resolver: resolver}
}

func (h *ImageWorkbenchHandler) Models(c *gin.Context) {
	key := h.selectedKey(c, c.Query("key_id"))
	if key == nil {
		return
	}
	// Model lists are small JSON responses. Buffering this read-only route lets
	// us omit text models while retaining the gateway's visibility decisions.
	out := &workbenchModelsResponse{header: make(http.Header)}
	h.gateway.ServeHTTP(out, workbenchModelsRequest(c.Request, key.Key))
	if out.overflow {
		response.Error(c, http.StatusBadGateway, "Image model list is too large")
		return
	}
	if out.status >= http.StatusBadRequest {
		for _, name := range []string{"Retry-After", "X-Request-Id"} {
			if value := out.header.Get(name); value != "" {
				c.Header(name, value)
			}
		}
		c.Data(out.status, out.header.Get("Content-Type"), out.body.Bytes())
		return
	}
	var payload struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(out.body.Bytes(), &payload); err != nil || payload.Data == nil {
		response.Error(c, http.StatusBadGateway, "Gateway returned an invalid model list")
		return
	}
	models := make([]map[string]string, 0, len(payload.Data))
	seen := make(map[string]bool)
	for _, raw := range payload.Data {
		var model struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		}
		if err := json.Unmarshal(raw, &model); err != nil {
			continue
		}
		id := strings.TrimSpace(model.ID)
		if id == "" {
			id = strings.TrimPrefix(strings.TrimSpace(model.Name), "models/")
		}
		if id == "" || seen[id] || !h.imageModelAllowed(c.Request.Context(), key, id) {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(model.DisplayName)
		if label == "" {
			label = id
		}
		models = append(models, map[string]string{"id": id, "label": label})
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": models})
}

func (h *ImageWorkbenchHandler) Generations(c *gin.Context) {
	h.images(c, "/v1/images/generations")
}

const (
	workbenchEditMultipartLimit = 52 << 20 // Images plus multipart fields and boundaries.
	workbenchEditJSONLimit      = 72 << 20 // Base64-encoded images plus the JSON envelope.
)

func (h *ImageWorkbenchHandler) Edits(c *gin.Context) {
	limit := int64(workbenchEditJSONLimit)
	if isMultipartImagesContentType(c.GetHeader("Content-Type")) {
		limit = workbenchEditMultipartLimit
	}
	if c.Request.ContentLength > limit {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": gin.H{
			"type": "invalid_request_error", "message": buildBodyTooLargeMessage(limit),
		}})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	h.images(c, "/v1/images/edits")
}

func (h *ImageWorkbenchHandler) images(c *gin.Context, target string) {
	key := h.selectedKey(c, c.GetHeader("X-API-Key-ID"))
	if key == nil {
		return
	}
	c.Header("Cache-Control", "no-store")
	// No response buffering: streaming, cancellation, multipart uploads and
	// gateway error statuses work exactly as on the public Images API.
	h.gateway.ServeHTTP(c.Writer, workbenchGatewayRequest(c.Request, target, key.Key))
}

func (h *ImageWorkbenchHandler) selectedKey(c *gin.Context, rawID string) *service.APIKey {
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
	if key.Trial != nil {
		response.Forbidden(c, "此体验道具仅支持文字 API，请使用普通令牌进行图片创作")
		return nil
	}
	if key.Group == nil || key.Group.Status != service.StatusActive || !key.Group.AllowImageGeneration ||
		(key.Group.Platform != service.PlatformOpenAI && key.Group.Platform != service.PlatformGrok && key.Group.Platform != service.PlatformComposite) {
		response.Forbidden(c, "Select an active group with Images API access enabled")
		return nil
	}
	if strings.TrimSpace(key.Key) == "" {
		response.ErrorWithDetails(c, http.StatusBadRequest,
			"This historical key cannot be used in the workbench. Create a new API key in the same group.",
			"IMAGE_WORKBENCH_LEGACY_KEY", nil)
		return nil
	}
	return key
}

func workbenchModelsRequest(original *http.Request, credential string) *http.Request {
	req := workbenchGatewayRequest(original, "/v1/models", credential)
	return req.WithContext(service.WithConfiguredModelListing(req.Context()))
}

func workbenchGatewayRequest(original *http.Request, target, credential string) *http.Request {
	req := original.Clone(service.WithPlatformOperatingRequest(original.Context()))
	// A fixed local route is the only dispatch destination. In particular,
	// key_id/client_version and caller-supplied URLs never reach the gateway.
	req.URL = &url.URL{Path: target}
	req.RequestURI = target
	for _, name := range []string{"Authorization", "X-API-Key-ID", "X-Api-Key", "X-Goog-Api-Key", "Cookie", "If-None-Match", "If-Modified-Since"} {
		req.Header.Del(name)
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	return req
}

func workbenchImageModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return service.IsImageGenerationIntent("", model, nil) ||
		(strings.HasPrefix(model, "gemini-") && (strings.HasSuffix(model, "-image") || strings.Contains(model, "-image-")))
}

func (h *ImageWorkbenchHandler) imageModelAllowed(ctx context.Context, key *service.APIKey, model string) bool {
	if key.Group.Platform != service.PlatformComposite {
		return workbenchImageModel(model)
	}
	if h.resolver == nil {
		return false
	}
	decision, err := h.resolver.Resolve(ctx, key.Group.ID, model, service.CompositeRouteEndpointImages)
	return err == nil && decision.Matched &&
		(decision.TargetPlatform == service.PlatformOpenAI || decision.TargetPlatform == service.PlatformGrok) &&
		workbenchImageModel(decision.UpstreamModel)
}

const workbenchMaxModelsBytes = 2 << 20

type workbenchModelsResponse struct {
	header   http.Header
	status   int
	body     bytes.Buffer
	overflow bool
}

func (w *workbenchModelsResponse) Header() http.Header { return w.header }

func (w *workbenchModelsResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

func (w *workbenchModelsResponse) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.body.Len()+len(body) > workbenchMaxModelsBytes {
		w.overflow = true
		return 0, io.ErrShortBuffer
	}
	return w.body.Write(body)
}
