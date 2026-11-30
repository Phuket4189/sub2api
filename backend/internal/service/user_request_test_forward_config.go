package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"
)

const (
	SettingKeyUserRequestTestForward = "user_request_test_forward_config"
	testForwardRaw                   = "raw_envelope"
	testForwardGuardrail             = "guardrail_openai"
	testForwardNormal                = "normal"
	testForwardNonCompliant          = "non_compliant"
)

var ErrTestForwardInput = errors.New("invalid test-forward input")

func invalidTestForward(message string) error {
	return fmt.Errorf("%w: %s", ErrTestForwardInput, message)
}

type TestForwardSwitches struct {
	AuditEnabled            bool `json:"audit_enabled"`
	GuardrailModelEnabled   bool `json:"guardrail_model_enabled"`
	BlockEnabled            bool `json:"block_enabled"`
	RetentionEnabled        bool `json:"retention_enabled"`
	RetainNormalEnabled     bool `json:"retain_normal_enabled"`
	NormalRetentionDays     *int `json:"normal_retention_days"`
	NormalRetentionInfinite bool `json:"normal_retention_infinite"`
}

func (p TestForwardSwitches) snapshot() TestForwardSwitches {
	if p.NormalRetentionDays != nil {
		p.NormalRetentionDays = new(*p.NormalRetentionDays)
	}
	return p
}
func (p TestForwardSwitches) retains(category string) bool {
	return p.RetentionEnabled && (category == testForwardNonCompliant || (category == testForwardNormal && p.RetainNormalEnabled))
}

// Source engines retain their own per-group and runtime rules. This describes
// the master gate, not a claim that every source engine ran on every request.
type TestForwardSourceStatus struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`
}

func (p TestForwardSwitches) sourceStatus() TestForwardSourceStatus {
	if !p.AuditEnabled {
		return TestForwardSourceStatus{Mode: "bypassed"}
	}
	return TestForwardSourceStatus{Enabled: true, Mode: "source_configured"}
}

type TestForwardOptions struct {
	TestForwardSwitches
	GuardrailBaseURL    string            `json:"guardrail_base_url"`
	GuardrailModel      string            `json:"guardrail_model"`
	GuardrailTimeoutMS  int               `json:"guardrail_timeout_ms"`
	GuardrailFailClosed bool              `json:"guardrail_fail_closed"`
	ForwardEnabled      bool              `json:"forward_enabled"`
	TargetURL           string            `json:"target_url"`
	TargetMode          string            `json:"target_mode"`
	TargetModel         string            `json:"target_model"`
	AuthHeaderName      string            `json:"auth_header_name"`
	ExtraHeaders        map[string]string `json:"extra_headers"`
	ForwardScope        string            `json:"forward_scope"`
	SampleRate          float64           `json:"sample_rate"`
	Protocols           []string          `json:"protocols"`
	TimeoutMS           int               `json:"timeout_ms"`
	MaxConcurrency      int               `json:"max_concurrency"`
	MaxBodyBytes        int               `json:"max_body_bytes"`
	LocalStorageDir     string            `json:"local_storage_dir"`
}
type testForwardConfig struct {
	TestForwardOptions
	AuthToken       string `json:"auth_token,omitempty"`
	GuardrailAPIKey string `json:"guardrail_api_key,omitempty"`
	dir             string
}
type TestForwardConfigView struct {
	TestForwardOptions
	HasAuthToken        bool                    `json:"has_auth_token"`
	HasGuardrailAPIKey  bool                    `json:"has_guardrail_api_key"`
	EffectiveStorageDir string                  `json:"effective_storage_dir"`
	SourceAuditStatus   TestForwardSourceStatus `json:"source_audit_status"`
}

func (cfg *testForwardConfig) view() TestForwardConfigView {
	options := cfg.TestForwardOptions
	options.TestForwardSwitches = options.TestForwardSwitches.snapshot()
	options.ExtraHeaders = maps.Clone(options.ExtraHeaders)
	options.Protocols = slices.Clone(options.Protocols)
	return TestForwardConfigView{TestForwardOptions: options, HasAuthToken: cfg.AuthToken != "", HasGuardrailAPIKey: cfg.GuardrailAPIKey != "", EffectiveStorageDir: cfg.dir, SourceAuditStatus: cfg.sourceStatus()}
}
func defaultTestForwardConfig() testForwardConfig {
	var days *int
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("SUB2API_TEST_FORWARD_NORMAL_RETENTION_DAYS"))); err == nil && n >= 1 && n <= 3650 {
		days = &n
	}
	return testForwardConfig{TestForwardOptions: TestForwardOptions{
		TestForwardSwitches: TestForwardSwitches{AuditEnabled: true, NormalRetentionDays: days, NormalRetentionInfinite: days == nil},
		GuardrailBaseURL:    "http://127.0.0.1:18080", GuardrailModel: "scheme1-guardrail", GuardrailTimeoutMS: 3000,
		TargetMode: testForwardRaw, TargetModel: "scheme1-guardrail", AuthHeaderName: "Authorization", ForwardScope: "all", SampleRate: 1,
		Protocols: []string{}, ExtraHeaders: map[string]string{}, TimeoutMS: 3000, MaxConcurrency: 8, MaxBodyBytes: 262144,
	}}
}
func testForwardTarget(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, invalidTestForward("target_url must be an absolute HTTP(S) URL without userinfo or fragment")
	}
	return u, nil
}
func validTestForwardHeader(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Host", "Content-Length", "Transfer-Encoding", "Connection", "Upgrade", "Trailer", "Proxy-Authorization", "Content-Type":
		return false
	}
	return httpguts.ValidHeaderFieldName(name)
}
func (cfg *testForwardConfig) validateGuardrail() error {
	u, err := testForwardTarget(strings.TrimSpace(cfg.GuardrailBaseURL))
	if err != nil || u.RawQuery != "" || u.ForceQuery {
		return invalidTestForward("guardrail_base_url must be an absolute HTTP(S) base URL without credentials, query or fragment")
	}
	u.Path = strings.TrimRight(strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1"), "/")
	u.RawPath = ""
	cfg.GuardrailBaseURL = u.String()
	if strings.TrimSpace(cfg.GuardrailModel) == "" {
		return invalidTestForward("guardrail_model must not be empty")
	}
	if cfg.GuardrailTimeoutMS < 200 || cfg.GuardrailTimeoutMS > 30000 {
		return invalidTestForward("guardrail_timeout_ms must be 200..30000")
	}
	if !httpguts.ValidHeaderFieldValue(cfg.GuardrailAPIKey) {
		return invalidTestForward("invalid guardrail_api_key header value")
	}
	return nil
}
func (cfg *testForwardConfig) validate() error {
	if err := cfg.validateGuardrail(); err != nil {
		return err
	}
	if cfg.ForwardEnabled || cfg.TargetURL != "" {
		if _, err := testForwardTarget(cfg.TargetURL); err != nil {
			return err
		}
	}
	if cfg.TargetMode != testForwardRaw && cfg.TargetMode != testForwardGuardrail {
		return invalidTestForward("unknown target_mode")
	}
	if cfg.TargetMode == testForwardGuardrail && strings.TrimSpace(cfg.TargetModel) == "" {
		return invalidTestForward("guardrail_openai requires target_model")
	}
	if cfg.ForwardScope != "all" && cfg.ForwardScope != "non_compliant_only" && cfg.ForwardScope != "normal_only" {
		return invalidTestForward("unknown forward_scope")
	}
	if cfg.SampleRate < 0 || cfg.SampleRate > 1 {
		return invalidTestForward("sample_rate must be 0..1")
	}
	if cfg.TimeoutMS < 200 || cfg.TimeoutMS > 30000 {
		return invalidTestForward("timeout_ms must be 200..30000")
	}
	if cfg.MaxConcurrency < 1 || cfg.MaxConcurrency > 64 {
		return invalidTestForward("max_concurrency must be 1..64")
	}
	if cfg.MaxBodyBytes < 1024 || cfg.MaxBodyBytes > 2097152 {
		return invalidTestForward("max_body_bytes must be 1024..2097152")
	}
	if !validTestForwardHeader(cfg.AuthHeaderName) || !httpguts.ValidHeaderFieldValue(cfg.AuthToken) {
		return invalidTestForward("invalid auth header")
	}
	seen := map[string]bool{http.CanonicalHeaderKey(cfg.AuthHeaderName): true}
	for k, v := range cfg.ExtraHeaders {
		name := http.CanonicalHeaderKey(k)
		if !validTestForwardHeader(k) || !httpguts.ValidHeaderFieldValue(v) || seen[name] {
			return invalidTestForward("invalid or conflicting extra header")
		}
		seen[name] = true
	}
	dir := cfg.LocalStorageDir
	if dir == "" {
		dir = os.Getenv("SUB2API_TEST_FORWARD_STORAGE_DIR")
	}
	if dir == "" {
		data := os.Getenv("DATA_DIR")
		if data == "" {
			data = "./data"
		}
		dir = filepath.Join(data, "test-forward-requests")
	}
	var err error
	cfg.dir, err = filepath.Abs(dir)
	if err != nil || strings.ContainsRune(dir, 0) {
		return invalidTestForward("invalid local_storage_dir")
	}
	return nil
}

// Decode into a detached snapshot so partial PUTs cannot mutate active workers.
func mergeTestForwardConfig(base testForwardConfig, raw []byte) (*testForwardConfig, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, invalidTestForward("expected a JSON object")
	}
	for key, value := range fields {
		if strings.ToLower(key) != key || (key != "normal_retention_days" && bytes.Equal(value, []byte("null"))) {
			return nil, invalidTestForward("invalid option name or null value")
		}
	}
	candidate := struct {
		TestForwardOptions
		AuthToken            string `json:"auth_token"`
		ClearAuthToken       bool   `json:"clear_auth_token"`
		GuardrailAPIKey      string `json:"guardrail_api_key"`
		ClearGuardrailAPIKey bool   `json:"clear_guardrail_api_key"`
	}{TestForwardOptions: base.view().TestForwardOptions}
	if _, ok := fields["extra_headers"]; ok {
		candidate.ExtraHeaders = nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&candidate) != nil {
		return nil, invalidTestForward("unknown option or incorrect value type")
	}
	n := candidate.NormalRetentionDays
	if n != nil && (*n < 0 || *n > 3650) {
		return nil, invalidTestForward("normal_retention_days must be null or 0..3650")
	}
	_, hasInfinite := fields["normal_retention_infinite"]
	_, hasDays := fields["normal_retention_days"]
	if hasInfinite && candidate.NormalRetentionInfinite || n != nil && *n == 0 {
		n = nil
	}
	if hasInfinite && !candidate.NormalRetentionInfinite && !hasDays && n == nil {
		return nil, invalidTestForward("specify normal_retention_days to select finite retention")
	}
	candidate.NormalRetentionDays = n
	candidate.NormalRetentionInfinite = n == nil
	base.TestForwardOptions = candidate.TestForwardOptions
	if candidate.ClearAuthToken {
		base.AuthToken = ""
	} else if candidate.AuthToken != "" {
		base.AuthToken = candidate.AuthToken
	}
	if candidate.ClearGuardrailAPIKey {
		base.GuardrailAPIKey = ""
	} else if candidate.GuardrailAPIKey != "" {
		base.GuardrailAPIKey = candidate.GuardrailAPIKey
	}
	if err := base.validate(); err != nil {
		return nil, err
	}
	return &base, nil
}
func (s *UserRequestTestForwardService) loadConfig(ctx context.Context) (*testForwardConfig, error) {
	base := defaultTestForwardConfig()
	raw, err := s.repo.GetValue(ctx, SettingKeyUserRequestTestForward)
	if errors.Is(err, ErrSettingNotFound) {
		initial, err := json.Marshal(base)
		if err != nil {
			return nil, err
		}
		if repo, ok := s.repo.(interface {
			SetIfAbsent(context.Context, string, string) error
		}); ok {
			if err := repo.SetIfAbsent(ctx, SettingKeyUserRequestTestForward, string(initial)); err != nil {
				return nil, err
			}
			raw, err = s.repo.GetValue(ctx, SettingKeyUserRequestTestForward)
		} else {
			raw = string(initial)
			err = s.repo.Set(ctx, SettingKeyUserRequestTestForward, raw)
		}
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	// The old format persisted its default-on save flag and two-day expiry even
	// without operator input. Neither is an opt-in to the new retention stage.
	var stored map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &stored) == nil && stored["local_save_enabled"] != nil {
		delete(stored, "local_save_enabled")
		if stored["retention_enabled"] == nil && stored["normal_retention_infinite"] == nil && string(stored["normal_retention_days"]) == "2" {
			stored["normal_retention_days"] = json.RawMessage("null")
		}
		normalized, err := json.Marshal(stored)
		if err != nil {
			return nil, err
		}
		raw = string(normalized)
	}
	return mergeTestForwardConfig(base, []byte(raw))
}
func (s *UserRequestTestForwardService) Config() (TestForwardConfigView, error) {
	cfg := s.config.Load()
	if cfg == nil {
		return TestForwardConfigView{}, errTestForwardUnavailable
	}
	return cfg.view(), nil
}
func (s *UserRequestTestForwardService) UpdateConfig(ctx context.Context, raw json.RawMessage) (TestForwardConfigView, error) {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	old := s.config.Load()
	if old == nil {
		var err error
		if old, err = s.loadConfig(ctx); err != nil {
			return TestForwardConfigView{}, err
		}
	}
	cfg, err := mergeTestForwardConfig(*old, raw)
	if err != nil {
		return TestForwardConfigView{}, err
	}
	value, err := json.Marshal(cfg)
	if err == nil {
		err = s.repo.Set(ctx, SettingKeyUserRequestTestForward, string(value))
	}
	if err != nil {
		return TestForwardConfigView{}, err
	}
	// The final disk-write gate shares this lock: no stale job can append after
	// an administrator's successful disable (including sends already in flight).
	s.diskMu.Lock()
	s.config.Store(cfg)
	s.diskMu.Unlock()
	select {
	case s.reconfigure <- struct{}{}:
	default:
	}
	n, prev := cfg.NormalRetentionDays, old.NormalRetentionDays
	if n != nil && (prev == nil || *n < *prev || cfg.dir != old.dir) {
		select {
		case s.cleanNow <- struct{}{}:
		default:
		}
	}
	return cfg.view(), nil
}
