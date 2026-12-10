package proxykernel

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const maxSubscriptionBytes = 1 << 20

func keyFor(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:16] }

// IANA special-purpose address registries. Protocol anycast, private-use,
// documentation, transition and reserved addresses are not subscription origins.
var specialUseNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"), netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("3fff::/20"),
}
var globalUnicastIPv6 = netip.MustParsePrefix("2000::/3")

func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || (ip.Is6() && !globalUnicastIPv6.Contains(ip)) {
		return false
	}
	for _, prefix := range specialUseNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func publicHost(ctx context.Context, host string) (netip.Addr, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return netip.Addr{}, errors.New("cannot resolve proxy or subscription host")
	}
	for _, ip := range ips {
		if !publicAddr(ip) {
			return netip.Addr{}, errors.New("a public host is required")
		}
	}
	return ips[0].Unmap(), nil
}

func validateSourceURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("subscriptions require an HTTPS URL")
	}
	return u, nil
}

func readSubscription(ctx context.Context, raw string) ([]map[string]any, error) {
	u, err := validateSourceURL(raw)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ip, err := publicHost(ctx, host)
		if err != nil {
			return nil, err
		}
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 12 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 {
			return errors.New("too many redirects")
		}
		_, err := validateSourceURL(req.URL.String())
		return err
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("invalid subscription request")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("subscription download failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("subscription returned HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionBytes+1))
	if err != nil || len(b) > maxSubscriptionBytes {
		return nil, errors.New("subscription exceeds size limit or could not be read")
	}
	var source struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(b, &source); err != nil || len(source.Proxies) == 0 || len(source.Proxies) > 512 {
		return nil, errors.New("expected a Clash YAML subscription containing 1–512 proxies")
	}
	return source.Proxies, nil
}

func dynamicNode(raw string) (map[string]any, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.Port() == "" || u.Path != "" || u.RawQuery != "" {
		return nil, errors.New("expected an HTTP, HTTPS or SOCKS5 proxy URL with a port")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("invalid proxy port")
	}
	n := map[string]any{"name": u.Host, "type": u.Scheme, "server": u.Hostname(), "port": port}
	switch u.Scheme {
	case "https":
		n["type"], n["tls"] = "http", true
	case "http", "socks5":
	default:
		return nil, errors.New("dynamic entries support HTTP, HTTPS and SOCKS5")
	}
	if u.User != nil {
		n["username"] = u.User.Username()
		if pass, ok := u.User.Password(); ok {
			n["password"] = pass
		}
	}
	if u.Fragment != "" {
		n["name"] = u.Fragment
	}
	return n, nil
}

// Only proxy fields are accepted from a subscription. Listener, controller,
// DNS, script and file settings always belong to the local runtime.
func cleanNode(ctx context.Context, n map[string]any, source string) (map[string]any, string, error) {
	name, _ := n["name"].(string)
	host, _ := n["server"].(string)
	protocol, _ := n["type"].(string)
	port, err := strconv.Atoi(fmt.Sprint(n["port"]))
	if strings.TrimSpace(name) == "" || len(name) > 300 || host == "" || err != nil || port < 1 || port > 65535 {
		return nil, "", errors.New("invalid node name, server or port")
	}
	switch protocol {
	case "http", "socks5", "ss", "trojan", "vmess", "vless", "hysteria2":
	default:
		return nil, "", fmt.Errorf("unsupported proxy protocol %q", protocol)
	}
	if network, ok := n["network"].(string); ok && network != "" && network != "tcp" {
		return nil, "", errors.New("only TCP transport is supported for this subscription node")
	}
	for _, k := range []string{"plugin", "plugin-opts", "dialer-proxy", "reality-opts", "smux", "obfs", "ca", "ca-str", "client-certificate", "client-key"} {
		if _, ok := n[k]; ok {
			return nil, "", fmt.Errorf("unsupported proxy option %q", k)
		}
	}
	ip, err := publicHost(ctx, host)
	if err != nil {
		return nil, "", err
	}
	out := map[string]any{"name": keyFor(source + "\n" + name), "server": ip.String(), "port": port, "type": protocol}
	for _, key := range []string{"username", "password", "uuid", "cipher", "alterId", "flow", "tls", "sni", "servername", "skip-cert-verify", "udp", "network"} {
		v, ok := n[key]
		if !ok {
			continue
		}
		switch v.(type) {
		case string, bool, int:
			out[key] = v
		default:
			return nil, "", fmt.Errorf("invalid node field %q", key)
		}
	}
	if _, ok := out["sni"]; !ok && (protocol == "trojan" || protocol == "hysteria2" || protocol == "http" && out["tls"] == true) {
		out["sni"] = host
	}
	if _, ok := out["servername"]; !ok && out["tls"] == true {
		out["servername"] = host
	}
	return out, name, nil
}
