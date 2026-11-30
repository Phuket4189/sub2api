package native_modeltrace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Host is a local application interface. There is no plugin process or RPC.
type Host interface {
	KVGet(context.Context, *KVGetRequest) (*KVGetResponse, error)
	KVSet(context.Context, *KVSetRequest) (*KVSetResponse, error)
	ProbeAccount(context.Context, *ProbeAccountRequest) (*ProbeAccountResponse, error)
	PauseAccount(context.Context, *PauseAccountRequest) (*PauseAccountResponse, error)
}
type KVGetRequest struct{ Namespace, Key string }
type KVGetResponse struct {
	Found bool
	Value []byte
}
type KVSetRequest struct {
	Namespace, Key string
	Value          []byte
}
type KVSetResponse struct{}
type ProbeAccountRequest struct {
	AccountId                        int64
	Model, Prompt, RunId, ConfigHash string
}
type ProbeAccountResponse struct {
	Text, Error, ObservedModel, UpstreamModel, Transport string
	Complete                                             bool
}
type PauseAccountRequest struct {
	AccountId                 int64
	RunId, Reason, ConfigHash string
}
type PauseAccountResponse struct{ Paused bool }
type HealthRequest struct{}
type HealthResponse struct {
	Healthy    bool   `json:"healthy"`
	Message    string `json:"message"`
	StatusJson string `json:"status_json"`
}
type ValidateConfigRequest struct{ ConfigJson []byte }

func (r *ValidateConfigRequest) GetConfigJson() []byte {
	if r == nil {
		return nil
	}
	return r.ConfigJson
}

type ValidateConfigResponse struct {
	Valid                bool
	Message              string
	NormalizedConfigJson []byte
}
type ApplyConfigRequest = ValidateConfigRequest
type ApplyConfigResponse struct {
	Applied bool
	Message string
}
type TestConfigRequest = ValidateConfigRequest
type TestConfigResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

func ConfigHash(c Config) string {
	b, _ := json.Marshal(c)
	if normalized, err := Parse(b); err == nil {
		b, _ = json.Marshal(normalized)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
