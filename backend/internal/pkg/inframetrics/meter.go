// Package inframetrics records bounded, payload-free model lifecycle metrics.
package inframetrics

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type bodyObserverKey struct{}

func WithBodyObserver(ctx context.Context, fn func([]byte)) context.Context {
	return context.WithValue(ctx, bodyObserverKey{}, fn)
}
func ObserveBody(ctx context.Context, body []byte) {
	if fn, ok := ctx.Value(bodyObserverKey{}).(func([]byte)); ok {
		fn(body)
	}
}
func HasBodyObserver(ctx context.Context) bool {
	_, ok := ctx.Value(bodyObserverKey{}).(func([]byte))
	return ok
}

type Key struct{ Model, Kind, Scope, Platform string }
type value struct {
	Current, Peak, CompletedPeak int64
	Requests, Errors             uint64
}
type Meter struct {
	mu        sync.Mutex
	items     map[Key]*value
	groups    map[Key]*value
	platforms map[Key]*value
	minute    int64
	completed int64
}

func New() *Meter {
	return &Meter{items: make(map[Key]*value), groups: make(map[Key]*value), platforms: make(map[Key]*value), minute: time.Now().Unix() / 60}
}

var Default = New()

func KindForModel(model, fallback string) string {
	if fallback != "text" {
		return fallback
	}
	name := strings.ToLower(model)
	for _, fragment := range []string{"image", "dall-e", "flux", "banana"} {
		if strings.Contains(name, fragment) {
			return "image"
		}
	}
	if strings.HasPrefix(name, "veo-") || strings.HasPrefix(name, "sora") {
		return "video"
	}
	return fallback
}

func init() {
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for now := range t.C {
			Default.Rotate(now)
		}
	}()
}
func modelName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "unspecified"
	}
	if strings.HasPrefix(name, "sk-") || strings.HasPrefix(name, "Bearer ") || len(name) > 128 || !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "other"
	}
	return strings.Clone(name)
}
func (m *Meter) rotate(now time.Time) {
	minute := now.Unix() / 60
	if minute <= m.minute {
		return
	}
	for _, v := range m.items {
		if minute == m.minute+1 {
			v.CompletedPeak = v.Peak
		} else {
			v.CompletedPeak = v.Current
		}
		v.Peak = v.Current
	}
	for _, v := range m.groups {
		if minute == m.minute+1 {
			v.CompletedPeak = v.Peak
		} else {
			v.CompletedPeak = v.Current
		}
		v.Peak = v.Current
	}
	for _, v := range m.platforms {
		if minute == m.minute+1 {
			v.CompletedPeak = v.Peak
		} else {
			v.CompletedPeak = v.Current
		}
		v.Peak = v.Current
	}
	m.completed = minute - 1
	m.minute = minute
}
func (m *Meter) Rotate(now time.Time) { m.mu.Lock(); defer m.mu.Unlock(); m.rotate(now) }
func (m *Meter) item(k Key) *value {
	if v := m.items[k]; v != nil {
		return v
	}
	if len(m.items) >= 512 {
		k.Model = "other"
	}
	if v := m.items[k]; v != nil {
		return v
	}
	v := &value{}
	m.items[k] = v
	return v
}

type Permit struct {
	meter *Meter
	key   Key
	done  bool
	mu    sync.Mutex
}

func (m *Meter) Begin(model, kind, scope string, platforms ...string) *Permit {
	platform := "other"
	if len(platforms) > 0 {
		platform = platformName(platforms[0])
	}
	k := Key{Platform: platform, Model: modelName(model), Kind: kind, Scope: scope}
	m.mu.Lock()
	m.rotate(time.Now())
	if len(m.items) >= 512 && m.items[k] == nil {
		k.Model = "other"
	}
	v := m.item(k)
	v.Current++
	if k.Model != "unspecified" {
		v.Requests++
	}
	if v.Current > v.Peak {
		v.Peak = v.Current
	}
	group := Key{Platform: platform, Kind: kind, Scope: scope}
	g := m.groups[group]
	if g == nil {
		g = &value{}
		m.groups[group] = g
	}
	g.Current++
	g.Requests++
	if g.Current > g.Peak {
		g.Peak = g.Current
	}
	pk := Key{Platform: platform}
	pv := m.platforms[pk]
	if pv == nil {
		pv = &value{}
		m.platforms[pk] = pv
	}
	pv.Current++
	if pv.Current > pv.Peak {
		pv.Peak = pv.Current
	}
	m.mu.Unlock()
	return &Permit{meter: m, key: k}
}
func (p *Permit) SetModel(model string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done || p.key.Model != "unspecified" {
		return
	}
	next := p.key
	next.Model = modelName(model)
	if next == p.key {
		return
	}
	m := p.meter
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rotate(time.Now())
	if len(m.items) >= 512 && m.items[next] == nil {
		next.Model = "other"
	}
	old := m.item(p.key)
	old.Current--

	v := m.item(next)
	v.Current++
	v.Requests++
	if v.Current > v.Peak {
		v.Peak = v.Current
	}
	p.key = next
}
func (p *Permit) Finish(status int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return
	}
	p.done = true
	m := p.meter
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rotate(time.Now())
	v := m.item(p.key)
	if p.key.Model == "unspecified" {
		v.Requests++
	}
	if v.Current > 0 {
		v.Current--
	}
	if status >= 400 || status == 0 {
		v.Errors++
	}
	if g := m.groups[Key{Platform: p.key.Platform, Kind: p.key.Kind, Scope: p.key.Scope}]; g != nil {
		if g.Current > 0 {
			g.Current--
		}
		if status >= 400 || status == 0 {
			g.Errors++
		}
	}
	if pv := m.platforms[Key{Platform: p.key.Platform}]; pv != nil && pv.Current > 0 {
		pv.Current--
	}
}
func (m *Meter) Write(w io.Writer) {
	m.mu.Lock()
	m.rotate(time.Now())
	completed := m.completed
	items := make(map[Key]value, len(m.items))
	groups := make(map[Key]value, len(m.groups))
	platforms := make(map[Key]value, len(m.platforms))
	for k, v := range m.items {
		items[k] = *v
	}
	for k, v := range m.groups {
		groups[k] = *v
	}
	for k, v := range m.platforms {
		platforms[k] = *v
	}
	m.mu.Unlock()
	keys := make([]Key, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return fmt.Sprint(keys[i]) < fmt.Sprint(keys[j]) })
	fmt.Fprintln(w, "# TYPE phuket_model_inflight gauge\n# TYPE phuket_model_minute_peak gauge\n# TYPE phuket_model_requests_total counter\n# TYPE phuket_model_errors_total counter")
	for _, k := range keys {
		v := items[k]
		labels := "platform=" + strconv.Quote(k.Platform) + ",model=" + strconv.Quote(k.Model) + ",kind=" + strconv.Quote(k.Kind) + ",scope=" + strconv.Quote(k.Scope)
		fmt.Fprintf(w, "phuket_model_inflight{%s} %d\nphuket_model_requests_total{%s} %d\nphuket_model_errors_total{%s} %d\n", labels, v.Current, labels, v.Requests, labels, v.Errors)
		// Explicit stable timestamps preserve the exact completed minute rather
		// than guessing a peak from periodic samples of the in-flight gauge.
		if completed > 0 {
			fmt.Fprintf(w, "phuket_model_minute_peak{%s} %d %d\n", labels, v.CompletedPeak, (completed+1)*60000)
		}
	}
	for k, v := range groups {
		labels := "platform=" + strconv.Quote(k.Platform) + ",kind=" + strconv.Quote(k.Kind) + ",scope=" + strconv.Quote(k.Scope)
		fmt.Fprintf(w, "phuket_kind_inflight{%s} %d\n", labels, v.Current)
		if completed > 0 {
			fmt.Fprintf(w, "phuket_kind_minute_peak{%s} %d %d\n", labels, v.CompletedPeak, (completed+1)*60000)
		}
	}
	fmt.Fprintln(w, "# TYPE phuket_platform_inflight gauge\n# TYPE phuket_platform_minute_peak gauge")
	for k, v := range platforms {
		labels := "platform=" + strconv.Quote(k.Platform)
		fmt.Fprintf(w, "phuket_platform_inflight{%s} %d\n", labels, v.Current)
		if completed > 0 {
			fmt.Fprintf(w, "phuket_platform_minute_peak{%s} %d %d\n", labels, v.CompletedPeak, (completed+1)*60000)
		}
	}
	fmt.Fprintf(w, "phuket_model_metrics_started_seconds %d\n", processStarted)
}

func platformName(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "openai", "gemini", "anthropic", "antigravity", "grok", "kimi", "zhipu", "deepseek", "minimax", "opencode_go", "typesafe":
		return strings.ToLower(strings.TrimSpace(name))
	default:
		return "other"
	}
}

var processStarted = time.Now().Unix()
