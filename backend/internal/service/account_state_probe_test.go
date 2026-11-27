//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAccountStateProbeUsesOneToolTurn(t *testing.T) {
	firstOutput := `[{"type":"function_call","name":"check_ready","arguments":"{}","call_id":"call_abc"}]`
	lastOutput := `[{"type":"message","content":[{"type":"output_text","text":"OK"}]}]`
	for _, tc := range []struct {
		name, initial, further, firstOutput, finalOutput, signal string
		count                                                    int
	}{
		{"continued", "example-initial-state", "", firstOutput, lastOutput, "stable", 2},
		{"unchanged", "example-initial-state", "example-initial-state", firstOutput, lastOutput, "stable", 2},
		{"reissued", "example-initial-state", "example-new-state", firstOutput, lastOutput, "reissued", 2},
		{"no initial state", "", "", firstOutput, lastOutput, "inconclusive", 1},
		{"unexpected tool", "example-initial-state", "", `[{"type":"function_call","name":"unexpected","arguments":"{}","call_id":"call_xyz"}]`, lastOutput, "inconclusive", 1},
		{"incomplete continuation", "example-initial-state", "example-new-state", firstOutput, "[]", "inconclusive", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			makeResponse := func(state, output string) *http.Response {
				resp := newJSONResponse(200, "data: "+`{"type":"response.completed","response":{"model":"gpt-test","status":"completed","output":`+output+"}}\n\n")
				resp.Header.Set(openAICodexTurnStateHeader, state)
				return resp
			}
			upstream := &httpUpstreamRecorder{responses: []*http.Response{makeResponse(tc.initial, tc.firstOutput), makeResponse(tc.further, tc.finalOutput)}}
			repo := &numericProbeTestRepo{account: &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: map[string]any{"access_token": "mock-access-credential"}}}
			svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream}
			result, err := svc.RunAccountStateProbe(context.Background(), 42, "gpt-test")
			require.NoError(t, err)
			require.Equal(t, tc.signal, result.Signal)
			require.Len(t, upstream.requests, tc.count)
			require.Equal(t, []int64{42}, repo.lookups)
			require.Empty(t, upstream.requests[0].Header.Get(openAICodexTurnStateHeader))
			if tc.count == 2 {
				require.Equal(t, upstream.requests[0].Header.Get("session_id"), upstream.requests[1].Header.Get("session_id"))
				require.NotEmpty(t, upstream.requests[1].Header.Get("session_id"))
				require.Equal(t, tc.initial, upstream.requests[1].Header.Get(openAICodexTurnStateHeader))
				require.Equal(t, "call_abc", gjson.GetBytes(upstream.bodies[1], "input.2.call_id").String())
				require.Equal(t, "function_call_output", gjson.GetBytes(upstream.bodies[1], "input.2.type").String())
				require.Equal(t, "none", gjson.GetBytes(upstream.bodies[1], "tool_choice").String())
			}
			encoded, err := json.Marshal(result)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), "example-initial-state")
			require.NotContains(t, string(encoded), "example-new-state")
			require.NotContains(t, string(encoded), "mock-access-credential")
		})
	}
}
