package service

import (
	"context"
	"github.com/gin-gonic/gin"
)

func (s *AntigravityGatewayService) forwardAntigravityCompat(ctx context.Context, c *gin.Context, a *Account, request antigravityCompatRequest) (result *ForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardCompatGroupFallbackInner(ctx, c, a, request)
}
func (s *GeminiMessagesCompatService) ForwardNative(ctx context.Context, c *gin.Context, a *Account, model, action string, stream bool, body []byte) (result *ForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardNativeGroupFallbackInner(ctx, c, a, model, action, stream, body)
}
func (s *AntigravityGatewayService) ForwardGemini(ctx context.Context, c *gin.Context, a *Account, model, action string, stream bool, body []byte, sticky bool, options ...ForwardGeminiOption) (result *ForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardGeminiGroupFallbackInner(ctx, c, a, model, action, stream, body, sticky, options...)
}

func (s *GatewayService) Forward(ctx context.Context, c *gin.Context, a *Account, p *ParsedRequest) (result *ForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardGroupFallbackInner(ctx, c, a, p)
}
func (s *OpenAIGatewayService) Forward(ctx context.Context, c *gin.Context, a *Account, body []byte) (result *OpenAIForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardGroupFallbackInner(ctx, c, a, body)
}
func (s *AntigravityGatewayService) Forward(ctx context.Context, c *gin.Context, a *Account, body []byte, sticky bool) (result *ForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardGroupFallbackInner(ctx, c, a, body, sticky)
}
func (s *GeminiMessagesCompatService) Forward(ctx context.Context, c *gin.Context, a *Account, body []byte) (result *ForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardGroupFallbackInner(ctx, c, a, body)
}
func (s *OpenAIGatewayService) ForwardAsAnthropic(ctx context.Context, c *gin.Context, a *Account, body []byte, cacheKey, model string) (result *OpenAIForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardAnthropicGroupFallbackInner(ctx, c, a, body, cacheKey, model)
}
func (s *GatewayService) ForwardAsChatCompletions(ctx context.Context, c *gin.Context, a *Account, body []byte, p *ParsedRequest) (result *ForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardChatGroupFallbackInner(ctx, c, a, body, p)
}
func (s *GatewayService) ForwardAsResponses(ctx context.Context, c *gin.Context, a *Account, body []byte, p *ParsedRequest) (result *ForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardResponsesGroupFallbackInner(ctx, c, a, body, p)
}
func (s *GeminiMessagesCompatService) ForwardAsChatCompletions(ctx context.Context, c *gin.Context, a *Account, body []byte) (result *ForwardResult, err error) {
	ctx, finish := beginGroupFallbackAttempt(ctx, c, a)
	defer func() { err = finish(err) }()
	return s.forwardChatGroupFallbackInner(ctx, c, a, body)
}
