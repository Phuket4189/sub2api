package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type openAIPriorityFailbackRequestContextKey struct{}

// WithOpenAIPriorityFailbackRequest opts in only requests whose history can be
// replayed on another account. Unknown input/state shapes keep their affinity.
// The HTTP Responses handler is the sole caller; WS and other entry points do
// not acquire this marker implicitly.
func WithOpenAIPriorityFailbackRequest(ctx context.Context, c *gin.Context, body []byte) context.Context {
	if ctx == nil {
		return ctx
	}
	safe := openAIPriorityFailbackHTTPReplaySafe(ctx, c, body)
	// Always replace an inherited marker, including for an unsafe subsequent turn.
	return context.WithValue(ctx, openAIPriorityFailbackRequestContextKey{}, safe)
}

func openAIPriorityFailbackRequestSafe(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	safe, _ := ctx.Value(openAIPriorityFailbackRequestContextKey{}).(bool)
	return safe
}

func openAIPriorityFailbackHTTPReplaySafe(ctx context.Context, c *gin.Context, body []byte) bool {
	if c == nil || c.Request == nil || c.Request.Method != http.MethodPost {
		return false
	}
	if _, bound := openAIGuardianParentAffinityFromContext(ctx); bound {
		return false
	}
	for key, values := range c.Request.Header {
		key = strings.ToLower(key)
		if key == "upgrade" || strings.HasPrefix(key, "sec-websocket-") ||
			key == openAISubagentHeader || key == codexParentThreadIDHeader ||
			key == "x-codex-turn-state" || key == "conversation_id" || key == "conversation-id" ||
			strings.Contains(key, "task") || strings.Contains(key, "parent") || strings.Contains(key, "owner") || strings.Contains(key, "subagent") {
			return false
		}
		for _, value := range values {
			if key == "connection" && strings.Contains(strings.ToLower(value), "upgrade") {
				return false
			}
			if key == codexTurnMetadataHeader && (!gjson.Valid(value) || !openAIPriorityFailbackMetadataSafe(gjson.Parse(value), true)) {
				return false
			}
		}
	}
	if !gjson.ValidBytes(body) {
		return false
	}
	root := gjson.ParseBytes(body)
	if !openAIPriorityFailbackObjectSafe(root, func(key string, value gjson.Result) bool {
		switch key {
		case "model":
			return value.Type == gjson.String && !strings.EqualFold(strings.TrimSpace(value.Str), codexAutoReviewModel)
		case "input":
			return true // Validated below, with full tool-call coverage.
		case "instructions":
			return value.Type == gjson.String
		case "metadata", "client_metadata":
			return openAIPriorityFailbackMetadataSafe(value, false)
		case "tools":
			return openAIPriorityFailbackToolsSafe(value)
		case "background":
			return value.Type == gjson.False
		case "stream", "temperature", "top_p", "max_output_tokens", "tool_choice", "parallel_tool_calls",
			"reasoning", "text", "service_tier", "store", "user", "prompt_cache_key", "prompt_cache_retention",
			"stream_options", "truncation", "safety_identifier", "max_tool_calls", "top_logprobs", "include":
			return !openAIPriorityFailbackHasState(value)
		default:
			// Includes previous_response_id, conversation, prompt references,
			// context_management, and future fields with unknown replay semantics.
			return false
		}
	}) {
		return false
	}
	input := root.Get("input")
	if input.Type == gjson.String {
		return strings.TrimSpace(input.Str) != ""
	}
	if !input.IsArray() {
		return false
	}
	hasMessage, valid := false, true
	input.ForEach(func(_, item gjson.Result) bool {
		itemType := item.Get("type").String()
		switch itemType {
		case "", "message":
			valid = openAIPriorityFailbackMessageSafe(item)
			hasMessage = hasMessage || valid
		case "function_call", "custom_tool_call":
			valid = openAIPriorityFailbackToolItemSafe(item, false)
		case "function_call_output", "custom_tool_call_output":
			valid = openAIPriorityFailbackToolItemSafe(item, true)
		default:
			valid = false
		}
		return valid
	})
	if !valid || !hasMessage {
		return false
	}
	coverage := AnalyzeToolCallOutputContextCoverageBytes(body)
	return !coverage.HasFunctionCallOutput || coverage.ContextCoversAllCallIDs
}

// ForEach also sees duplicate JSON keys, unlike unmarshalling into a map. Do not
// let two interpretations of the same input produce a replay-safety marker.
func openAIPriorityFailbackObjectSafe(object gjson.Result, accept func(string, gjson.Result) bool) bool {
	if !object.IsObject() {
		return false
	}
	seen := make(map[string]struct{})
	valid := true
	object.ForEach(func(key, value gjson.Result) bool {
		if _, duplicate := seen[key.Str]; duplicate {
			valid = false
			return false
		}
		seen[key.Str] = struct{}{}
		valid = accept(key.Str, value)
		return valid
	})
	return valid
}

func openAIPriorityFailbackMessageSafe(item gjson.Result) bool {
	role := item.Get("role").String()
	if role != "user" && role != "assistant" && role != "system" && role != "developer" {
		return false
	}
	if !openAIPriorityFailbackObjectSafe(item, func(key string, value gjson.Result) bool {
		switch key {
		case "type", "role", "id", "status", "phase":
			return value.Type == gjson.String
		case "content":
			return openAIPriorityFailbackTextContentSafe(value)
		default:
			return false
		}
	}) {
		return false
	}
	return openAIPriorityFailbackTextContentSafe(item.Get("content"))
}

func openAIPriorityFailbackTextContentSafe(content gjson.Result) bool {
	if content.Type == gjson.String {
		return true
	}
	if !content.IsArray() || len(content.Array()) == 0 {
		return false
	}
	valid := true
	content.ForEach(func(_, part gjson.Result) bool {
		partType := part.Get("type").String()
		valid = (partType == "input_text" || partType == "output_text" || partType == "text") &&
			part.Get("text").Type == gjson.String && openAIPriorityFailbackObjectSafe(part, func(key string, value gjson.Result) bool {
			switch key {
			case "type", "text":
				return value.Type == gjson.String
			case "annotations", "logprobs":
				return value.IsArray() && len(value.Array()) == 0
			default:
				return false
			}
		})
		return valid
	})
	return valid
}

func openAIPriorityFailbackToolItemSafe(item gjson.Result, output bool) bool {
	if strings.TrimSpace(item.Get("call_id").String()) == "" {
		return false
	}
	if output {
		if !openAIPriorityFailbackTextContentSafe(item.Get("output")) {
			return false
		}
	} else {
		if strings.TrimSpace(item.Get("name").String()) == "" {
			return false
		}
		payload := "arguments"
		if item.Get("type").String() == "custom_tool_call" {
			payload = "input"
		}
		if item.Get(payload).Type != gjson.String {
			return false
		}
	}
	return openAIPriorityFailbackObjectSafe(item, func(key string, value gjson.Result) bool {
		switch key {
		case "type", "call_id", "id", "status":
			return value.Type == gjson.String
		case "name", "arguments", "input":
			return !output && value.Type == gjson.String
		case "output":
			return output && openAIPriorityFailbackTextContentSafe(value)
		default:
			return false
		}
	})
}

func openAIPriorityFailbackToolsSafe(tools gjson.Result) bool {
	if !tools.IsArray() {
		return false
	}
	valid := true
	tools.ForEach(func(_, tool gjson.Result) bool {
		kind := tool.Get("type").String()
		// Client-defined function/custom tools are replayable. Hosted tools may
		// contain account-owned stores, containers, or other server-side handles.
		valid = (kind == "function" || kind == "custom") && openAIPriorityFailbackObjectSafe(tool, func(_ string, _ gjson.Result) bool {
			// Reject ambiguous tool descriptors while leaving arbitrary client
			// parameter schemas intact. A last-key-wins decoder must not turn a
			// seemingly local function into an account-owned hosted tool.
			return true
		})
		return valid
	})
	return valid
}

func openAIPriorityFailbackMetadataSafe(metadata gjson.Result, embedded bool) bool {
	return openAIPriorityFailbackObjectSafe(metadata, func(key string, value gjson.Result) bool {
		key = strings.ToLower(key)
		if key == codexTurnMetadataHeader {
			return !embedded && value.Type == gjson.String && gjson.Valid(value.Str) &&
				openAIPriorityFailbackMetadataSafe(gjson.Parse(value.Str), true)
		}
		if key == "request_kind" {
			return value.Type == gjson.String && value.Str == "turn"
		}
		if strings.Contains(key, "parent") || strings.Contains(key, "subagent") || strings.Contains(key, "task") ||
			strings.Contains(key, "owner") || strings.Contains(key, "review") || strings.Contains(key, "conversation") ||
			strings.Contains(key, "response") || strings.Contains(key, "state") || strings.Contains(key, "compact") ||
			strings.Contains(key, "encrypted") {
			return false
		}
		// Scalar tracking labels do not carry replayable history. Unknown nested
		// metadata could hide an ownership structure, so keep its current account.
		return !value.IsObject() && !value.IsArray()
	})
}

func openAIPriorityFailbackHasState(value gjson.Result) bool {
	if !value.IsObject() && !value.IsArray() {
		return false
	}
	unsafe := false
	value.ForEach(func(key, child gjson.Result) bool {
		switch strings.ToLower(key.Str) {
		case "previous_response_id", "conversation", "file_id", "encrypted_content", "compaction", "task_id", "owner_account_id":
			unsafe = true
		default:
			unsafe = openAIPriorityFailbackHasState(child)
		}
		return !unsafe
	})
	return unsafe
}
