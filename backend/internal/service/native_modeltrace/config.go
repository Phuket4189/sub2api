package native_modeltrace

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
)

const ID = "phuketai.modeltrace"
const Version = "0.3.0"
const Capability = "accounts.attribution.v1"
const AlgorithmCommit = "d4131b30243dfa05e70180b5eedde742103f1d73"
const BankSHA256 = "e514c76928ea38d23bc0f14d3935f23c97b1efb6d96b18a19bdc88ad2d830536"

type Account struct {
	Auto          bool   `json:"auto,omitempty"`
	ID            int64  `json:"id"`
	Model         string `json:"model"`
	ExpectedModel string `json:"expected_model"`
}
type Config struct {
	AutoDiscover         bool      `json:"auto_discover"`
	DefaultModel         string    `json:"default_model,omitempty"`
	DefaultExpectedModel string    `json:"default_expected_model,omitempty"`
	Action               string    `json:"action,omitempty"`
	Enabled              bool      `json:"enabled"`
	IntervalSeconds      int       `json:"interval_seconds"`
	Accounts             []Account `json:"accounts"`
	MinProbability       float64   `json:"min_probability"`
	MinMargin            float64   `json:"min_margin"`
}

// Compare normalized values, not JSON serialization. Empty and nil account
// lists have identical meaning; account order remains part of the schedule.
func sameConfig(a, b Config) bool {
	if a.AutoDiscover != b.AutoDiscover || a.DefaultModel != b.DefaultModel || a.DefaultExpectedModel != b.DefaultExpectedModel || a.Action != b.Action || a.Enabled != b.Enabled || a.IntervalSeconds != b.IntervalSeconds || a.MinProbability != b.MinProbability || a.MinMargin != b.MinMargin || len(a.Accounts) != len(b.Accounts) {
		return false
	}
	for i := range a.Accounts {
		if a.Accounts[i] != b.Accounts[i] {
			return false
		}
	}
	return true
}

var Models = []string{"gpt-5.4", "gpt-5.5", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-6-astra", "gpt-6-sol", "gpt-6-luna", "claude-haiku-4-5-20251001", "claude-sonnet-4-6", "claude-sonnet-5", "claude-sonnet-5-5", "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8", "claude-opus-5", "claude-opus-5-5"}

func Parse(raw []byte) (Config, error) {
	c := Config{IntervalSeconds: 600, Accounts: []Account{}, Action: "observe", DefaultModel: "gpt-6-astra", DefaultExpectedModel: "gpt-6-astra"}
	if len(raw) > 128<<10 || !strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
		return c, errors.New("配置必须是JSON对象")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		return c, errors.New("配置格式无效")
	}
	if c.IntervalSeconds != 600 || len(c.Accounts) > 50 || c.MinProbability < 0 || c.MinProbability > 1 || c.MinMargin < 0 || c.MinMargin > 1 {
		return c, errors.New("周期必须为600秒，最多50个账号，阈值为0至1")
	}
	known := map[string]bool{}
	for _, m := range Models {
		known[m] = true
	}
	if c.Action == "" {
		c.Action = "observe"
	}
	if c.Action != "observe" && c.Action != "pause" {
		return c, errors.New("处置方式必须为 observe 或 pause")
	}
	if c.AutoDiscover && (c.DefaultModel == "" || len(c.DefaultModel) > 128 || strings.TrimSpace(c.DefaultModel) != c.DefaultModel || !known[c.DefaultExpectedModel]) {
		return c, errors.New("自动加入账号前需配置默认请求模型与预期指纹模型")
	}
	seen := map[int64]bool{}
	for _, a := range c.Accounts {
		if a.ID <= 0 || seen[a.ID] || a.Model == "" || len(a.Model) > 128 || strings.TrimSpace(a.Model) != a.Model || !known[a.ExpectedModel] {
			return c, errors.New("账号重复、模型无效或预期模型不在固定指纹库内")
		}
		seen[a.ID] = true
	}
	if c.Enabled && !c.AutoDiscover && len(c.Accounts) == 0 {
		return c, errors.New("启用前需配置账号与预期模型")
	}
	return c, nil
}

// Reconcile discovers new eligible accounts without overwriting manual model overrides.
// Auto entries follow the default model and disappear when deleted or no longer eligible.
func Reconcile(c Config, eligible []int64) (Config, bool, error) {
	if !c.AutoDiscover {
		return c, false, nil
	}
	original := c
	allowed := map[int64]bool{}
	for _, id := range eligible {
		allowed[id] = true
	}
	rows := []Account{}
	seen := map[int64]bool{}
	for _, a := range c.Accounts {
		if !allowed[a.ID] {
			continue
		}
		if a.Auto {
			a.Model, a.ExpectedModel = c.DefaultModel, c.DefaultExpectedModel
		}
		rows = append(rows, a)
		seen[a.ID] = true
	}
	ids := append([]int64(nil), eligible...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if !seen[id] {
			rows = append(rows, Account{ID: id, Model: c.DefaultModel, ExpectedModel: c.DefaultExpectedModel, Auto: true})
			seen[id] = true
		}
	}
	if len(rows) > 50 {
		return original, false, errors.New("自动发现超过50个账号，请关闭自动加入并手动选择检测范围")
	}
	c.Accounts = rows
	return c, !sameConfig(original, c), nil
}
