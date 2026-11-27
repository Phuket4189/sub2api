//go:build unit

package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type numericProbeTestRepo struct {
	openAIAccountTestRepo
	account *Account
	lookups []int64
}

func (r *numericProbeTestRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.lookups = append(r.lookups, id)
	return r.account, nil
}

func TestNumericProbePromptBounds(t *testing.T) {
	// The pinned browser generator with randomIndex returning zero always
	// produces this sample (first shuffled phrase is index 1 in every list).
	prompt, err := numericProbePrompt(308, []int{1, 1, 1, 1, 1})
	require.NoError(t, err)
	require.Equal(t, "adfa9c2986a8e9cdd3c1f5c7426e2ab872f3a84e5dbbb8a272add54a6bd86efb", fmt.Sprintf("%x", sha256.Sum256([]byte(prompt))))
	for _, count := range []int{308, 342} {
		_, err := numericProbePrompt(count, []int{4, 4, 3, 3, 2})
		require.NoError(t, err)
	}
	for _, count := range []int{0, 307, 343} {
		_, err := numericProbePrompt(count, []int{0, 0, 0, 0, 0})
		require.Error(t, err)
	}
	for _, variant := range [][]int{nil, {0, 0, 0, 0}, {0, 0, 0, 0, 0, 0}, {0, 0, 0, 0, 3}, {-1, 0, 0, 0, 0}} {
		_, err := numericProbePrompt(308, variant)
		require.Error(t, err)
	}
}

func TestNumericProbeAccountBoundTransport(t *testing.T) {
	const responses = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"105\"}\n\ndata: {\"type\":\"response.completed\"}\n\n"
	const completions = "data: {\"choices\":[{\"delta\":{\"content\":\"105\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	const messages = "data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"105\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n"
	for _, tt := range []struct {
		name, platform, kind, stream, path string
		chat                               bool
	}{
		{"Responses API", PlatformOpenAI, AccountTypeAPIKey, responses, "input.0.content", false},
		{"OAuth", PlatformOpenAI, AccountTypeOAuth, responses, "input.0.content", false},
		{"Chat Completions", PlatformOpenAI, AccountTypeAPIKey, completions, "messages.0.content", true},
		{"Messages", PlatformAnthropic, AccountTypeAPIKey, messages, "messages.0.content", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, out := newTestContext()
			account := &Account{ID: 12, Platform: tt.platform, Type: tt.kind, Concurrency: 1,
				Credentials: map[string]any{"api_key": "test-key", "access_token": "test-token"},
				Extra:       map[string]any{openai_compat.ExtraKeyResponsesSupported: !tt.chat}}
			repo := &numericProbeTestRepo{account: account}
			resp := newJSONResponse(http.StatusOK, tt.stream)
			resp.Header.Set("x-codex-primary-used-percent", "88")
			upstream := &httpUpstreamRecorder{resp: resp}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
			variant := []int{1, 2, 3, 0, 1}
			prompt, err := numericProbePrompt(312, variant)
			require.NoError(t, err)
			require.NoError(t, svc.TestNumericProbe(c, 12, "gpt-5.4", 312, variant))
			require.Equal(t, []int64{12}, repo.lookups)
			require.Len(t, upstream.requests, 1)
			require.Nil(t, upstream.lastReq.GetBody)
			require.Equal(t, "gpt-5.4", gjson.GetBytes(upstream.lastBody, "model").String())
			require.Equal(t, prompt, gjson.GetBytes(upstream.lastBody, tt.path).String())
			require.Equal(t, "", gjson.GetBytes(upstream.lastBody, "instructions").String())
			require.False(t, gjson.GetBytes(upstream.lastBody, "system").Exists())
			require.Contains(t, out.Body.String(), `"text":"105"`)
			require.Contains(t, out.Body.String(), `"type":"test_complete"`)
			require.Empty(t, repo.updatedExtra)
		})
	}
}

func TestNumericProbeUpstreamFailureDoesNotRecover(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
		c, out := newTestContext()
		repo := &numericProbeTestRepo{account: &Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
			Credentials: map[string]any{"access_token": "test-token"}}}
		upstream := &httpUpstreamRecorder{resp: newJSONResponse(status, "private upstream detail")}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream}
		require.Error(t, svc.TestNumericProbe(c, 12, "gpt-5.4", 311, []int{0, 0, 0, 0, 0}))
		require.Len(t, upstream.requests, 1)
		require.Zero(t, repo.setErrorID)
		require.Zero(t, repo.rateLimitedID)
		require.NotContains(t, out.Body.String(), "private upstream detail")
	}
}

func TestNumericProbeRejectsTruncatedAnthropicStream(t *testing.T) {
	c, out := newTestContext()
	repo := &numericProbeTestRepo{account: &Account{ID: 12, Platform: PlatformAnthropic, Type: AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key"}}}
	upstream := &httpUpstreamRecorder{resp: newJSONResponse(http.StatusOK, "data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"1,2,3\"}}\n\n")}
	svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: &config.Config{}}
	require.ErrorContains(t, svc.TestNumericProbe(c, 12, "claude-sonnet-4-6", 310, []int{0, 0, 0, 0, 0}), "message_stop")
	require.NotContains(t, out.Body.String(), "test_complete")
}
