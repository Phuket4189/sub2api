package proxykernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type node struct {
	Label    string
	Config   map[string]any
	Disabled bool
}
type subscription struct {
	ID, Label, URL string
	Disabled       bool
	Nodes          []node
}
type configuration struct {
	Sources  []subscription
	Dynamic  []node
	Selected string
	Rules    []string
	Running  bool
}
type Change struct {
	Action        string   `json:"action"`
	Name          string   `json:"name"`
	Subscriptions []string `json:"subscriptions"`
	Dynamic       []string `json:"dynamic_proxies"`
	Rules         []string `json:"rules"`
}
type Manager struct {
	mu      sync.Mutex
	dir     string
	runtime *Runtime
	config  configuration
	err     error
	closed  bool
}

func NewManager(dir string) *Manager {
	m := &Manager{dir: dir, runtime: NewRuntime(dir)}
	data, err := os.ReadFile(filepath.Join(dir, "sources.json"))
	if errors.Is(err, os.ErrNotExist) {
		return m
	}
	if err != nil || json.Unmarshal(data, &m.config) != nil {
		m.err = errors.New("saved proxy configuration cannot be read")
		return m
	}
	if m.config.Running {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// A failed start leaves the saved configuration available for repair.
		_ = m.runtime.Apply(ctx, m.config.enabledNodes(), m.config.Selected, m.config.Rules, true)
	}
	return m
}

func (c *configuration) visit(f func(n *node, source string, sourceDisabled bool)) {
	for i := range c.Sources {
		s := &c.Sources[i]
		for j := range s.Nodes {
			f(&s.Nodes[j], s.ID, s.Disabled)
		}
	}
	for i := range c.Dynamic {
		f(&c.Dynamic[i], "", false)
	}
}
func (c *configuration) enabledNodes() []map[string]any {
	out := make([]map[string]any, 0)
	c.visit(func(n *node, _ string, disabled bool) {
		if !disabled && !n.Disabled {
			out = append(out, n.Config)
		}
	})
	return out
}

func (m *Manager) Status() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status()
}
func (m *Manager) status() map[string]any {
	installed, running := m.runtime.Status()
	sources := make([]map[string]any, 0, len(m.config.Sources))
	for _, s := range m.config.Sources {
		u, _ := validateSourceURL(s.URL)
		host := ""
		if u != nil {
			host = u.Host
		}
		sources = append(sources, map[string]any{"id": s.ID, "name": s.Label, "label": s.Label, "display_url": host, "disabled": s.Disabled, "node_count": len(s.Nodes)})
	}
	dynamic := make([]map[string]string, 0, len(m.config.Dynamic))
	nodes := make([]map[string]any, 0)
	m.config.visit(func(n *node, source string, disabled bool) {
		id, _ := n.Config["name"].(string)
		ids := []string{}
		if source != "" {
			ids = append(ids, source)
		} else {
			dynamic = append(dynamic, map[string]string{"id": id, "name": n.Label})
		}
		state := "active"
		if disabled || n.Disabled {
			state = "disabled"
		}
		nodes = append(nodes, map[string]any{"name": id, "display_name": n.Label, "state": state, "dynamic": source == "", "subscription_ids": ids})
	})
	phase := "stopped"
	if running {
		phase = "running"
	}
	result := map[string]any{"installed": installed, "running": running, "busy": false, "phase": phase, "endpoint": "http://127.0.0.1:17890", "subscriptions": len(sources), "dynamic_proxies": len(dynamic), "nodes": len(nodes), "subscription_items": sources, "dynamic_items": dynamic, "node_states": nodes, "selected": m.config.Selected, "rules": append([]string{}, m.config.Rules...)}
	if m.err != nil {
		result["error"] = m.err.Error()
	}
	return result
}

func validateRules(rules []string) error {
	if len(rules) > 250 {
		return errors.New("too many routing rules")
	}
	for i, r := range rules {
		if len(r) > 300 || strings.ContainsAny(r, "\r\n\t ") {
			return errors.New("invalid rule")
		}
		p := strings.Split(r, ",")
		if len(p) < 2 || !slices.Contains([]string{"MANUAL", "DIRECT", "REJECT"}, p[len(p)-1]) {
			return errors.New("invalid routing policy")
		}
		switch p[0] {
		case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD":
			if len(p) != 3 || p[1] == "" || strings.ContainsAny(p[1], "/:@") {
				return errors.New("invalid domain rule")
			}
		case "IP-CIDR", "IP-CIDR6":
			if len(p) != 3 {
				return errors.New("invalid network rule")
			}
			prefix, err := netip.ParsePrefix(p[1])
			if err != nil || (p[0] == "IP-CIDR") != prefix.Addr().Is4() {
				return errors.New("invalid IP prefix")
			}
		case "MATCH":
			if len(p) != 2 || i != len(rules)-1 {
				return errors.New("MATCH must be the last rule")
			}
		default:
			return errors.New("unknown routing rule")
		}
	}
	return nil
}

func reloadSource(ctx context.Context, s *subscription) error {
	raw, err := readSubscription(ctx, s.URL)
	if err != nil {
		return err
	}
	disabled := map[string]bool{}
	for _, n := range s.Nodes {
		disabled[n.Label] = n.Disabled
	}
	seen := map[string]bool{}
	s.Nodes = nil
	for _, r := range raw {
		cfg, label, err := cleanNode(ctx, r, s.ID)
		if err != nil {
			return err
		}
		if seen[label] {
			return errors.New("duplicate name in subscription")
		}
		seen[label] = true
		s.Nodes = append(s.Nodes, node{Label: label, Config: cfg, Disabled: disabled[label]})
	}
	return nil
}
func (c *configuration) newSubscriptions(ch Change) ([]subscription, error) {
	if len(ch.Subscriptions) == 0 || len(ch.Subscriptions)+len(c.Sources) > 64 {
		return nil, errors.New("expected at least one subscription and at most 64 total")
	}
	// Updating a URL preserves its original ID. Check both URL and ID for reuse.
	used := make(map[string]bool)
	for _, existing := range c.Sources {
		used[existing.ID], used[existing.URL] = true, true
	}
	added := make([]subscription, 0, len(ch.Subscriptions))
	for _, raw := range ch.Subscriptions {
		u, err := validateSourceURL(raw)
		if err != nil {
			return nil, err
		}
		address := u.String()
		id := keyFor(address)
		if used[address] || used[id] {
			return nil, errors.New("subscription already exists")
		}
		used[id], used[address] = true, true
		label := ch.Name
		if label == "" {
			label = u.Hostname()
		}
		added = append(added, subscription{ID: id, URL: address, Label: label})
	}
	return added, nil
}

func (c *configuration) changeSource(ctx context.Context, op, id string, ch Change) error {
	if op == "subscription_add" {
		added, err := c.newSubscriptions(ch)
		if err != nil {
			return err
		}
		for i := range added {
			if err = reloadSource(ctx, &added[i]); err != nil {
				return err
			}
		}
		c.Sources = append(c.Sources, added...)
		return nil
	}
	i := slices.IndexFunc(c.Sources, func(s subscription) bool { return s.ID == id })
	if i < 0 {
		return errors.New("subscription not found")
	}
	s := &c.Sources[i]
	switch op {
	case "subscription_rename":
		if ch.Name == "" {
			return errors.New("name required")
		}
		s.Label = ch.Name
	case "subscription_update":
		if len(ch.Subscriptions) != 1 {
			return errors.New("one HTTPS URL required")
		}
		for j, v := range c.Sources {
			if j != i && v.URL == ch.Subscriptions[0] {
				return errors.New("subscription already exists")
			}
		}
		s.URL = ch.Subscriptions[0]
		if ch.Name != "" {
			s.Label = ch.Name
		}
		return reloadSource(ctx, s)
	case "subscription_refresh":
		return reloadSource(ctx, s)
	case "subscription_enable":
		s.Disabled = false
	case "subscription_disable":
		s.Disabled = true
	case "subscription_delete":
		c.Sources = slices.Delete(c.Sources, i, i+1)
	default:
		return errors.New("unsupported subscription operation")
	}
	return nil
}
func (c *configuration) change(ctx context.Context, ch Change) error {
	op, id, _ := strings.Cut(ch.Action, "/")
	if len(ch.Name) > 240 || strings.ContainsAny(ch.Name, "\r\n") {
		return errors.New("invalid name")
	}
	if strings.HasPrefix(op, "subscription_") {
		return c.changeSource(ctx, op, id, ch)
	}
	switch op {
	case "start":
		c.Running = true
	case "stop":
		c.Running = false
	case "rules":
		if err := validateRules(ch.Rules); err != nil {
			return err
		}
		c.Rules = append([]string{}, ch.Rules...)
	case "dynamic_add":
		if len(ch.Dynamic) == 0 || len(c.Dynamic)+len(ch.Dynamic) > 512 {
			return errors.New("expected 1–512 dynamic proxies")
		}
		for _, raw := range ch.Dynamic {
			n, err := dynamicNode(raw)
			if err != nil {
				return err
			}
			cfg, label, err := cleanNode(ctx, n, keyFor(raw))
			if err != nil {
				return err
			}
			id := cfg["name"]
			if slices.ContainsFunc(c.Dynamic, func(v node) bool { return v.Config["name"] == id }) {
				continue
			}
			c.Dynamic = append(c.Dynamic, node{Label: label, Config: cfg})
		}
	case "dynamic_delete":
		i := slices.IndexFunc(c.Dynamic, func(v node) bool { return v.Config["name"] == id })
		if i < 0 {
			return errors.New("dynamic proxy not found")
		}
		c.Dynamic = slices.Delete(c.Dynamic, i, i+1)
	case "disable", "recover", "select":
		found := false
		c.visit(func(n *node, _ string, disabled bool) {
			if n.Config["name"] != id {
				return
			}
			if op == "select" {
				if disabled || n.Disabled {
					return
				}
				c.Selected = id
			} else {
				n.Disabled = op == "disable"
			}
			found = true
		})
		if !found {
			return errors.New("node unavailable")
		}
	default:
		return errors.New("unknown proxy management operation")
	}
	return nil
}

// Close stops the kernel without clearing the saved running preference, so it
// can resume on the next application start. It is safe to call more than once.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return m.runtime.Close()
}

func (m *Manager) Change(ctx context.Context, ch Change) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("proxy management is shutting down")
	}
	if m.err != nil {
		return nil, m.err
	}
	old, err := json.Marshal(m.config)
	if err != nil {
		return nil, err
	}
	var next configuration
	if err = json.Unmarshal(old, &next); err != nil {
		return nil, err
	}
	if err = next.change(ctx, ch); err != nil {
		return nil, err
	}
	nodes := next.enabledNodes()
	if !slices.ContainsFunc(nodes, func(v map[string]any) bool { return v["name"] == next.Selected }) {
		next.Selected = ""
		if len(nodes) > 0 {
			next.Selected = fmt.Sprint(nodes[0]["name"])
		}
	}
	data, err := json.Marshal(next)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(m.dir, 0700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(m.dir, ".sources-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if err = m.runtime.Apply(ctx, nodes, next.Selected, next.Rules, next.Running); err != nil {
		return nil, err
	}
	if err = os.Rename(tmp.Name(), filepath.Join(m.dir, "sources.json")); err != nil {
		rollback, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if restore := m.runtime.Apply(rollback, m.config.enabledNodes(), m.config.Selected, m.config.Rules, m.config.Running); restore != nil {
			return nil, fmt.Errorf("save failed and runtime rollback failed: %w", restore)
		}
		return nil, err
	}
	m.config = next
	return m.status(), nil
}
func (m *Manager) Delay(ctx context.Context, id string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return 0, errors.New("proxy management is shutting down")
	}
	if !slices.ContainsFunc(m.config.enabledNodes(), func(v map[string]any) bool { return v["name"] == id }) {
		return 0, errors.New("node unavailable")
	}
	return m.runtime.Delay(ctx, id)
}
