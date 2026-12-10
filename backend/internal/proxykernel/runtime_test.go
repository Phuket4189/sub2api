package proxykernel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestRuntimeConfigPrivateManualSelection(t *testing.T) {
	nodes := []map[string]any{{"name": "first", "type": "http"}, {"name": "second", "type": "socks5"}}
	raw, names, err := config(nodes, "second", []string{"DOMAIN,example.test,DIRECT"}, "unit-test")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Bind       string                `json:"bind-address"`
		MixedPort  int                   `json:"mixed-port"`
		LAN        bool                  `json:"allow-lan"`
		Controller string                `json:"external-controller"`
		Secret     string                `json:"secret"`
		Tun        struct{ Enable bool } `json:"tun"`
		Proxies    []struct {
			Name, Type string
			Proxies    []string
		} `json:"proxy-groups"`
		Rules []string
	}
	if err = json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Bind != "127.0.0.1" || got.LAN || got.Tun.Enable || got.Controller != controller || got.Secret != "unit-test" {
		t.Fatalf("unexpected bind/controller settings: %#v", got)
	}
	// BPS reserves 19000–23095; collection reserves 17893–17924.
	if got.MixedPort != 17890 || got.Controller != "127.0.0.1:27990" {
		t.Fatal("manual proxy listeners must stay isolated from private BPS listeners")
	}
	if !names["first"] || len(got.Proxies) != 1 || got.Proxies[0].Type != "select" || got.Proxies[0].Proxies[0] != "second" {
		t.Fatal("expected a single manual group with selected node first")
	}
	if len(got.Rules) != 2 || got.Rules[1] != "MATCH,MANUAL" {
		t.Fatal("missing manual fallback rule")
	}
	for _, rules := range [][]string{{"MATCH,MANUAL", "DOMAIN,a,DIRECT"}, {"RULE-SET,external,MANUAL"}, {"IP-CIDR,not-a-network,DIRECT"}, {"MATCH,unknown"}} {
		if _, _, err = config(nodes, "second", rules, "test"); err == nil {
			t.Fatalf("accepted invalid routing rules %v", rules)
		}
	}
	if _, _, err = config(nodes, "unknown", nil, "test"); err == nil {
		t.Fatal("accepted unknown selected proxy")
	}
	if _, _, err = config(append(nodes, nodes[0]), "first", nil, "test"); err == nil {
		t.Fatal("accepted duplicate proxy names")
	}
}

func TestRuntimeCloseReapsOwnedProcess(t *testing.T) {
	if os.Getenv("PROXYKERNEL_CLOSE_HELPER") == "1" {
		time.Sleep(time.Minute)
		return
	}
	r := NewRuntime(t.TempDir())
	cmd := exec.Command(os.Args[0], "-test.run=^TestRuntimeCloseReapsOwnedProcess$")
	cmd.Env = append(os.Environ(), "PROXYKERNEL_CLOSE_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r.cmd, r.done = cmd, make(chan struct{})
	go func() { _ = cmd.Wait(); close(r.done) }()
	t.Cleanup(func() { _ = r.Close() })
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.done:
	default:
		t.Fatal("Close returned before the owned process was reaped")
	}
	if _, running := r.Status(); running {
		t.Fatal("closed runtime is still running")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}

type runtimeTestTransport func(*http.Request) (*http.Response, error)

func (fn runtimeTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestRuntimeControllerPrivateAuthentication(t *testing.T) {
	r := NewRuntime(t.TempDir())
	r.secret = "sample-secret"
	r.client.Transport = runtimeTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != controller || req.Header.Get("Authorization") != "Bearer sample-secret" {
			t.Fatal("unexpected controller or credentials")
		}
		return nil, errors.New("connection failed")
	})
	if err := r.call(context.Background(), "GET", "/version", nil, nil); err == nil {
		t.Fatal("request unexpectedly succeeded")
	}
	if err := r.Apply(context.Background(), nil, "", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Delay(context.Background(), "missing"); err == nil {
		t.Fatal("stopped kernel incorrectly returned a delay")
	}
}
