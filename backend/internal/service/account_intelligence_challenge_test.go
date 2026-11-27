//go:build unit

package service

import (
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestIntelligenceChallengeUsesSelectedAccount(t *testing.T) {
	for _, tt := range []struct {
		challenge, platform, model, prompt, path, stream, answer string
	}{
		{
			"candy", PlatformOpenAI, "gpt-5.4", candyChallengePrompt, "input.0.content",
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"3\"}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"4\"}\n\ndata: {\"type\":\"response.completed\"}\n\n",
			"34",
		},
		{
			"pelican", PlatformAnthropic, "claude-sonnet-4-6", pelicanChallengePrompt, "messages.0.content",
			"data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"<html>\"}}\n\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"</html>\"}}\n\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n",
			"<html></html>",
		},
	} {
		t.Run(tt.challenge, func(t *testing.T) {
			c, out := newTestContext()
			proxy := &Proxy{ID: 8, Protocol: "http", Host: "proxy.example.test", Port: 3128}
			account := &Account{
				ID: 32, Platform: tt.platform, Type: AccountTypeAPIKey, ProxyID: &proxy.ID, Proxy: proxy,
				Credentials: map[string]any{"api_key": "selected-account-key"},
			}
			repo := &numericProbeTestRepo{account: account}
			upstream := &httpUpstreamRecorder{resp: newJSONResponse(http.StatusOK, tt.stream)}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
			require.NoError(t, svc.TestIntelligence(c, account.ID, tt.model, tt.challenge))
			require.Equal(t, []int64{account.ID}, repo.lookups)
			require.Len(t, upstream.requests, 1)
			require.Equal(t, proxy.URL(), upstream.lastProxyURL)
			if tt.platform == PlatformAnthropic {
				require.Equal(t, "selected-account-key", upstream.lastReq.Header.Get("x-api-key"))
			} else {
				require.Equal(t, "Bearer selected-account-key", upstream.lastReq.Header.Get("Authorization"))
			}
			require.Equal(t, tt.model, gjson.GetBytes(upstream.lastBody, "model").String())
			require.Equal(t, tt.prompt, gjson.GetBytes(upstream.lastBody, tt.path).String())
			require.True(t, gjson.GetBytes(upstream.lastBody, "stream").Bool())
			require.Equal(t, "text/event-stream", out.Header().Get("Content-Type"))
			answer, errMsg := parseTestSSEOutput(out.Body.String())
			require.Empty(t, errMsg)
			require.Equal(t, tt.answer, answer)
			require.Contains(t, out.Body.String(), `"type":"test_complete"`)
		})
	}
}

func TestIntelligenceChallengeRejectsUnknownType(t *testing.T) {
	c, out := newTestContext()
	repo := &numericProbeTestRepo{}
	upstream := &httpUpstreamRecorder{}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream}
	require.Error(t, svc.TestIntelligence(c, 32, "gpt-5.4", "unknown"))
	require.Empty(t, repo.lookups)
	require.Empty(t, upstream.requests)
	_, errMsg := parseTestSSEOutput(out.Body.String())
	require.Contains(t, errMsg, "supported intelligence test")
}

func TestIntelligenceChallengeRejectsOutputLimit(t *testing.T) {
	for _, tt := range []struct {
		name, platform, model, stream string
	}{
		{
			"Chat Completions length", PlatformOpenAI, "gpt-5.4",
			"data: {\"choices\":[{\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n",
		},
		{
			"Anthropic max_tokens", PlatformAnthropic, "claude-sonnet-4-6",
			"data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"partial\"}}\n\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"max_tokens\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, out := newTestContext()
			repo := &numericProbeTestRepo{account: &Account{
				ID: 32, Platform: tt.platform, Type: AccountTypeAPIKey,
				Credentials: map[string]any{"api_key": "test-key"},
				Extra:       map[string]any{openai_compat.ExtraKeyResponsesSupported: false},
			}}
			upstream := &httpUpstreamRecorder{resp: newJSONResponse(http.StatusOK, tt.stream)}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
			require.Error(t, svc.TestIntelligence(c, 32, tt.model, "pelican"))
			require.Len(t, upstream.requests, 1)
			_, errMsg := parseTestSSEOutput(out.Body.String())
			require.Contains(t, errMsg, "before completing the text challenge")
			require.NotContains(t, out.Body.String(), `"type":"test_complete"`)
		})
	}
}
