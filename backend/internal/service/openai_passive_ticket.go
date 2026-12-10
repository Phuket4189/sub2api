package service

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const passiveTicketKey = "openai.passive-ticket.v1"

type ticketDigest = [sha256.Size]byte
type ticketProof struct {
	scope, ticket, responseID, userHistory ticketDigest
	calls                                  [8]ticketDigest
	expires                                time.Time
	generation                             uint64
}

// Direct-mapped cache: an eviction or another in-flight request discards proof,
// never authorizes a decision. Only fixed-size digests survive the request.
type passiveTicketCache struct {
	mu       sync.Mutex
	slots    map[uint16]ticketProof
	sequence uint64
}

type passiveTicketObservation struct {
	cache                                                   *passiveTicketCache
	recorder                                                TicketHealthRecorder
	account                                                 int64
	start                                                   time.Time
	slot                                                    uint16
	generation                                              uint64
	scope, sent                                             ticketDigest
	proof                                                   ticketProof
	attempts                                                int
	first, trusted, invalid, completed, boundary, delivered bool
	returned                                                ticketDigest
	passthrough                                             bool
}

func (s *OpenAIGatewayService) beginPassiveTicket(c *gin.Context, a *Account, started time.Time, passthrough bool) *passiveTicketObservation {
	recorder, ok := s.accountRepo.(TicketHealthRecorder)
	if !ok || !SupportsPassiveTicketHealth(a) || c == nil || c.Request == nil || isOpenAICompatMessagesBridgeContext(c) {
		return nil
	}
	path := strings.TrimRight(c.Request.URL.Path, "/")
	if c.Request.Method != http.MethodPost || (path != "/v1/responses" && path != "/responses") {
		return nil
	}
	if _, already := c.Get(passiveTicketKey); already {
		return nil
	} // Failover shares the inbound Gin context.
	o := &passiveTicketObservation{cache: &s.passiveTicketProofs, recorder: recorder, account: a.ID, start: started, passthrough: passthrough}
	c.Set(passiveTicketKey, o)
	return o
}

func passiveTicketFrom(c *gin.Context) *passiveTicketObservation {
	if c == nil {
		return nil
	}
	v, _ := c.Get(passiveTicketKey)
	o, _ := v.(*passiveTicketObservation)
	return o
}

func ticketHeaderDigest(h http.Header) (ticketDigest, bool) {
	v := h.Values(openAICodexTurnStateHeader)
	if len(v) == 0 {
		return ticketDigest{}, true
	}
	if len(v) != 1 || len(v[0]) == 0 || len(v[0]) > 32768 || strings.TrimSpace(v[0]) != v[0] || strings.Contains(v[0], ",") {
		return ticketDigest{}, false
	}
	return sha256.Sum256([]byte(v[0])), true
}

func ticketID(raw gjson.Result) ticketDigest {
	if raw.Type != gjson.String || len(raw.Str) == 0 || len(raw.Str) > 512 {
		return ticketDigest{}
	}
	return sha256.Sum256([]byte(raw.Str))
}

func (o *passiveTicketObservation) outgoing(c *gin.Context, req *http.Request, body []byte) {
	if o == nil {
		return
	}
	o.attempts++
	if o.attempts != 1 {
		o.invalid = true
		return
	}
	clientSession, upstreamSession := extractClientSessionID(c.Request.Header), extractClientSessionID(req.Header)
	keyID := getAPIKeyIDFromContext(c)
	if keyID <= 0 || clientSession == "" || upstreamSession == "" || req.URL.String() != chatgptCodexURL {
		o.invalid = true
		return
	}
	fields := []string{strconv.FormatInt(o.account, 10), strconv.FormatBool(o.passthrough), strconv.FormatInt(keyID, 10), clientSession, upstreamSession, req.Header.Get("session_id"),
		req.Header.Get("conversation_id"), req.Header.Get("chatgpt-account-id"), gjson.GetBytes(body, "model").String()}
	for _, f := range fields {
		if len(f) > 512 || strings.ContainsRune(f, 0) {
			o.invalid = true
			return
		}
	}
	o.scope = sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	// Route changes invalidate the old account/mode's proof for this tenant/session.
	partition := sha256.Sum256([]byte(openAICodexTurnStateSeed(c)))
	o.slot = binary.BigEndian.Uint16(partition[:2]) % 4096
	cache := o.cache
	cache.mu.Lock()
	if cache.slots == nil {
		cache.slots = make(map[uint16]ticketProof)
	}
	prior := cache.slots[o.slot]
	cache.sequence++
	o.generation = cache.sequence
	cache.slots[o.slot] = ticketProof{scope: o.scope, generation: o.generation}
	cache.mu.Unlock()
	client, clientOK := ticketHeaderDigest(c.Request.Header)
	sent, sentOK := ticketHeaderDigest(req.Header)
	if !clientOK || !sentOK || client != sent {
		o.invalid = true
		return
	}
	o.sent = sent
	previous := gjson.GetBytes(body, "previous_response_id")
	input := gjson.GetBytes(body, "input")
	lastUser := input.Type == gjson.String && input.Str != ""
	var users ticketDigest
	if lastUser {
		users = sha256.Sum256([]byte(input.Str))
	}
	var consumed uint8
	var trailing, matched int
	input.ForEach(func(_, item gjson.Result) bool {
		if input.Type == gjson.String {
			return false
		}
		if item.Get("role").String() == "user" {
			// A repeated call ID after a new user message is not continuation of the old turn.
			// Keep only a chain digest; no prompt text leaves request-local memory.
			h := sha256.New()
			h.Write(users[:])
			h.Write([]byte(item.Get("content").Raw))
			copy(users[:], h.Sum(nil))
		}
		if item.Get("type").String() != "function_call_output" {
			trailing, matched = 0, 0
			lastUser = item.Get("role").String() == "user"
			return true
		}
		lastUser = false
		trailing++
		if id := ticketID(item.Get("call_id")); id != (ticketDigest{}) {
			for i, call := range prior.calls {
				if call == id {
					if consumed&(1<<i) != 0 {
						o.invalid = true
						return false
					}
					consumed |= 1 << i
					matched++
					break
				}
			}
		}
		return true
	})
	o.first = sent == (ticketDigest{}) && !previous.Exists() && lastUser
	o.trusted = prior.scope == o.scope && sent != (ticketDigest{}) && prior.ticket == sent && o.start.Before(prior.expires) && trailing > 0 && matched == trailing && (!previous.Exists() || ticketID(previous) == prior.responseID) && (users == (ticketDigest{}) || users == prior.userHistory)
	o.proof.userHistory = users
	if o.trusted && users == (ticketDigest{}) {
		o.proof.userHistory = prior.userHistory
	}
}

func (o *passiveTicketObservation) terminal(obj gjson.Result) {
	// A status field or [DONE] alone does not establish a complete response.
	if obj.Get("status").String() != "completed" || obj.Get("error").Type != gjson.Null || obj.Get("incomplete_details").Type != gjson.Null || !obj.Get("output").IsArray() || (!obj.Get("output.0").Exists() && obj.Get("usage.output_tokens").Int() <= 0) {
		o.invalid = true
		return
	}
	o.proof.responseID = ticketID(obj.Get("id"))
	if o.proof.responseID == (ticketDigest{}) {
		o.invalid = true
		return
	}
	o.completed = true
	i := 0
	obj.Get("output").ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() == "function_call" {
			if id := ticketID(item.Get("call_id")); id != (ticketDigest{}) {
				for _, known := range o.proof.calls[:i] {
					if known == id {
						o.invalid = true
						return false
					}
				}
				if i == len(o.proof.calls) {
					o.invalid = true
					return false
				}
				o.proof.calls[i] = id
				i++
			}
		}
		return true
	})
}

func (o *passiveTicketObservation) event(payload []byte, typ string) {
	if o == nil || o.invalid {
		return
	}
	switch typ {
	case "response.completed", "response.done":
		if o.completed || !gjson.ValidBytes(payload) {
			o.invalid = true
			return
		}
		o.terminal(gjson.GetBytes(payload, "response"))
	case "error", "response.failed", "response.incomplete", "response.canceled", "response.cancelled":
		o.invalid = true
	}
}

func (o *passiveTicketObservation) buffered(body []byte, sse bool) {
	if o == nil || o.invalid {
		return
	}
	if sse {
		// Only dispatched (blank-line terminated) frames are evidence; trailing
		// truncated data remains unknown even when compatibility conversion succeeds.
		text := strings.ReplaceAll(string(body), "\r\n", "\n")
		last := strings.LastIndex(text, "\n\n")
		if last < 0 || strings.TrimSpace(text[last+2:]) != "" {
			o.invalid = true
			return
		}
		forEachOpenAISSEFrame(text, func(typ string, payload []byte) { o.event(payload, typ) })
	} else if gjson.ValidBytes(body) {
		o.terminal(gjson.ParseBytes(body))
	}
	o.boundary = o.completed
}

func (o *passiveTicketObservation) accept(c *gin.Context, resp *http.Response) {
	if o == nil || resp.StatusCode != http.StatusOK || !c.Writer.Written() || c.Writer.Status() != http.StatusOK || len(c.Errors) > 0 {
		return
	}
	h, ok := ticketHeaderDigest(resp.Header)
	down, downOK := ticketHeaderDigest(c.Writer.Header())
	o.returned = h
	o.delivered = ok && downOK && h == down
}

func (o *passiveTicketObservation) finish(ctx context.Context, c *gin.Context) {
	if o == nil {
		return
	}
	c.Set(passiveTicketKey, nil) // Keep the handled marker; release per-attempt state.
	if o.attempts == 0 {
		return
	}
	out := TicketHealthUnknown
	if o.delivered && o.completed && o.boundary && !o.invalid && ctx.Err() == nil && c.Request.Context().Err() == nil {
		cache := o.cache
		cache.mu.Lock()
		if current := cache.slots[o.slot]; current.generation == o.generation && current.scope == o.scope {
			switch {
			case o.first && o.returned != (ticketDigest{}):
				out = TicketHealthIssued
			case o.trusted && (o.returned == (ticketDigest{}) || o.sent == o.returned):
				out = TicketHealthStable
			case o.trusted:
				out = TicketHealthAnomaly
			}
			if out != TicketHealthUnknown {
				o.proof.scope, o.proof.generation, o.proof.expires = o.scope, o.generation, time.Now().Add(30*time.Minute)
				o.proof.ticket = o.returned
				if o.proof.ticket == (ticketDigest{}) {
					o.proof.ticket = o.sent
				}
				cache.slots[o.slot] = o.proof
			}
		}
		cache.mu.Unlock()
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := o.recorder.RecordTicketObservation(wctx, o.account, o.start, out); err != nil {
		slog.Warn("ticket health observation write failed", "account_id", o.account)
	}
}
