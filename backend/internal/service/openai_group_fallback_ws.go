package service

import (
	"context"
	"errors"

	"github.com/gin-gonic/gin"
)

// HTTP-over-WebSocket attempts have their own cancellation scope. Only the
// original HTTP request identifies a disconnected client; an attempt deadline
// must never become an instruction to detach and keep reading the old upstream.
func openAIWSClientRequestCanceled(ctx context.Context, c *gin.Context) bool {
	if ctx != nil && ctx.Value(groupFallbackAttemptKey{}) != nil && c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	return ctx != nil && errors.Is(ctx.Err(), context.Canceled)
}

func groupFallbackAttemptTimedOut(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	timeoutCtx, _ := ctx.Value(groupFallbackAttemptKey{}).(context.Context)
	return timeoutCtx != nil && timeoutCtx.Err() != nil
}
