package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type groupFallbackAttemptKey struct{}

// fallbackAttemptWriter serializes the deadline/first-write race. Once a write
// wins, the timer is disarmed. Once timeout wins, late writes are discarded until
// Forward has unwound; no second goroutine ever uses gin.Context.
type fallbackAttemptWriter struct {
	gin.ResponseWriter
	mu        sync.Mutex
	timer     *time.Timer
	cancel    context.CancelFunc
	committed bool
	timedOut  bool
}

func (w *fallbackAttemptWriter) commit() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timedOut {
		return false
	}
	w.committed = true
	if w.timer != nil {
		w.timer.Stop()
	}
	return true
}
func (w *fallbackAttemptWriter) Write(p []byte) (int, error) {
	if !w.commit() {
		return 0, context.DeadlineExceeded
	}
	return w.ResponseWriter.Write(p)
}
func (w *fallbackAttemptWriter) WriteString(s string) (int, error) {
	if !w.commit() {
		return 0, context.DeadlineExceeded
	}
	return w.ResponseWriter.WriteString(s)
}
func (w *fallbackAttemptWriter) WriteHeader(code int) {
	// Gin's WriteHeader only stages a status. Do not treat it as emitted output.
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.timedOut {
		w.ResponseWriter.WriteHeader(code)
	}
}
func (w *fallbackAttemptWriter) WriteHeaderNow() {
	if w.commit() {
		w.ResponseWriter.WriteHeaderNow()
	}
}
func (w *fallbackAttemptWriter) Flush() {
	if w.commit() {
		w.ResponseWriter.Flush()
	}
}
func (w *fallbackAttemptWriter) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(struct{ io.Writer }{w}, r)
}

// beginGroupFallbackAttempt never runs Forward concurrently. Only the attempt is
// canceled on timeout; c.Request retains the client's original context for the
// next account, billing, and client-disconnect checks.
func beginGroupFallbackAttempt(ctx context.Context, c *gin.Context, account *Account) (context.Context, func(error) error) {
	state := groupFallbackStateFromContext(ctx)
	if state == nil || !state.config.Enabled || account == nil || c == nil || ctx.Value(groupFallbackAttemptKey{}) != nil {
		return ctx, func(err error) error { return err }
	}
	fallback := account.ID == state.config.AccountID
	if fallback {
		state.exhausted = true
	}
	parent := ctx
	attemptCtx, cancel := context.WithCancel(ctx)
	timeoutCtx, timeoutCancel := context.WithCancel(context.Background())
	attemptCtx = context.WithValue(attemptCtx, groupFallbackAttemptKey{}, timeoutCtx)
	original := c.Writer
	headers := original.Header().Clone()
	writer := &fallbackAttemptWriter{ResponseWriter: original, cancel: cancel, committed: original.Written()}
	c.Writer = writer
	// Both attempts are bounded when configured, but fallback cannot recurse.
	if state.config.TimeoutSeconds > 0 && !writer.committed {
		writer.timer = time.AfterFunc(time.Duration(state.config.TimeoutSeconds)*time.Second, func() {
			writer.mu.Lock()
			defer writer.mu.Unlock()
			if !writer.committed {
				writer.timedOut = true
				timeoutCancel()
				cancel()
			}
		})
	}
	return attemptCtx, func(err error) error {
		writer.mu.Lock()
		if writer.timer != nil {
			writer.timer.Stop()
		}
		timedOut, committed := writer.timedOut, writer.committed
		writer.mu.Unlock()
		timeoutCancel()
		cancel()
		c.Writer = original
		if parent.Err() != nil {
			return err
		}
		if timedOut {
			for key := range original.Header() {
				original.Header().Del(key)
			}
			for key, values := range headers {
				original.Header()[key] = values
			}
			original.WriteHeader(http.StatusOK)
			err = &UpstreamFailoverError{StatusCode: http.StatusGatewayTimeout,
				ResponseBody: []byte(`{"error":{"type":"group_fallback_timeout","message":"Upstream did not respond before the group timeout"}}`)}
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{Platform: account.Platform, AccountID: account.ID, AccountName: account.Name,
				UpstreamStatusCode: http.StatusGatewayTimeout, Kind: "group_fallback_timeout", Message: "Group fallback attempt deadline exceeded before downstream output"})
		}
		var failover *UpstreamFailoverError
		if !errors.As(err, &failover) {
			return err
		}
		copyErr := *failover
		// Even a nonsemantic write is a conservative replay boundary for this feature.
		// Existing protocol-specific failover behavior remains unchanged when disabled.
		if committed || fallback {
			copyErr.NextAccountAction = NextAccountStop
			copyErr.RetryableOnSameAccount = false
			if committed {
				slog.WarnContext(parent, "group_fallback_replay_blocked", "account_id", account.ID, "reason", "downstream_output_committed")
			}
			return &copyErr
		}
		if copyErr.ShouldRetryNextAccount() {
			for key := range original.Header() {
				original.Header().Del(key)
			}
			for key, values := range headers {
				original.Header()[key] = values
			}
			original.WriteHeader(http.StatusOK)
			state.active = true
			copyErr.RetryableOnSameAccount = false
			copyErr.SameAccountRetryDeadline = time.Time{}
			slog.WarnContext(parent, "group_fallback_activated", "group_id", state.groupID, "account_id", account.ID, "fallback_account_id", state.config.AccountID, "timeout", timedOut)
		}
		return &copyErr
	}
}
