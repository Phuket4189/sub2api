package service

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

// CyberEvidence is stored only after a confirmed upstream cyber_policy event.
// It contains bounded, redacted text, never the raw request or binary attachments.
type CyberEvidence struct {
	Version      int                    `json:"version"`
	ExpiresAt    string                 `json:"expires_at,omitempty"`
	Truncated    bool                   `json:"truncated"`
	OmittedItems int                    `json:"omitted_items"`
	Messages     []CyberEvidenceMessage `json:"messages"`
}

type CyberEvidenceMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

const maxCyberEvidenceBytes = 32 * 1024
const maxCyberEvidenceMessages = 32

var cyberQuotedSecret = regexp.MustCompile(`(?i)(["'](?:api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|session[_-]?token|token|session|cookie|set[_-]?cookie|authorization|bearer|password|passwd|pwd|secret|client[_-]?secret|private[_-]?key)["']\s*:\s*)(?:"(?:\\.|[^"\\])*(?:"|$)|'(?:\\.|[^'\\])*(?:'|$))`)

// Explicit credential-key assignments have no minimum value length. This
// covers JSON scalars, YAML and key=value text, including quoted values.
var cyberAssignedSecret = regexp.MustCompile(`(?i)((?:^|[^A-Za-z0-9_-])["']?(?:api[_-]?key|access[_-]?token|refresh[_-]?token|id[_-]?token|session[_-]?token|token|session|cookie|set[_-]?cookie|authorization|bearer|password|passwd|pwd|secret|client[_-]?secret|private[_-]?key)["']?\s*[:=]\s*)(?:"(?:\\.|[^"\\])*(?:"|$)|'(?:\\.|[^'\\])*(?:'|$)|[^\s,;{}\[\]"'，。；、]+)`)
var cyberPEMSecret = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`)

func redactCyberEvidenceText(text string) string {
	text = cyberPEMSecret.ReplaceAllString(text, "[private key omitted]")
	text = cyberQuotedSecret.ReplaceAllString(text, `${1}"[redacted]"`)
	text = cyberAssignedSecret.ReplaceAllString(text, `${1}"[redacted]"`)
	return redactContentModerationSecrets(text)
}

// BuildCyberEvidence must be called after checking the upstream cyber mark.
// Latest messages get priority; instructions and system/developer text are also
// eligible. Large inputs are bounded before redaction and again after JSON encoding.
func BuildCyberEvidence(body []byte) *CyberEvidence {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return nil
	}
	root := gjson.ParseBytes(body)
	evidence := &CyberEvidence{Version: 1, Messages: []CyberEvidenceMessage{}}
	add := func(role, text string) {
		if strings.TrimSpace(text) == "" {
			return
		}
		if len(evidence.Messages) >= maxCyberEvidenceMessages {
			evidence.Truncated = true
			evidence.OmittedItems++
			return
		}
		// Redact complete fields before slicing; cutting a quoted password first can
		// leave an unterminated secret that no longer matches its redaction pattern.
		text = redactCyberEvidenceText(text)
		if len(text) > maxCyberEvidenceBytes {
			text = text[:maxCyberEvidenceBytes]
			for !utf8.ValidString(text) {
				text = text[:len(text)-1]
			}
			evidence.Truncated = true
		}
		evidence.Messages = append(evidence.Messages, CyberEvidenceMessage{Role: role, Text: text})
	}
	var textParts func(gjson.Result) []string
	textParts = func(value gjson.Result) []string {
		if value.Type == gjson.String {
			return []string{value.String()}
		}
		if value.IsArray() {
			var result []string
			for _, item := range value.Array() {
				result = append(result, textParts(item)...)
				if len(result) >= 64 {
					evidence.Truncated = true
					break
				}
			}
			return result
		}
		if value.IsObject() {
			typ := value.Get("type").String()
			switch typ {
			case "text", "input_text", "output_text", "":
				if text := value.Get("text"); text.Type == gjson.String {
					return []string{text.String()}
				}
			}
			evidence.OmittedItems++
		}
		return nil
	}
	messages := root.Get("input")
	if !messages.Exists() {
		messages = root.Get("messages")
	}
	if messages.Type == gjson.String {
		add("user", messages.String())
	}
	items := messages.Array()
	if messages.IsObject() {
		items = []gjson.Result{messages}
	}
	// Visit newest first so a long transcript cannot evict the triggering turn.
	for i := len(items) - 1; i >= 0; i-- {
		if len(evidence.Messages) >= maxCyberEvidenceMessages {
			evidence.Truncated = true
			evidence.OmittedItems += i + 1
			break
		}
		item := items[i]
		role := item.Get("role").String()
		typ := item.Get("type").String()
		switch role {
		case "user", "assistant", "system", "developer", "tool":
		default:
			if typ == "function_call_output" || typ == "custom_tool_call_output" {
				role = "tool"
			} else {
				evidence.OmittedItems++
				continue
			}
		}
		content := item.Get("content")
		if !content.Exists() && role == "tool" {
			content = item.Get("output")
		}
		add(role, strings.Join(textParts(content), "\n"))
	}
	// Restore chronology inside the retained window.
	for i, j := 0, len(evidence.Messages)-1; i < j; i, j = i+1, j-1 {
		evidence.Messages[i], evidence.Messages[j] = evidence.Messages[j], evidence.Messages[i]
	}
	instructions := root.Get("instructions")
	if instructions.Type == gjson.String {
		add("instructions", instructions.String())
	}
	if system := root.Get("system"); system.Exists() {
		add("system", strings.Join(textParts(system), "\n"))
	}
	if len(evidence.Messages) == 0 {
		return nil
	}
	boundCyberEvidence(evidence)
	return evidence
}

func boundCyberEvidence(evidence *CyberEvidence) {
	// Reserve room for expires_at, which is assigned from trusted retention config.
	for {
		raw, _ := json.Marshal(evidence)
		if len(raw) <= maxCyberEvidenceBytes-128 {
			return
		}
		evidence.Truncated = true
		longest := 0
		for i := range evidence.Messages {
			if len(evidence.Messages[i].Text) > len(evidence.Messages[longest].Text) {
				longest = i
			}
		}
		text := evidence.Messages[longest].Text
		if len(text) > 256 {
			text = text[:len(text)/2]
			for !utf8.ValidString(text) {
				text = text[:len(text)-1]
			}
			evidence.Messages[longest].Text = text + " [truncated]"
		} else {
			evidence.Messages = append(evidence.Messages[:longest], evidence.Messages[longest+1:]...)
			evidence.OmittedItems++
		}
	}
}

func prepareCyberEvidence(evidence *CyberEvidence, retentionDays int, now time.Time) *CyberEvidence {
	if evidence == nil {
		return nil
	}
	result := *evidence
	result.Messages = append([]CyberEvidenceMessage(nil), evidence.Messages...)
	for i := range result.Messages {
		result.Messages[i].Text = redactCyberEvidenceText(result.Messages[i].Text)
	}
	result.ExpiresAt = now.UTC().AddDate(0, 0, retentionDays).Format(time.RFC3339Nano)
	boundCyberEvidence(&result)
	return &result
}

func cyberEvidenceExcerpt(evidence *CyberEvidence) string {
	if evidence == nil {
		return ""
	}
	for i := len(evidence.Messages) - 1; i >= 0; i-- {
		if evidence.Messages[i].Role == "user" {
			return trimRunes(evidence.Messages[i].Text, maxModerationExcerptRunes)
		}
	}
	return ""
}
