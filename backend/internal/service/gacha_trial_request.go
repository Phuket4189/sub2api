package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

func PrepareGachaTrialTextRequest(path string, body []byte) ([]byte, string, error) {
	fail := func(message string) ([]byte, string, error) { return nil, "", errors.New(message) }
	path = strings.TrimRight(path, "/")
	isGemini := strings.HasPrefix(path, "/v1beta/models/") && (strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent"))
	isResponses := path == "/v1/responses" || path == "/responses" || path == "/backend-api/codex/responses"
	isChat := path == "/v1/chat/completions"
	isMessages := path == "/v1/messages"
	if !isGemini && !isResponses && !isChat && !isMessages {
		return fail("此体验道具当前仅支持文字对话；异步媒体、实时会话和其他接口不可用")
	}
	object, err := uniqueTrialObject(body)
	if err != nil {
		return fail("请提供无重复字段的 JSON 对话请求")
	}
	contentField := "messages"
	if isGemini {
		contentField = "contents"
	}
	if isResponses {
		contentField = "input"
	}
	var content any
	if raw := object[contentField]; len(raw) == 0 || json.Unmarshal(raw, &content) != nil {
		return fail("请提供非空的文字对话内容")
	}
	switch value := content.(type) {
	case string:
		if !isResponses || strings.TrimSpace(value) == "" {
			return fail("请提供非空的文字对话内容")
		}
	case []any:
		if len(value) == 0 {
			return fail("请提供非空的文字对话内容")
		}
	default:
		return fail("文字对话内容格式无效")
	}
	if trialContainsMedia(object) {
		return fail("文字体验 Key 不支持图片、视频、音频或文件输入输出")
	}
	for _, name := range []string{"generation_config", "cache_control"} {
		if len(object[name]) > 0 {
			return fail("体验请求请使用标准文字接口参数")
		}
	}
	for _, name := range []string{"n", "best_of"} {
		if raw := object[name]; len(raw) > 0 {
			var n int
			if json.Unmarshal(raw, &n) != nil || n != 1 {
				return fail("体验请求每次只允许一个生成结果")
			}
		}
	}
	if raw := object["service_tier"]; len(raw) > 0 {
		var tier string
		if json.Unmarshal(raw, &tier) != nil || (tier != "auto" && tier != "default") {
			return fail("体验 Key 不支持额外计费的服务等级")
		}
	}
	if bytes.Equal(bytes.TrimSpace(object["background"]), []byte("true")) {
		return fail("体验 Key 不支持后台异步任务")
	}
	for _, field := range []string{"previous_response_id", "conversation", "file_ids", "attachments"} {
		if raw := object[field]; len(raw) > 0 && string(raw) != "null" {
			return fail("体验 Key 不支持跨请求服务端会话或文件引用")
		}
	}
	if raw := object["tools"]; len(raw) > 0 {
		var tools []json.RawMessage
		if json.Unmarshal(raw, &tools) != nil {
			return fail("工具格式无效")
		}
		for _, toolBody := range tools {
			tool, e := uniqueTrialObject(toolBody)
			if e != nil {
				return fail("工具参数含重复字段")
			}
			var kind string
			if raw := tool["type"]; len(raw) > 0 && json.Unmarshal(raw, &kind) != nil {
				return fail("工具类型无效")
			}
			if kind != "" && kind != "function" {
				return fail("体验 Key 仅支持客户端函数工具，不支持收费托管工具")
			}
			if isGemini {
				for name := range tool {
					if name != "functionDeclarations" && name != "function_declarations" {
						return fail("Gemini 体验仅支持客户端函数工具")
					}
				}
			}
		}
	}
	model := ""
	if isGemini {
		_, model, _ = strings.Cut(path, "/models/")
		model, _, _ = strings.Cut(model, ":")
		for _, name := range []string{"cachedContent", "cached_content"} {
			if len(object[name]) > 0 {
				return fail("体验 Key 不支持缓存存储引用")
			}
		}
	} else {
		if json.Unmarshal(object["model"], &model) != nil || strings.TrimSpace(model) == "" {
			return fail("请选择体验道具允许的模型")
		}
		model = strings.TrimSpace(model)
	}
	if !GachaTrialTextModel(model) {
		return fail("此道具只支持文字模型")
	}
	maxima := 0
	for _, name := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		if raw, ok := object[name]; ok {
			if isGemini || (isResponses && name != "max_output_tokens") || (isMessages && name != "max_tokens") || (isChat && name == "max_output_tokens") {
				return fail("请使用当前接口对应的输出 token 上限字段")
			}
			maxima++
			var value int
			if json.Unmarshal(raw, &value) != nil || value < 1 || value > 4096 {
				return fail("体验请求输出上限须为 1–4096 token")
			}
		}
	}
	if maxima > 1 {
		return fail("请只设置一个输出 token 上限字段")
	}
	if isGemini {
		var generation map[string]json.RawMessage
		if raw := object["generationConfig"]; len(raw) > 0 {
			generation, err = uniqueTrialObject(raw)
			if err != nil {
				return fail("generationConfig 格式无效")
			}
		}
		if generation == nil {
			generation = map[string]json.RawMessage{}
		}
		for _, name := range []string{"max_tokens", "max_output_tokens", "candidate_count"} {
			if len(generation[name]) > 0 {
				return fail("请使用 Gemini 标准生成参数")
			}
		}
		if raw := generation["candidateCount"]; len(raw) > 0 {
			var count int
			if json.Unmarshal(raw, &count) != nil || count != 1 {
				return fail("体验请求每次只允许一个生成结果")
			}
		}
		if raw := generation["maxOutputTokens"]; len(raw) > 0 {
			var value int
			if json.Unmarshal(raw, &value) != nil || value < 1 || value > 4096 {
				return fail("体验请求输出上限须为 1–4096 token")
			}
		} else {
			generation["maxOutputTokens"] = json.RawMessage(`512`)
		}
		object["generationConfig"], _ = json.Marshal(generation)
	} else if maxima == 0 {
		name := "max_tokens"
		if isResponses {
			name = "max_output_tokens"
		}
		object[name] = json.RawMessage(`512`)
	}
	if isResponses {
		object["store"] = json.RawMessage(`false`)
	}
	prepared, err := json.Marshal(object)
	if err != nil {
		return fail("无法读取体验请求")
	}
	return prepared, model, nil
}

func trialContainsMedia(object map[string]json.RawMessage) bool {
	for _, field := range []string{"audio", "image", "video", "image_config", "imageConfig"} {
		if len(object[field]) > 0 {
			return true
		}
	}
	if raw := object["modalities"]; len(raw) > 0 {
		var values []string
		if json.Unmarshal(raw, &values) != nil {
			return true
		}
		for _, v := range values {
			if !strings.EqualFold(v, "text") {
				return true
			}
		}
	}
	var walk func(any) bool
	walk = func(value any) bool {
		switch node := value.(type) {
		case []any:
			for _, v := range node {
				if walk(v) {
					return true
				}
			}
		case map[string]any:
			for name, v := range node {
				switch strings.ToLower(name) {
				case "additional_tools", "additionaltools":
					return true
				case "inlinedata", "inline_data", "filedata", "file_data", "image_url", "input_audio", "video_url", "imageconfig", "image_config":
					return true
				case "responsemodalities", "response_modalities":
					values, ok := v.([]any)
					if !ok {
						return true
					}
					for _, modality := range values {
						s, ok := modality.(string)
						if !ok || !strings.EqualFold(s, "text") {
							return true
						}
					}
				case "type":
					if s, ok := v.(string); ok {
						switch strings.ToLower(s) {
						case "image", "image_url", "input_image", "input_audio", "audio", "video", "file", "input_file", "computer_use_preview", "image_generation", "web_search", "web_search_preview", "code_interpreter", "file_search", "mcp":
							return true
						}
					}
				}
				if walk(v) {
					return true
				}
			}
		}
		return false
	}
	for _, field := range []string{"input", "messages", "contents", "system", "generationConfig"} {
		if raw := object[field]; len(raw) > 0 {
			var value any
			if json.Unmarshal(raw, &value) != nil || walk(value) {
				return true
			}
		}
	}
	return false
}

func uniqueTrialObject(body []byte) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, errors.New("object required")
	}
	object := map[string]json.RawMessage{}
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return nil, err
		}
		name, ok := token.(string)
		if !ok {
			return nil, errors.New("field required")
		}
		// Case variants also collide in Go's normal JSON struct binding.
		for key := range object {
			if strings.EqualFold(key, name) {
				return nil, errors.New("duplicate field")
			}
		}
		var raw json.RawMessage
		if err = decoder.Decode(&raw); err != nil {
			return nil, err
		}
		for _, canonical := range []string{"model", "messages", "input", "contents", "system", "modalities", "audio", "image", "video", "image_config", "imageConfig", "background", "tools", "type", "previous_response_id", "conversation", "file_ids", "attachments", "generationConfig", "generation_config", "maxOutputTokens", "candidateCount", "cachedContent", "cached_content", "cache_control", "max_tokens", "max_completion_tokens", "max_output_tokens", "n", "best_of", "service_tier", "store"} {
			if strings.EqualFold(name, canonical) {
				name = canonical
				break
			}
		}
		object[name] = raw
	}
	if _, err = decoder.Token(); err != nil {
		return nil, err
	}
	if _, err = decoder.Token(); err != io.EOF {
		return nil, errors.New("trailing JSON")
	}
	return object, nil
}

func GachaTrialTextModel(model string) bool {
	value := strings.ToLower(strings.TrimSpace(model))
	for _, marker := range []string{"image", "imagine", "flux", "seedream", "stable-diffusion", "sdxl", "banana", "dall-e", "veo-", "sora", "seedance", "video", "audio", "tts", "whisper", "embedding", "rerank"} {
		if strings.Contains(value, marker) {
			return false
		}
	}
	return value != ""
}
