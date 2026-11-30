package handler

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"go.uber.org/zap"
)

// Parsing diagnostics contain structural metadata only. Syntax error strings,
// input snippets and type-error field/value names can echo private prompt text.
func logRequestBodyParseFailure(reqLog *zap.Logger, body []byte, err error) {
	if reqLog == nil {
		return
	}
	if err == nil {
		err = service.DescribeInvalidJSON(body)
	}
	category := "invalid_json"
	var offset int64
	var syntax *json.SyntaxError
	var typeError *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		category = "json_syntax_error"
		offset = syntax.Offset
	case errors.As(err, &typeError):
		category = "json_type_error"
		offset = typeError.Offset
	case errors.Is(err, io.ErrUnexpectedEOF):
		category = "unexpected_eof"
	}
	reqLog.Warn("parse request body failed", zap.String("error_category", category), zap.Int64("error_offset", offset), zap.Int("body_len", len(body)))
}
