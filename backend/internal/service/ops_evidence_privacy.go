package service

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

var opsDiagnosticToken = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// projectOpsDiagnosticJSON intentionally excludes free-form strings (including
// message/detail) and conversation/tool fields. Credential redaction alone does
// not remove private prompts echoed by upstream error responses.
func projectOpsDiagnosticJSON(value any) map[string]any {
	out := map[string]any{"body_omitted": true}
	root, ok := value.(map[string]any)
	if !ok {
		return out
	}
	for _, key := range []string{"code", "type", "status", "status_code", "request_id", "requestId"} {
		switch v := root[key].(type) {
		case string:
			if opsDiagnosticToken.MatchString(v) && redactContentModerationSecrets(v) == v {
				out[key] = v
			}
		case float64:
			if key == "status" || key == "status_code" || key == "code" {
				out[key] = v
			}
		}
	}
	for _, key := range []string{"error", "response"} {
		if child, ok := root[key].(map[string]any); ok {
			out[key] = projectOpsDiagnosticJSON(child)
		}
	}
	return out
}

func metadataOnlyOpsBody(raw string, maxBytes int) (string, bool, int) {
	if strings.TrimSpace(raw) == "" {
		return "", false, 0
	}
	var value any
	if json.Unmarshal([]byte(raw), &value) != nil {
		return `{"body_omitted":true,"format":"non_json"}`, true, len(raw)
	}
	encoded, _ := json.Marshal(projectOpsDiagnosticJSON(value))
	if maxBytes > 0 && len(encoded) > maxBytes {
		return `{"body_omitted":true}`, true, len(raw)
	}
	return string(encoded), true, len(raw)
}

func opsMetadataOnlyMessage(message string) string {
	if strings.TrimSpace(message) == "" {
		return ""
	}
	return "diagnostic text omitted; see error type, status and request ID"
}

func opsMetadataOnlyURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	// Query strings, userinfo and custom endpoint paths may contain prompt data.
	return u.Scheme + "://" + u.Host
}

func sanitizeOpsEntryText(entry *OpsInsertErrorLogInput) {
	if entry == nil {
		return
	}
	// Classify before removing free-form provider text. Both queue and direct
	// persistence call this function, so monitor/SLA ownership remains stable.
	NormalizeOpsClientRejection(entry)
	message := opsMetadataOnlyMessage(entry.ErrorMessage)
	if entry.IsBusinessLimited && entry.ErrorOwner == "client" && entry.ErrorPhase == "request" {
		switch entry.ErrorType {
		case "model_not_found":
			message = "model_not_found"
		case "context_limit":
			message = "context_length_exceeded"
		}
	}
	entry.ErrorMessage = message
	if entry.UpstreamErrorMessage != nil {
		v := opsMetadataOnlyMessage(*entry.UpstreamErrorMessage)
		entry.UpstreamErrorMessage = &v
	}
	if entry.ErrorBody != "" {
		entry.ErrorBody, _, _ = metadataOnlyOpsBody(entry.ErrorBody, OpsErrorLogQueueBodyMaxBytes)
	}
	if entry.UpstreamErrorDetail != nil {
		v, _, _ := metadataOnlyOpsBody(*entry.UpstreamErrorDetail, OpsErrorLogQueueBodyMaxBytes)
		entry.UpstreamErrorDetail = &v
	}
}
