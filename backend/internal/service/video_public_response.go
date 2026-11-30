package service

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const videoPublicContextKey = "video_public_response"

var publicVideoID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

func isPublicVideoRequest(c *gin.Context) bool { return c != nil && c.GetBool(videoPublicContextKey) }

// Never use provider-authored text in a public failure. Keep the diagnostic in
// the operations context and return a stable, platform-owned error contract.
func writePublicVideoError(c *gin.Context, status int, body []byte) {
	if c == nil || c.Writer.Written() {
		return
	}
	setOpsUpstreamError(c, status, "Video provider request failed", truncateString(string(body), 2048))
	code, message := "video_service_error", "Video request failed. Please contact support with the platform request ID."
	switch status {
	case 400, 422:
		code, message = "video_request_rejected", "Video request was rejected. Check the input and generation parameters."
	case 404:
		code, message = "video_not_found", "Video task or content is unavailable."
	case 429:
		code, message = "video_service_busy", "Video service is busy. Please try again later."
	case 408, 504:
		code, message = "video_timeout", "Video request timed out. If a task ID was returned, check its status before submitting again."
	}
	if status < 400 || status == 401 || status == 403 {
		status = http.StatusBadGateway
	}
	MarkResponseCommitted(c)
	c.Header("Cache-Control", "no-store")
	c.JSON(status, gin.H{"error": gin.H{"type": "video_error", "code": code, "message": message}})
}

// Project known task fields instead of recursively redacting provider payloads:
// unknown debug/metadata fields can contain hosts, credentials or HTML.
func writePublicVideoResponse(c *gin.Context, resp *http.Response, body []byte) {
	if resp.StatusCode >= 300 {
		writePublicVideoError(c, resp.StatusCode, body)
		return
	}
	if resp.StatusCode == http.StatusNoContent {
		c.Status(http.StatusNoContent)
		c.Writer.WriteHeaderNow()
		return
	}
	root := gjson.ParseBytes(body)
	if !gjson.ValidBytes(body) || !root.IsObject() {
		writePublicVideoError(c, 502, body)
		return
	}
	id := firstNonEmpty(root.Get("id").String(), root.Get("request_id").String(), root.Get("task_id").String())
	if !publicVideoID.MatchString(id) {
		writePublicVideoError(c, 502, body)
		return
	}
	status := strings.ToLower(root.Get("status").String())
	switch status {
	case "", "queued", "pending", "processing", "running", "in_progress", "completed", "done", "succeeded", "failed", "cancelled", "canceled", "expired":
	default:
		writePublicVideoError(c, 502, body)
		return
	}
	failed := status == "failed" || status == "expired" || status == "cancelled" || status == "canceled" || (root.Get("error").Exists() && root.Get("error").Type != gjson.Null)
	out := map[string]any{"id": id}
	if root.Get("request_id").Exists() {
		out["request_id"] = id
	}
	if status != "" {
		out["status"] = status
	}
	if failed {
		if status != "expired" && status != "cancelled" && status != "canceled" {
			out["status"] = "failed"
		}
		out["error"] = gin.H{"code": "video_generation_failed", "message": "Video generation did not complete. Please contact support with the task ID."}
		setOpsUpstreamError(c, 200, "Video task failed", truncateString(string(body), 2048))
	} else {
		if root.Get("object").String() == "video" {
			out["object"] = "video"
		}
		usage := map[string]any{}
		for _, key := range []string{"input_tokens", "output_tokens", "completion_tokens", "total_tokens"} {
			if v := root.Get("usage." + key); v.Type == gjson.Number {
				usage[key] = v.Value()
			}
		}
		if len(usage) > 0 {
			out["usage"] = usage
		}
		for _, key := range []string{"created_at", "updated_at", "completed_at", "expires_at", "progress", "duration", "seconds", "fps", "seed"} {
			if v := root.Get(key); v.Type == gjson.Number {
				out[key] = v.Value()
			}
		}
		// Only fixed enums and dimensions, never arbitrary provider strings.
		for _, key := range []string{"resolution", "size", "ratio"} {
			v := root.Get(key).String()
			if regexp.MustCompile(`^[0-9pkx:]{1,16}$`).MatchString(v) {
				out[key] = v
			}
		}
		completed := status == "completed" || status == "done" || status == "succeeded"
		if completed {
			if strings.Contains(c.Request.URL.Path, "/contents/generations/tasks") {
				// Native Ark clients consume the signed result URL. Failed/pending tasks
				// never expose it; this compatibility path is separate from /v1/videos.
				if u := root.Get("content.video_url"); u.Type == gjson.String {
					out["content"] = gin.H{"video_url": u.String()}
				}
			} else {
				proxy := grokMediaContentProxyURL(c, id)
				out["url"], out["video_url"], out["content_url"] = proxy, proxy, proxy
				out["video"] = gin.H{"url": proxy}
			}
		}
	}
	MarkResponseCommitted(c)
	c.Header("Cache-Control", "no-store")
	encoded, _ := json.Marshal(out)
	c.Data(resp.StatusCode, "application/json", encoded)
}
