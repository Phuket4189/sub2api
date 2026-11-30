package service

import (
	"context"
	"github.com/Wei-Shaw/sub2api/internal/pkg/inframetrics"
	openaiwsv2 "github.com/Wei-Shaw/sub2api/internal/service/openai_ws_v2"
	coderws "github.com/coder/websocket"
	"github.com/tidwall/gjson"
	"sync"
)

// Observes each response turn, not the lifetime of an idle WebSocket connection.
type infraFrameConn struct {
	inner    openaiwsv2.FrameConn
	mu       sync.Mutex
	permit   *inframetrics.Permit
	model    string
	meter    *inframetrics.Meter
	platform string
}

func (c *infraFrameConn) finish(status int) {
	c.mu.Lock()
	p := c.permit
	c.permit = nil
	c.mu.Unlock()
	p.Finish(status)
}
func (c *infraFrameConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	k, b, e := c.inner.ReadFrame(ctx)
	if name := gjson.GetBytes(b, "response.model").String(); name != "" {
		c.mu.Lock()
		p := c.permit
		c.mu.Unlock()
		p.SetModel(name)
	}
	if e != nil {
		c.finish(0)
	} else if status, done := accountTrafficEventStatus(b); done {
		c.finish(status)
	}
	return k, b, e
}
func (c *infraFrameConn) WriteFrame(ctx context.Context, k coderws.MessageType, b []byte) error {
	kind := gjson.GetBytes(b, "type").String()
	c.mu.Lock()
	if model := gjson.GetBytes(b, "model").String(); model != "" {
		c.model = model
	}
	if kind == "session.update" {
		if model := gjson.GetBytes(b, "session.model").String(); model != "" {
			c.model = model
		}
	}
	if kind == "response.create" && c.permit == nil {
		meter := c.meter
		if meter == nil {
			meter = inframetrics.Default
		}
		c.permit = meter.Begin(c.model, "text", "request", c.platform)
	}
	c.mu.Unlock()
	e := c.inner.WriteFrame(ctx, k, b)
	if e != nil {
		c.finish(0)
	}
	return e
}
func (c *infraFrameConn) Close() error { c.finish(0); return c.inner.Close() }
