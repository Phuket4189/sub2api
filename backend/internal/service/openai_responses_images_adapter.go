package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

const responsesImagesAdapterKey = "responses_images_adapter"
const responsesImagesAdapterLimit = 64 << 20

func useResponsesImagesAdapter(account *Account, body []byte) bool {
	return account != nil && account.IsOpenAIApiKey() && account.getExtraBool(responsesImagesAdapterKey) &&
		isOpenAIImageGenerationModel(gjson.GetBytes(body, "model").String())
}

// Parse only the self-contained image subset. Unsupported history/tool items
// must fail before contacting the upstream, rather than silently losing context.
func responsesImageInput(body []byte) (map[string]any, []string, error) {
	var request map[string]json.RawMessage
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, nil, errors.New("invalid Responses JSON")
	}
	for _, key := range []string{"previous_response_id", "conversation"} {
		if raw := request[key]; len(raw) > 0 && string(raw) != "null" && string(raw) != `""` {
			return nil, nil, fmt.Errorf("%s requires native Responses; send full image input instead", key)
		}
	}
	if gjson.GetBytes(body, "tool_choice").String() == "none" {
		return nil, nil, errors.New("image-only requests cannot disable image generation")
	}
	if gjson.GetBytes(body, "background").Type == gjson.True || gjson.GetBytes(body, "store").Bool() {
		return nil, nil, errors.New("background or stored Responses require a native Responses upstream")
	}
	model := gjson.GetBytes(body, "model").String()
	payload := map[string]any{"model": model, "n": 1, "response_format": "b64_json"}
	var tools []map[string]json.RawMessage
	if raw := request["tools"]; len(raw) > 0 && string(raw) != "null" {
		if json.Unmarshal(raw, &tools) != nil || len(tools) > 1 {
			return nil, nil, errors.New("image-only requests support one image_generation tool")
		}
	}
	options := map[string]json.RawMessage{}
	if len(tools) == 1 {
		var kind string
		_ = json.Unmarshal(tools[0]["type"], &kind)
		if kind != "image_generation" {
			return nil, nil, errors.New("non-image tools require native Responses")
		}
		options = tools[0]
		if raw := options["model"]; len(raw) > 0 {
			var selected string
			if json.Unmarshal(raw, &selected) != nil || (selected != "" && selected != model) {
				return nil, nil, errors.New("tool model must match the requested image model")
			}
		}
	}
	for _, key := range []string{"image_mask", "mask"} {
		if raw := options[key]; len(raw) > 0 && string(raw) != "null" {
			return nil, nil, errors.New("masked edits require the native Images edits endpoint")
		}
		if raw := request[key]; len(raw) > 0 && string(raw) != "null" {
			return nil, nil, errors.New("masked edits require the native Images edits endpoint")
		}
	}
	for _, key := range []string{"size", "quality", "background", "output_format", "output_compression", "moderation", "input_fidelity", "style"} {
		raw := options[key]
		if len(raw) == 0 {
			raw = request[key]
		}
		if len(raw) > 0 && string(raw) != "null" {
			var value any
			if json.Unmarshal(raw, &value) != nil {
				return nil, nil, fmt.Errorf("invalid image option %s", key)
			}
			payload[key] = value
		}
	}
	if raw := request["n"]; len(raw) > 0 && string(raw) != "1" {
		return nil, nil, errors.New("this Responses image adapter supports one image per request")
	}
	var parts []string
	var images []string
	if raw := request["instructions"]; len(raw) > 0 && string(raw) != "null" {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return nil, nil, errors.New("instructions must be text")
		}
		if text != "" {
			parts = append(parts, "Instructions: "+text)
		}
	}
	var simple string
	if json.Unmarshal(request["input"], &simple) == nil {
		parts = append(parts, simple)
	} else {
		var input []map[string]json.RawMessage
		if json.Unmarshal(request["input"], &input) != nil {
			return nil, nil, errors.New("input must be text or image messages")
		}
		for _, message := range input {
			var kind, role string
			_ = json.Unmarshal(message["type"], &kind)
			_ = json.Unmarshal(message["role"], &role)
			if (kind != "" && kind != "message") || (role != "user" && role != "assistant" && role != "system" && role != "developer") {
				return nil, nil, errors.New("unsupported history item; send self-contained image messages")
			}
			var text string
			if json.Unmarshal(message["content"], &text) == nil {
				parts = append(parts, role+": "+text)
				continue
			}
			var content []map[string]json.RawMessage
			if json.Unmarshal(message["content"], &content) != nil {
				return nil, nil, errors.New("invalid message content")
			}
			for _, item := range content {
				var typ string
				_ = json.Unmarshal(item["type"], &typ)
				switch typ {
				case "input_text", "output_text", "text":
					if json.Unmarshal(item["text"], &text) != nil {
						return nil, nil, errors.New("invalid image prompt")
					}
					parts = append(parts, role+": "+text)
				case "input_image":
					var address string
					if json.Unmarshal(item["image_url"], &address) != nil || address == "" {
						return nil, nil, errors.New("input_image needs an image_url")
					}
					images = append(images, address)
				default:
					return nil, nil, fmt.Errorf("unsupported image message content %s", typ)
				}
			}
		}
	}
	prompt := strings.Join(parts, "\n\n")
	if strings.TrimSpace(prompt) == "" || len(prompt) > 1<<20 {
		return nil, nil, errors.New("image prompt must contain 1–1048576 bytes")
	}
	if len(images) > 16 {
		return nil, nil, errors.New("at most 16 input images are supported")
	}
	payload["prompt"] = prompt
	return payload, images, nil
}

func (s *OpenAIGatewayService) responsesImagesPayload(ctx context.Context, account *Account, body []byte) ([]byte, string, string, error) {
	payload, images, err := responsesImageInput(body)
	if err != nil {
		return nil, "", "", err
	}
	if len(images) == 0 {
		raw, err := json.Marshal(payload)
		return raw, "application/json", openAIImagesGenerationsEndpoint, err
	}
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	for key, value := range payload {
		if err = writer.WriteField(key, fmt.Sprint(value)); err != nil {
			return nil, "", "", err
		}
	}
	total := 0
	for index, address := range images {
		if strings.HasPrefix(strings.ToLower(address), "data:") && len(address) > base64.StdEncoding.EncodedLen(20<<20)+512 {
			return nil, "", "", errors.New("input image exceeds 20 MiB")
		}
		encoded, e := s.fetchOpenAIImageURLBase64(ctx, account, address)
		if e != nil {
			return nil, "", "", fmt.Errorf("could not read input image %d", index+1)
		}
		if len(encoded) > base64.StdEncoding.EncodedLen(20<<20) {
			return nil, "", "", errors.New("input image exceeds 20 MiB")
		}
		data, e := base64.StdEncoding.DecodeString(encoded)
		if e != nil {
			return nil, "", "", errors.New("invalid input image encoding")
		}
		total += len(data)
		if total > 32<<20 {
			return nil, "", "", errors.New("input images exceed 32 MiB")
		}
		media := http.DetectContentType(data)
		ext := ""
		switch media {
		case "image/png":
			ext = "png"
		case "image/jpeg":
			ext = "jpg"
		case "image/webp":
			ext = "webp"
		default:
			return nil, "", "", errors.New("input images must be PNG, JPEG or WebP")
		}
		header := textproto.MIMEHeader{}
		header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="image[]"; filename="input-%d.%s"`, index, ext))
		header.Set("Content-Type", media)
		part, e := writer.CreatePart(header)
		if e != nil {
			return nil, "", "", e
		}
		if _, e = part.Write(data); e != nil {
			return nil, "", "", e
		}
	}
	if err = writer.Close(); err != nil {
		return nil, "", "", err
	}
	return buffer.Bytes(), writer.FormDataContentType(), openAIImagesEditsEndpoint, nil
}

// Capture only the existing Images response. The original caller remains the
// sole owner of Responses framing, HTTP writes and usage persistence.
type responsesImagesCapture struct {
	gin.ResponseWriter
	header  http.Header
	body    bytes.Buffer
	status  int
	written bool
	err     error
}

func (w *responsesImagesCapture) Header() http.Header { return w.header }
func (w *responsesImagesCapture) WriteHeader(code int) {
	if !w.written {
		w.status = code
	}
}
func (w *responsesImagesCapture) WriteHeaderNow() { w.written = true }
func (w *responsesImagesCapture) Write(p []byte) (int, error) {
	w.written = true
	if w.body.Len()+len(p) > responsesImagesAdapterLimit {
		w.err = errors.New("image response exceeds adapter limit")
		return 0, w.err
	}
	return w.body.Write(p)
}
func (w *responsesImagesCapture) WriteString(p string) (int, error) { return w.Write([]byte(p)) }
func (w *responsesImagesCapture) Status() int                       { return w.status }
func (w *responsesImagesCapture) Size() int {
	if !w.written {
		return -1
	}
	return w.body.Len()
}
func (w *responsesImagesCapture) Written() bool { return w.written }
func (w *responsesImagesCapture) Flush()        { w.written = true }

func (s *OpenAIGatewayService) forwardResponsesViaImages(ctx context.Context, c *gin.Context, account *Account, body []byte) (*OpenAIForwardResult, error) {
	bad := func(status int, message string) (*OpenAIForwardResult, error) {
		MarkOpsClientBusinessLimited(c, OpsClientBusinessLimitedReasonLocalPolicyDenied)
		MarkResponseCommitted(c)
		c.JSON(status, gin.H{"error": gin.H{"type": "invalid_request_error", "message": message}})
		return nil, errors.New(message)
	}
	if !GroupAllowsImageGeneration(apiKeyGroup(getAPIKeyFromContext(c))) {
		return bad(403, ImageGenerationPermissionMessage())
	}
	if isOpenAIResponsesCompactPath(c) {
		return bad(400, "image generation does not support compact requests")
	}
	if account.RequestIntegrityMode() == "enforce" {
		return bad(400, "strict request integrity requires a native Responses upstream")
	}
	imageBody, contentType, endpoint, err := s.responsesImagesPayload(ctx, account, body)
	if err != nil {
		return bad(400, err.Error())
	}
	child := c.Copy()
	child.Request = c.Request.Clone(ctx)
	child.Request.URL.Path = endpoint
	child.Request.Header.Set("Content-Type", contentType)
	child.Request.Header.Set("Accept", "application/json")
	child.Request.Header.Del("OpenAI-Beta")
	child.Request.Header.Del("x-codex-turn-state")
	child.Request.Body = io.NopCloser(bytes.NewReader(imageBody))
	capture := &responsesImagesCapture{ResponseWriter: c.Writer, header: make(http.Header), status: 200}
	child.Writer = capture
	parsed, err := s.ParseOpenAIImagesRequest(child, imageBody)
	if err != nil {
		return bad(400, err.Error())
	}
	stream := gjson.GetBytes(body, "stream").Bool()
	type outcome struct {
		result *OpenAIForwardResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- outcome{err: errors.New("image adapter execution failed")}
			}
		}()
		result, err := s.ForwardImages(ctx, child, account, imageBody, parsed, "")
		done <- outcome{result, err}
	}()
	interval := 10 * time.Second
	if s.cfg != nil && s.cfg.Gateway.StreamKeepaliveInterval > 0 {
		interval = time.Duration(s.cfg.Gateway.StreamKeepaliveInterval) * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	committed, disconnected := false, false
	cancelled := c.Request.Context().Done()
	var out outcome
wait:
	for {
		select {
		case out = <-done:
			break wait
		case <-cancelled:
			disconnected = true
			cancelled = nil
		case <-ticker.C:
			if stream && !disconnected {
				c.Header("Content-Type", "text/event-stream")
				c.Header("Cache-Control", "no-cache")
				MarkResponseCommitted(c)
				committed = true
				if _, e := io.WriteString(c.Writer, ": keepalive\n\n"); e != nil {
					disconnected = true
				}
				c.Writer.Flush()
			}
		}
	}
	for key, value := range child.Keys {
		c.Set(key, value)
	}
	if committed {
		MarkResponseCommitted(c)
	}
	SetActualOpenAIUpstreamEndpoint(c, endpoint)
	if capture.err != nil && out.err == nil {
		out.err = capture.err
	}
	if out.err != nil {
		if committed {
			if !disconnected {
				raw, _ := json.Marshal(gin.H{"type": "response.failed", "sequence_number": 0, "response": gin.H{"id": "resp_" + uuid.NewString(), "object": "response", "status": "failed", "error": gin.H{"code": "image_upstream_failed", "message": "Image generation failed; inspect upstream error details"}}})
				_, _ = fmt.Fprintf(c.Writer, "event: response.failed\ndata: %s\n\n", raw)
				c.Writer.Flush()
			}
			return out.result, errors.New("image adapter upstream failed after stream commit")
		}
		if capture.written {
			for key, values := range capture.header {
				c.Writer.Header()[key] = values
			}
			c.Data(capture.status, "application/json", capture.body.Bytes())
		}
		return out.result, out.err
	}
	var response struct {
		Data []struct {
			Base64        string `json:"b64_json"`
			URL           string `json:"url"`
			RevisedPrompt string `json:"revised_prompt"`
		} `json:"data"`
	}
	if json.Unmarshal(capture.body.Bytes(), &response) != nil || len(response.Data) != 1 || strings.TrimSpace(response.Data[0].Base64) == "" {
		if stream {
			MarkResponseCommitted(c)
			c.Header("Content-Type", "text/event-stream")
			_, _ = io.WriteString(c.Writer, "event: response.failed\ndata: {\"type\":\"response.failed\",\"sequence_number\":0,\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"invalid_image_response\",\"message\":\"Upstream did not return one encoded image\"}}}\n\n")
			c.Writer.Flush()
		} else {
			c.JSON(502, gin.H{"error": gin.H{"type": "upstream_error", "message": "Upstream did not return one encoded image"}})
		}
		return nil, errors.New("invalid Images response")
	}
	decoded, decodeErr := base64.StdEncoding.DecodeString(response.Data[0].Base64)
	if decodeErr != nil || !strings.HasPrefix(http.DetectContentType(decoded), "image/") {
		MarkResponseCommitted(c)
		if stream {
			c.Header("Content-Type", "text/event-stream")
			_, _ = io.WriteString(c.Writer, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"invalid_image_data\",\"message\":\"Invalid upstream image data\"}}}\n\n")
			c.Writer.Flush()
		} else {
			c.JSON(502, gin.H{"error": gin.H{"message": "Invalid upstream image data"}})
		}
		return nil, errors.New("invalid upstream image data")
	}
	result := out.result
	if result == nil {
		return nil, errors.New("missing image usage result")
	}
	result.Stream = stream
	result.UpstreamEndpoint = endpoint
	result.UpstreamTerminalEvent = "response.completed"
	result.ClientDisconnect = disconnected
	item := gin.H{"id": "ig_" + uuid.NewString(), "type": "image_generation_call", "status": "completed", "result": response.Data[0].Base64, "revised_prompt": response.Data[0].RevisedPrompt}
	format := parsed.OutputFormat
	if format == "" {
		format = "png"
	}
	item["output_format"] = format
	final := gin.H{"id": "resp_" + uuid.NewString(), "object": "response", "store": false, "created_at": time.Now().Unix(), "status": "completed", "model": result.Model, "output": []any{item}, "usage": gin.H{"input_tokens": result.Usage.InputTokens, "output_tokens": result.Usage.OutputTokens, "total_tokens": result.Usage.InputTokens + result.Usage.OutputTokens}}
	if !stream {
		c.JSON(200, final)
		return result, nil
	}
	MarkResponseCommitted(c)
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("X-Accel-Buffering", "no")
	sequence := 0
	emit := func(kind string, value gin.H) {
		if disconnected {
			return
		}
		value["type"] = kind
		value["sequence_number"] = sequence
		sequence++
		raw, e := json.Marshal(value)
		if e != nil {
			disconnected = true
			return
		}
		if _, e = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", kind, raw); e != nil {
			disconnected = true
		}
		c.Writer.Flush()
	}
	initial := gin.H{}
	for k, v := range final {
		initial[k] = v
	}
	initial["status"] = "in_progress"
	initial["output"] = []any{}
	delete(initial, "usage")
	pending := gin.H{"id": item["id"], "type": "image_generation_call", "status": "in_progress"}
	emit("response.created", gin.H{"response": initial})
	emit("response.in_progress", gin.H{"response": initial})
	emit("response.output_item.added", gin.H{"output_index": 0, "item": pending})
	emit("response.image_generation_call.in_progress", gin.H{"output_index": 0, "item_id": item["id"]})
	emit("response.image_generation_call.completed", gin.H{"output_index": 0, "item_id": item["id"]})
	emit("response.output_item.done", gin.H{"output_index": 0, "item": item})
	emit("response.completed", gin.H{"response": final})
	result.ClientDisconnect = disconnected
	return result, nil
}
