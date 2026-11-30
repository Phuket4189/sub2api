package service

import (
	"maps"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	OpenAIOAuthTransportModeExtraKey  = "openai_oauth_transport_mode"
	OpenAIOAuthTransportFirefoxUTLS   = "firefox_utls"
	openAIOAuthFirefoxTransportReason = "account_oauth_firefox_utls"
)

// The transport is an account opt-in independent of identity protection. The
// absence of this key preserves every existing HTTP/WebSocket policy.
func (a *Account) IsOpenAIOAuthFirefoxUTLSEnabled() bool {
	return a != nil && a.Platform == PlatformOpenAI && a.Type == AccountTypeOAuth &&
		a.Extra[OpenAIOAuthTransportModeExtraKey] == OpenAIOAuthTransportFirefoxUTLS
}

// ValidateOpenAIOAuthTransportConfiguration rejects ambiguous or unsupported
// routing instead of silently sending a request over a different transport.
func ValidateOpenAIOAuthTransportConfiguration(a *Account) error {
	if a == nil {
		return nil
	}
	raw, exists := a.Extra[OpenAIOAuthTransportModeExtraKey]
	if !exists || raw == nil || raw == "" {
		return nil
	}
	invalid := func(message string) error {
		return infraerrors.BadRequest("OPENAI_OAUTH_TRANSPORT_INVALID", message)
	}
	mode, ok := raw.(string)
	if !ok || mode != OpenAIOAuthTransportFirefoxUTLS {
		return invalid("未知的 OpenAI OAuth 上游传输模式")
	}
	if a.Platform != PlatformOpenAI || a.Type != AccountTypeOAuth || a.IsShadow() || a.IsOpenAIAgentIdentity() || a.IsOpenAIPersonalAccessToken() || nativeExcelManaged(a) {
		return invalid("Firefox uTLS 传输仅支持独立的官方 OpenAI OAuth 账号")
	}
	if a.IsOpenAIOAuthHTTPToWSEnabled() {
		return invalid("Firefox HTTP/SSE 与统一 WebSocket 上游不能同时启用")
	}
	if a.IsRandomProxy() {
		return invalid("Firefox uTLS 传输要求固定代理或直连，请先关闭随机代理")
	}
	return nil
}

// Repository partial writes validate their merged state while holding the row
// lock, so two individually valid edits cannot commit conflicting routes.
func HasOpenAIOAuthTransportUpdates(updates map[string]any) bool {
	for _, key := range []string{OpenAIOAuthTransportModeExtraKey, "openai_oauth_http_to_ws_enabled", ProxyModeExtraKey} {
		if _, exists := updates[key]; exists {
			return true
		}
	}
	return false
}

func ValidateOpenAIOAuthTransportUpdates(a *Account, updates map[string]any) error {
	if a == nil {
		return nil
	}
	merged := *a
	merged.Extra = maps.Clone(a.Extra)
	if merged.Extra == nil {
		merged.Extra = make(map[string]any)
	}
	maps.Copy(merged.Extra, updates)
	return ValidateOpenAIOAuthTransportConfiguration(&merged)
}
