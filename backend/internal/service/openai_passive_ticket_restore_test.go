package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type restoredTicketRecorder struct {
	AccountRepository
	outcomes []TicketHealthOutcome
}

func (r *restoredTicketRecorder) RecordTicketObservation(_ context.Context, _ int64, _ time.Time, outcome TicketHealthOutcome) error {
	r.outcomes = append(r.outcomes, outcome)
	return nil
}

func TestRestoredPassiveTicketHealth(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			recorder := &restoredTicketRecorder{}
			svc := &OpenAIGatewayService{accountRepo: recorder}
			account := &Account{ID: 31, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
			observe := func(key int64, sent, returned, input, responseID, callID string, truncate, retry bool) TicketHealthOutcome {
				t.Helper()
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				c.Request.Header.Set("session-id", "health-fixture")
				c.Set("api_key", &APIKey{ID: key})
				if sent != "" {
					c.Request.Header.Set(openAICodexTurnStateHeader, sent)
				}
				upstream := httptest.NewRequest(http.MethodPost, chatgptCodexURL, nil)
				upstream.Header = c.Request.Header.Clone()
				body := []byte(`{"model":"gpt-6-astra","input":[` + input + `]}`)
				observation := svc.beginPassiveTicket(c, account, time.Now(), false)
				require.NotNil(t, observation)
				observation.outgoing(c, upstream, body)
				if retry {
					observation.outgoing(c, upstream, body)
				}
				terminal := fmt.Sprintf(`{"id":%q,"status":"completed","output":[{"type":"function_call","call_id":%q}]}`, responseID, callID)
				responseBody := terminal
				if stream {
					responseBody = `data: {"type":"response.completed","response":` + terminal + "}\n\n"
					if truncate {
						responseBody = strings.TrimSuffix(responseBody, "\n")
					}
				}
				observation.buffered([]byte(responseBody), stream)
				resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
				if returned != "" {
					resp.Header.Set(openAICodexTurnStateHeader, returned)
					c.Writer.Header().Set(openAICodexTurnStateHeader, returned)
				}
				_, err := c.Writer.Write([]byte(responseBody))
				require.NoError(t, err)
				observation.accept(c, resp)
				before := len(recorder.outcomes)
				observation.finish(context.Background(), c)
				require.Len(t, recorder.outcomes, before+1)
				return recorder.outcomes[before]
			}
			user := `{"role":"user","content":"hello"}`
			output := func(call string) string {
				return fmt.Sprintf(`{"type":"function_call_output","call_id":%q,"output":"done"}`, call)
			}
			require.Equal(t, TicketHealthIssued, observe(7, "", "ticket-a", user, "r1", "c1", false, false))
			require.Equal(t, TicketHealthStable, observe(7, "ticket-a", "", output("c1"), "r2", "c2", false, false))
			require.Equal(t, TicketHealthAnomaly, observe(7, "ticket-a", "ticket-b", output("c2"), "r3", "c3", false, false))
			require.Equal(t, TicketHealthUnknown, observe(8, "ticket-b", "ticket-c", output("c3"), "r4", "c4", false, false))
			require.Equal(t, TicketHealthUnknown, observe(7, "ticket-b", "ticket-c", output("invented"), "r5", "c5", false, false))
			require.Equal(t, TicketHealthUnknown, observe(7, "", "retry-ticket", user, "r6", "c6", false, true))
			if stream {
				require.Equal(t, TicketHealthUnknown, observe(7, "", "truncated", user, "r7", "c7", true, false))
			}
		})
	}
}

func TestRestoredTicketHealthEligibilityAndThreshold(t *testing.T) {
	require.False(t, SupportsPassiveTicketHealth(nil))
	require.False(t, SupportsPassiveTicketHealth(&Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}))
	require.True(t, SupportsPassiveTicketHealth(&Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}))
	for _, raw := range []string{"", "-1", "21", "1.5", " 3", "+3"} {
		_, err := ParseTicketHealthThreshold(raw)
		require.Error(t, err, raw)
	}
	for _, raw := range []string{"0", "3", "20"} {
		_, err := ParseTicketHealthThreshold(raw)
		require.NoError(t, err, raw)
	}
	health := EmptyAccountTicketHealth(time.Unix(36000, 0))
	require.Len(t, health.Buckets, 6)
	require.Equal(t, time.Unix(18000, 0).UTC(), health.Buckets[0].Start)
}
