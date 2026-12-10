// Package proxykernel manages the private, manually selected outbound proxy.
package proxykernel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	binary       = "/usr/local/bin/mihomo"
	MixedAddress = "127.0.0.1:17890"
	controller   = "127.0.0.1:27990" // Outside the private BPS listener range (19000–23095).
	group        = "MANUAL"
)

type Runtime struct {
	mu       sync.Mutex
	dir      string
	secret   string
	cmd      *exec.Cmd
	done     chan struct{}
	selected string
	names    map[string]bool
	client   *http.Client
}

func NewRuntime(dir string) *Runtime {
	return &Runtime{dir: dir, client: &http.Client{Timeout: 9 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: time.Second}).DialContext},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
}

func installed() bool {
	stat, err := os.Stat(binary)
	return err == nil && stat.Mode().IsRegular() && stat.Mode().Perm()&0111 != 0
}

func (r *Runtime) alive() bool {
	if r.cmd == nil {
		return false
	}
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

func (r *Runtime) Status() (bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return installed(), r.alive()
}

func config(nodes []map[string]any, selected string, rules []string, secret string) ([]byte, map[string]bool, error) {
	names := make(map[string]bool, len(nodes))
	order := []string{selected}
	for _, node := range nodes {
		name, ok := node["name"].(string)
		switch name {
		case "", group, "DIRECT", "REJECT", "GLOBAL", "PASS", "COMPATIBLE", "REJECT-DROP":
			return nil, nil, errors.New("invalid or reserved proxy name")
		}
		if !ok || len(name) > 256 || strings.ContainsAny(name, "\x00\r\n,") || names[name] {
			return nil, nil, errors.New("invalid or duplicate proxy name")
		}
		names[name] = true
		if name != selected {
			order = append(order, name)
		}
	}
	if !names[selected] {
		return nil, nil, errors.New("select an imported proxy node")
	}
	outRules := make([]string, 0, len(rules)+1)
	match := false
	for _, rule := range rules {
		fields := strings.Split(rule, ",")
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
		if match || len(fields) < 2 || len(fields) > 4 {
			return nil, nil, errors.New("invalid outbound rule")
		}
		target := fields[len(fields)-1]
		noResolve := target == "no-resolve"
		if noResolve {
			target = fields[len(fields)-2]
		}
		if target != group && target != "DIRECT" && target != "REJECT" && !names[target] {
			return nil, nil, errors.New("unknown outbound rule target")
		}
		switch fields[0] {
		case "MATCH":
			if len(fields) != 2 {
				return nil, nil, errors.New("invalid MATCH rule")
			}
			match = true
		case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DST-PORT":
			if len(fields) != 3 || fields[1] == "" || noResolve {
				return nil, nil, errors.New("invalid outbound match")
			}
		case "IP-CIDR", "IP-CIDR6":
			if len(fields) != 3 && !(len(fields) == 4 && noResolve) {
				return nil, nil, errors.New("invalid IP rule")
			}
			if _, _, err := net.ParseCIDR(fields[1]); err != nil {
				return nil, nil, errors.New("invalid network prefix")
			}
		default:
			return nil, nil, errors.New("unsupported outbound rule")
		}
		outRules = append(outRules, strings.Join(fields, ","))
	}
	if !match {
		outRules = append(outRules, "MATCH,"+group)
	}
	cfg := map[string]any{
		"mixed-port": 17890, "bind-address": "127.0.0.1", "allow-lan": false,
		"external-controller": controller, "secret": secret, "mode": "rule", "log-level": "silent",
		"tun": map[string]any{"enable": false}, "profile": map[string]any{"store-selected": false},
		"proxies": nodes, "proxy-groups": []any{map[string]any{"name": group, "type": "select", "proxies": order}}, "rules": outRules,
	}
	data, err := json.Marshal(cfg)
	return data, names, err
}

func (r *Runtime) call(ctx context.Context, method, path string, body, dest any) error {
	var data []byte
	var err error
	if body != nil {
		if data, err = json.Marshal(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+controller+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return errors.New("kernel controller unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("kernel controller returned HTTP %d", resp.StatusCode)
	}
	if dest != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(dest)
	}
	return nil
}

func (r *Runtime) reload(ctx context.Context, path, selected string) error {
	if err := r.call(ctx, "PUT", "/configs?force=true", map[string]string{"path": path}, nil); err != nil {
		return err
	}
	return r.call(ctx, "PUT", "/proxies/"+group, map[string]string{"name": selected}, nil)
}

func (r *Runtime) stop() error {
	if !r.alive() {
		r.cmd = nil
		return nil
	}
	if err := r.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	<-r.done
	r.cmd = nil
	return nil
}

// Close terminates and reaps the owned kernel process.
func (r *Runtime) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	err := r.stop()
	r.client.CloseIdleConnections()
	return err
}

func (r *Runtime) start(ctx context.Context, path, selected string) error {
	cmd := exec.Command(binary, "-d", r.dir, "-f", path)
	if err := cmd.Start(); err != nil {
		return errors.New("could not start installed kernel")
	}
	done := make(chan struct{})
	r.cmd, r.done = cmd, done
	go func() { _ = cmd.Wait(); close(done) }()
	waitCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return errors.New("kernel exited during startup")
		case <-waitCtx.Done():
			_ = r.stop()
			return errors.New("kernel startup timed out")
		case <-tick.C:
			var status struct {
				Now string `json:"now"`
			}
			if r.call(waitCtx, "GET", "/proxies/"+group, nil, &status) != nil || status.Now != selected {
				continue
			}
			conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(waitCtx, "tcp", MixedAddress)
			if err == nil {
				_ = conn.Close()
				return nil
			}
		}
	}
}

func (r *Runtime) Apply(ctx context.Context, nodes []map[string]any, selected string, rules []string, running bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !running {
		return r.stop()
	}
	if !installed() {
		return errors.New("Mihomo is not installed")
	}
	dir, err := filepath.Abs(r.dir)
	if err != nil {
		return err
	}
	r.dir = dir
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid kernel config directory")
	}
	if err = os.Chmod(dir, 0700); err != nil {
		return err
	}
	if r.secret == "" {
		var value [32]byte
		if _, err := rand.Read(value[:]); err != nil {
			return err
		}
		r.secret = hex.EncodeToString(value[:])
	}
	data, names, err := config(nodes, selected, rules, r.secret)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "candidate-*.json")
	if err != nil {
		return err
	}
	candidate := file.Name()
	defer os.Remove(candidate)
	_, err = file.Write(data)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	validateCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = exec.CommandContext(validateCtx, binary, "-t", "-d", dir, "-f", candidate).Run()
	cancel()
	if err != nil {
		return errors.New("kernel rejected the configuration")
	}
	final := filepath.Join(dir, "active.json")
	previous := candidate + ".previous"
	hadPrevious := true
	if err := os.Link(final, previous); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		hadPrevious = false
	}
	defer os.Remove(previous)
	if err := os.Rename(candidate, final); err != nil {
		return err
	}
	wasRunning := r.alive()
	if wasRunning {
		err = r.reload(ctx, final, selected)
	} else {
		err = r.start(ctx, final, selected)
	}
	if err != nil {
		if hadPrevious {
			if rollbackErr := os.Rename(previous, final); rollbackErr != nil {
				_ = r.stop()
				return fmt.Errorf("could not restore previous config: %w", rollbackErr)
			}
		} else if rollbackErr := os.Remove(final); rollbackErr != nil {
			_ = r.stop()
			return fmt.Errorf("could not remove rejected config: %w", rollbackErr)
		}
		if wasRunning {
			rollbackCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if failure := r.reload(rollbackCtx, final, r.selected); failure != nil {
				_ = r.stop()
				if failure = r.start(rollbackCtx, final, r.selected); failure != nil {
					return fmt.Errorf("configuration rejected and rollback failed: %w", failure)
				}
			}
		} else {
			_ = r.stop()
		}
		return err
	}
	r.selected, r.names = selected, names
	return nil
}

func (r *Runtime) Delay(ctx context.Context, name string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.alive() {
		return 0, errors.New("kernel is stopped")
	}
	if !r.names[name] {
		return 0, errors.New("unknown proxy")
	}
	query := url.Values{"timeout": []string{"5000"}, "url": []string{"https://www.gstatic.com/generate_204"}}
	var result struct {
		Delay int `json:"delay"`
	}
	err := r.call(ctx, "GET", "/proxies/"+url.PathEscape(name)+"/delay?"+query.Encode(), nil, &result)
	if err == nil && result.Delay <= 0 {
		err = errors.New("no successful latency observation")
	}
	return result.Delay, err
}
