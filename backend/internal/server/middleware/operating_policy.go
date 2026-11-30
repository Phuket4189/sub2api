package middleware

import (
	"bytes"
	"encoding/json"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"net/http"
	"strings"
)

// prepareOperatingPolicy is scoped to trusted platform dispatches. It does not
// replace the gateway's ordinary authentication, ACL or billing checks.
func prepareOperatingPolicy(c *gin.Context, keys *service.APIKeyService, key *service.APIKey, google bool) (func(), bool) {
	if c.Request == nil || !service.IsPlatformOperatingRequest(c.Request.Context()) {
		return func() {}, true
	}
	fail := func(status int, code, message string) (func(), bool) {
		if google {
			abortWithGoogleError(c, status, message)
		} else {
			AbortWithError(c, status, code, message)
		}
		return nil, false
	}
	settings := keys.OperatingSettings()
	p, err := settings.GetOperatingPolicy(c.Request.Context())
	if err != nil {
		return fail(503, "OPERATING_POLICY_UNAVAILABLE", "运营策略暂不可用")
	}
	region, err := settings.OperatingRegion(c.Request.Context(), p, key.UserID)
	if err != nil {
		return fail(503, "OPERATING_POLICY_UNAVAILABLE", "区域设置暂不可用")
	}
	path := strings.TrimRight(c.Request.URL.Path, "/")
	// Read-only billing and usage remain available during maintenance/closure.
	if c.Request.Method == http.MethodGet && (path == "/v1/usage" || path == "/v1/sub2api/billing") {
		return func() {}, true
	}
	gid := int64(0)
	if key.GroupID != nil {
		gid = *key.GroupID
	}
	a := p.GroupAccess(region, gid)
	code := "OPERATING_POLICY_RESTRICTED"
	status := 403
	if p.Mode == "maintenance" {
		code = "OPERATING_MAINTENANCE"
		status = 503
	}
	if p.Mode == "closed" {
		code = "OPERATING_CLOSED"
		status = 503
	}
	if !a.Allowed {
		return fail(status, code, a.Reason)
	}
	c.Request = c.Request.WithContext(service.WithOperatingRequestResolved(c.Request.Context(), settings, key.UserID, gid, p, region))
	restricted := p.Mode != "all_models" || a.ModelRestrictions
	if !restricted {
		return func() {}, true
	}
	if restricted && strings.HasPrefix(path, "/antigravity/") {
		return fail(403, code, "当前运营模式不支持强制供应商入口，请使用标准 API 路径")
	}
	// Models supplied after upgrade cannot be safely validated by an HTTP-only
	// admission guard. Restricted modes deliberately reject these transports.
	if restricted && strings.EqualFold(c.GetHeader("Upgrade"), "websocket") {
		return fail(403, code, "当前运营模式暂不开放 WebSocket，请使用 HTTP API")
	}
	if c.Request.Method == http.MethodGet && strings.HasSuffix(path, "/models") {
		if a.ModelRestrictions {
			original := c.Writer
			capture := &operatingModelWriter{ResponseWriter: original}
			c.Writer = capture
			return func() { c.Writer = original; capture.finish(a.AllowedModels, a.DeniedModels) }, true
		}
		return func() {}, true
	}
	var models []string
	if model := groupModelAllowlistModelFromParams(c); model != "" {
		models = append(models, model)
	}
	if len(models) == 0 && (c.Request.Method == http.MethodPost || c.Request.Method == http.MethodPut || c.Request.Method == http.MethodPatch) {
		var ok bool
		models, ok = groupModelAllowlistModelsFromBody(c)
		if !ok {
			return nil, false
		}
		if p.RestrictsOperatingClasses(region) || a.ModelRestrictions {
			body, readOK := readAdmissionRequestBody(c)
			if !readOK {
				return nil, false
			}
			if service.OperatingHostedGenerationTools(body) {
				return fail(403, code, "当前模型供应范围不开放内置图片或视频生成工具，请通过原生图像/视频接口明确指定模型")
			}
		}

	}
	if model := strings.TrimSpace(c.Query("model")); model != "" {
		models = append(models, model)
	}
	if len(models) == 0 && restricted && c.Request.Method != http.MethodGet && c.Request.Method != http.MethodDelete {
		return fail(403, code, "当前运营模式要求请求明确指定已分类的模型")
	}
	for _, model := range models {
		if ma := p.ModelAccess(region, gid, model); !ma.Allowed {
			return fail(403, code, ma.Reason)
		}
	}

	return func() {}, true
}

type operatingModelWriter struct {
	gin.ResponseWriter
	body   bytes.Buffer
	status int
}

func (w *operatingModelWriter) WriteHeader(code int) { w.status = code }
func (w *operatingModelWriter) WriteHeaderNow()      {}
func (w *operatingModelWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	if w.body.Len()+len(b) > 4<<20 {
		return 0, http.ErrContentLength
	}
	return w.body.Write(b)
}
func (w *operatingModelWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *operatingModelWriter) Status() int {
	if w.status == 0 {
		return 200
	}
	return w.status
}
func (w *operatingModelWriter) Size() int     { return w.body.Len() }
func (w *operatingModelWriter) Written() bool { return w.body.Len() > 0 || w.status != 0 }
func (w *operatingModelWriter) Flush()        {}
func (w *operatingModelWriter) finish(allowed []string, denied ...[]string) {
	status := w.Status()
	body := w.body.Bytes()
	if status < 400 {
		var payload map[string]json.RawMessage
		if json.Unmarshal(body, &payload) != nil {
			status = 503
			body = []byte(`{"error":{"type":"OPERATING_POLICY_UNAVAILABLE","message":"Model discovery could not be safely filtered"}}`)
		} else {
			foundArray := false
			for _, field := range []string{"data", "models"} {
				raw, ok := payload[field]
				if !ok {
					continue
				}
				foundArray = true
				var entries []json.RawMessage
				if json.Unmarshal(raw, &entries) != nil {
					status = 503
					body = []byte(`{"error":{"type":"OPERATING_POLICY_UNAVAILABLE","message":"Invalid model discovery schema"}}`)
					break
				}
				filtered := []json.RawMessage{}
				for _, entry := range entries {
					var item struct {
						ID   string `json:"id"`
						Name string `json:"name"`
						Slug string `json:"slug"`
					}
					if json.Unmarshal(entry, &item) != nil {
						continue
					}
					id := item.ID
					if id == "" {
						id = item.Name
					}
					if id == "" {
						id = item.Slug
					}
					id = strings.TrimPrefix(id, "models/")
					permitted := allowed == nil
					for _, model := range allowed {
						if model == id {
							permitted = true
							break
						}
					}
					if len(denied) > 0 {
						for _, model := range denied[0] {
							if model == id {
								permitted = false
								break
							}
						}
					}
					if permitted {
						filtered = append(filtered, entry)
					}
				}
				payload[field], _ = json.Marshal(filtered)
			}
			if !foundArray {
				status = 503
				body = []byte(`{"error":{"type":"OPERATING_POLICY_UNAVAILABLE","message":"Unknown model discovery schema"}}`)
			}
			if status < 400 {
				body, _ = json.Marshal(payload)
			}
		}
	}
	w.ResponseWriter.Header().Del("Content-Length")
	w.ResponseWriter.Header().Del("Content-Encoding")
	w.ResponseWriter.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(status)
	_, _ = w.ResponseWriter.Write(body)
}

// Recheck after composite rewrites so a permitted alias cannot hide an
// unclassified upstream model. Forced-platform aliases are rejected above.
func OperatingPolicyResolvedModel() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request == nil || !service.OperatingRequestNeedsModelCheck(c.Request.Context()) {
			c.Next()
			return
		}
		models := []string{}
		if actual, ok := service.ResolvedUpstreamModelFromContext(c.Request.Context()); ok {
			models = append(models, actual)
		}
		if model := groupModelAllowlistModelFromParams(c); model != "" {
			models = append(models, model)
		}
		if len(models) == 0 && (c.Request.Method == http.MethodPost || c.Request.Method == http.MethodPut || c.Request.Method == http.MethodPatch) {
			var ok bool
			models, ok = groupModelAllowlistModelsFromBody(c)
			if !ok {
				return
			}
		}
		for _, m := range models {
			if err := service.CheckOperatingRequest(c.Request.Context(), m); err != nil {
				groupModelAllowlistErrorWriter(c)(c, 403, err.Error())
				c.Abort()
				return
			}
		}
		c.Next()
	}
}
