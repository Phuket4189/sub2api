package proxykernel

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStoppedManagerPersistsNodeLifecycleAndRules(t *testing.T) {
	dir := t.TempDir()
	manager := NewManager(dir)
	change := func(input Change) map[string]any {
		t.Helper()
		status, err := manager.Change(t.Context(), input)
		require.NoError(t, err)
		require.Equal(t, false, status["running"])
		return status
	}
	const primary = "https://1.1.1.1:443#primary"
	const secondary = "socks5://8.8.8.8:1080#secondary"
	status := change(Change{Action: "dynamic_add", Dynamic: []string{primary, secondary, primary}})
	require.Equal(t, 2, status["nodes"])
	items := status["dynamic_items"].([]map[string]string)
	first, second := items[0]["id"], items[1]["id"]
	require.Equal(t, first, status["selected"])
	require.Equal(t, "secondary", items[1]["name"])
	require.Equal(t, second, change(Change{Action: "select/" + second})["selected"])
	status = change(Change{Action: "disable/" + second})
	require.Equal(t, first, status["selected"])
	require.Equal(t, "disabled", status["node_states"].([]map[string]any)[1]["state"])
	_, err := manager.Change(t.Context(), Change{Action: "select/" + second})
	require.Error(t, err)
	require.Equal(t, "active", change(Change{Action: "recover/" + second})["node_states"].([]map[string]any)[1]["state"])
	change(Change{Action: "select/" + second})

	rules := []string{
		"DOMAIN,example.org,DIRECT", "DOMAIN-SUFFIX,example.net,MANUAL",
		"DOMAIN-KEYWORD,example,REJECT", "IP-CIDR,203.0.113.0/24,REJECT",
		"IP-CIDR6,2001:db8::/32,DIRECT", "MATCH,MANUAL",
	}
	status = change(Change{Action: "rules", Rules: rules})
	require.Equal(t, rules, status["rules"])
	manager = NewManager(dir)
	require.Equal(t, status, manager.Status())
	require.Equal(t, first, change(Change{Action: "dynamic_delete/" + second})["selected"])
	status = change(Change{Action: "dynamic_delete/" + first})
	require.Equal(t, 0, status["nodes"])
	require.Equal(t, "", status["selected"])
	require.Equal(t, status, NewManager(dir).Status())
}

func TestStoppedManagerRejectsChangesWithoutPartialWrites(t *testing.T) {
	dir := t.TempDir()
	manager := NewManager(dir)
	_, err := manager.Change(t.Context(), Change{Action: "dynamic_add", Dynamic: []string{"http://1.1.1.1:8080"}})
	require.NoError(t, err)
	initialStatus, err := manager.Change(t.Context(), Change{Action: "rules", Rules: []string{"MATCH,MANUAL"}})
	require.NoError(t, err)
	file := filepath.Join(dir, "sources.json")
	initialFile, err := os.ReadFile(file)
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		input Change
	}{
		{"invalid second entry", Change{Action: "dynamic_add", Dynamic: []string{"http://8.8.8.8:3128", "invalid"}}},
		{"unknown node", Change{Action: "dynamic_delete/missing"}},
		{"unknown target", Change{Action: "select/missing"}},
		{"unsupported policy", Change{Action: "rules", Rules: []string{"MATCH,OTHER"}}},
		{"nonfinal catchall", Change{Action: "rules", Rules: []string{"MATCH,DIRECT", "DOMAIN,example.org,REJECT"}}},
		{"incorrect address family", Change{Action: "rules", Rules: []string{"IP-CIDR6,203.0.113.0/24,DIRECT"}}},
		{"empty domain", Change{Action: "rules", Rules: []string{"DOMAIN,,MANUAL"}}},
		{"unknown action", Change{Action: "not_supported"}},
		{"invalid second subscription before any download", Change{Action: "subscription_add", Subscriptions: []string{"https://test.invalid/one", "file:///two"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := manager.Change(t.Context(), tc.input)
			require.Error(t, err)
			require.Equal(t, initialStatus, manager.Status())
			onDisk, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Equal(t, initialFile, onDisk)
			require.Equal(t, initialStatus, NewManager(dir).Status())
		})
	}
}

func TestManagerClosePreservesConfigurationAndRejectsChanges(t *testing.T) {
	dir := t.TempDir()
	manager := NewManager(dir)
	_, err := manager.Change(t.Context(), Change{Action: "dynamic_add", Dynamic: []string{"http://1.1.1.1:8080"}})
	require.NoError(t, err)
	file := filepath.Join(dir, "sources.json")
	before, err := os.ReadFile(file)
	require.NoError(t, err)

	// Closing the application must not reset the next-start preference.
	manager.config.Running = true
	require.NoError(t, manager.Close())
	require.NoError(t, manager.Close())
	require.True(t, manager.config.Running)
	require.Equal(t, false, manager.Status()["running"])
	_, err = manager.Change(t.Context(), Change{Action: "stop"})
	require.ErrorContains(t, err, "shutting down")
	_, err = manager.Delay(t.Context(), "missing")
	require.ErrorContains(t, err, "shutting down")
	after, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestSubscriptionBatchPreflight(t *testing.T) {
	var cfg configuration
	const first = "https://a.example/feed"
	const second = "https://b.example/feed"
	fresh, err := cfg.newSubscriptions(Change{Subscriptions: []string{first, second}})
	require.NoError(t, err)
	require.Len(t, fresh, 2)
	require.Equal(t, subscription{ID: keyFor(first), URL: first, Label: "a.example"}, fresh[0])
	require.Equal(t, subscription{ID: keyFor(second), URL: second, Label: "b.example"}, fresh[1])
	_, err = cfg.newSubscriptions(Change{Subscriptions: []string{first, first}})
	require.Error(t, err)
	cfg.Sources = append(cfg.Sources, fresh[0])
	_, err = cfg.newSubscriptions(Change{Subscriptions: []string{second, first}})
	require.Error(t, err)
	_, err = cfg.newSubscriptions(Change{Subscriptions: make([]string, 64)})
	require.Error(t, err)
}

func TestPublicAddressAcceptsOrdinaryPublicEndpoints(t *testing.T) {
	for _, raw := range []string{"1.1.1.1", "2606:4700:4700::1111", "::ffff:1.1.1.1"} {
		require.True(t, publicAddr(netip.MustParseAddr(raw)), raw)
	}
	for _, raw := range []string{"10.1.2.3", "::ffff:10.1.2.3", "127.0.0.1", "169.254.1.2", "100.64.0.1", "198.18.0.1", "192.0.2.1", "240.0.0.1", "fc00::1", "fe80::1%eth0", "2001:db8::1", "64:ff9b::1", "2002::1"} {
		require.False(t, publicAddr(netip.MustParseAddr(raw)), raw)
	}
}
