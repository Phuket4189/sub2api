package handler

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestRequestParseDiagnosticsContainNoPrompt(t *testing.T) {
	for _, err := range []error{nil, errors.New("PRIVATE_ERROR_TEXT"), &json.UnmarshalTypeError{Value: "PRIVATE_VALUE", Field: "PRIVATE_FIELD", Offset: 9}} {
		core, logs := observer.New(zapcore.WarnLevel)
		logRequestBodyParseFailure(zap.New(core), []byte(`{"input":"PRIVATE_PROMPT","password":"PRIVATE_KEY"`), err)
		if logs.Len() != 1 {
			t.Fatal("expected one diagnostic")
		}
		fields := logs.All()[0].ContextMap()
		raw, _ := json.Marshal(fields)
		if strings.Contains(string(raw), "PRIVATE_") || fields["body_head"] != nil || fields["body_tail"] != nil {
			t.Fatal(string(raw))
		}
		if fields["error_category"] == nil || fields["body_len"] == nil {
			t.Fatal(fields)
		}
	}
}
