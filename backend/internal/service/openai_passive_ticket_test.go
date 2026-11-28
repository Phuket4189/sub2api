//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type passiveTicketRecorderStub struct {
	AccountRepository
	outcomes []TicketHealthOutcome
}

func (r *passiveTicketRecorderStub) RecordTicketObservation(_ context.Context, _ int64, _ time.Time, v TicketHealthOutcome) error {
	r.outcomes = append(r.outcomes, v)
	return nil
}

const ticketUserInput = `{"type":"message","role":"user","content":[{"type":"input_text","text":"test"}]}`

func ticketOutput(call string) string {
	return fmt.Sprintf(`{"type":"function_call","call_id":%q,"name":"mock","arguments":"{}"},{"type":"function_call_output","call_id":%q,"output":"result"}`, "fc_"+call, "fc_"+call)
}
func ticketRequest(stream bool, input string) []byte {
	return []byte(fmt.Sprintf(`{"model":"gpt-5.5","instructions":"test","prompt_cache_key":"session","stream":%t,"input":[%s]}`, stream, input))
}
func ticketResponse(ticket string, inner string, stream bool) *http.Response {
	h := make(http.Header)
	if ticket != "" {
		h.Set(openAICodexTurnStateHeader, ticket)
	}
	h.Set("Content-Type", "application/json")
	if stream {
		h.Set("Content-Type", "text/event-stream")
		inner = codexCompletedSSE(inner)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(strings.NewReader(inner))}
}
func ticketCompleted(id, call string) string {
	return fmt.Sprintf(`{"id":%q,"object":"response","status":"completed","output":[{"type":"function_call","name":"mock","arguments":"{}","call_id":%q}],"usage":{"input_tokens":1,"output_tokens":1}}`, id, "fc_"+call)
}

func TestPassiveTicketForward(t *testing.T) {
	for _, pass := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("passthrough=%t/stream=%t", pass, stream), func(t *testing.T) {
				s := newAstraOAuthSetup(t, pass)
				r := &passiveTicketRecorderStub{}
				s.svc.accountRepo = r
				send := func(key int64, session, echo, input string, resp *http.Response) TicketHealthOutcome {
					t.Helper()
					c, _ := newTurnStateTestContext(t, key, session)
					c.Request.Header.Set("User-Agent", "codex_cli_rs/0.144.1")
					if echo != "" {
						c.Request.Header.Set(openAICodexTurnStateHeader, echo)
					}
					s.upstream.resp = resp
					before := len(s.upstream.requests)
					_, _ = s.svc.Forward(context.Background(), c, s.account, ticketRequest(stream, input))
					require.Len(t, s.upstream.requests, before+1)
					require.Len(t, r.outcomes, before+1)
					return r.outcomes[len(r.outcomes)-1]
				}
				ok := func(ticket, id, call string) *http.Response {
					return ticketResponse(ticket, ticketCompleted(id, call), true)
				}
				seed := func() {
					t.Helper()
					require.Equal(t, TicketHealthIssued, send(7, "session", "", ticketUserInput, ok("minted", "resp_1", "call_a")))
				}
				seed()
				require.Equal(t, TicketHealthStable, send(7, "session", "minted", ticketOutput("call_a"), ok("", "resp_2", "call_b")))
				require.Equal(t, TicketHealthAnomaly, send(7, "session", "minted", ticketOutput("call_b"), ok("new", "resp_3", "call_c")))
				require.Equal(t, TicketHealthUnknown, send(7, "session", "minted", ticketOutput("call_b"), ok("duplicate", "resp_4", "call_d")))
				for _, tc := range []struct {
					name                 string
					key                  int64
					session, echo, input string
				}{
					{"wrong tenant", 9, "session", "minted", ticketOutput("call_a")}, {"wrong session", 7, "other", "minted", ticketOutput("call_a")},
					{"invented ticket", 7, "session", "invented", ticketOutput("call_a")}, {"invented call", 7, "session", "minted", ticketOutput("invented")},
					{"new user turn", 7, "session", "minted", ticketOutput("call_a") + "," + ticketUserInput},
					{"known call after new user", 7, "session", "minted", strings.Replace(ticketUserInput, "test", "new task", 1) + "," + ticketOutput("call_a")},
					{"duplicate tool outputs", 7, "session", "minted", ticketOutput("call_a") + "," + ticketOutput("call_a")},
				} {
					seed()
					require.Equal(t, TicketHealthUnknown, send(tc.key, tc.session, tc.echo, tc.input, ok("different", "resp_5", "call_e")), tc.name)
				}
				seed()
				s.account.Extra["openai_passthrough"] = !pass
				require.Equal(t, TicketHealthUnknown, send(7, "session", "minted", ticketOutput("call_a"), ok("new", "resp_mode", "call_mode")))
				s.account.Extra["openai_passthrough"] = pass
				seed()
				s.account.ID++
				require.Equal(t, TicketHealthUnknown, send(7, "session", "minted", ticketOutput("call_a"), ok("new", "resp_other", "call_other")))
				s.account.ID--
				seed()
				duplicate := strings.Replace(ticketCompleted("resp_dup", "a"), `"output":[`, `"output":[{"type":"function_call","name":"mock","arguments":"{}","call_id":"fc_a"},`, 1)
				require.Equal(t, TicketHealthUnknown, send(7, "session", "minted", ticketOutput("call_a"), ticketResponse("new", duplicate, true)))
				for _, status := range []int{401, 403, 429, 503} {
					seed()
					fail := newOpenAIRejectedFieldTestResponse(status, `{"error":{"code":"upstream_error","message":"fixture error"}}`)
					fail.Header.Set(openAICodexTurnStateHeader, "new")
					require.Equal(t, TicketHealthUnknown, send(7, "session", "minted", ticketOutput("call_a"), fail))
				}
				seed()
				s.upstream.err = io.ErrUnexpectedEOF
				require.Equal(t, TicketHealthUnknown, send(7, "session", "minted", ticketOutput("call_a"), nil))
				s.upstream.err = nil
				seed()
				fail := ok("new", "resp_6", "call_e")
				fail.Body = io.NopCloser(strings.NewReader("data: [DONE]\n\n"))
				require.Equal(t, TicketHealthUnknown, send(7, "session", "minted", ticketOutput("call_a"), fail))
				seed()
				fail = ok("new", "resp_6", "call_e")
				fail.Body = io.NopCloser(strings.NewReader(`data: {"type":"response.created"}` + "\n\n"))
				require.Equal(t, TicketHealthUnknown, send(7, "session", "minted", ticketOutput("call_a"), fail))
				if !stream {
					seed()
					require.Equal(t, TicketHealthStable, send(7, "session", "minted", ticketOutput("call_a"), ticketResponse("minted", ticketCompleted("resp_json", "call_json"), false)))
				}
			})
		}
	}
}

func TestPassiveTicketForwardRetryCountsOnce(t *testing.T) {
	for _, pass := range []bool{false, true} {
		s := newAstraOAuthSetup(t, pass)
		r := &passiveTicketRecorderStub{}
		s.svc.accountRepo = r
		c, _ := newTurnStateTestContext(t, 7, "session")
		c.Request.Header.Set("User-Agent", "codex_cli_rs/0.144.1")
		s.upstream.responses = []*http.Response{
			newOpenAIRejectedFieldTestResponse(400, `{"error":{"code":"unknown_parameter","message":"Unknown parameter: 'input[0].status'.","param":"input[0].status"}}`),
			ticketResponse("mint", ticketCompleted("resp_retry", "call_retry"), true),
		}
		body := ticketRequest(true, `{"type":"message","role":"user","status":"completed","content":"hello"}`)
		_, err := s.svc.Forward(context.Background(), c, s.account, body)
		require.NoError(t, err)
		require.Len(t, s.upstream.requests, 2)
		require.Equal(t, []TicketHealthOutcome{TicketHealthUnknown}, r.outcomes)
	}
}
