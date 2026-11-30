package tlsfingerprint

import (
	"fmt"

	utls "github.com/refraction-networking/utls"
)

// ClientHelloFirefox120 is pinned deliberately: upgrading uTLS must not select
// a different browser preset through HelloFirefox_Auto.
const ClientHelloFirefox120 = "firefox-120"

func validatePinnedProfile(p *Profile) error {
	if p == nil || p.ClientHelloID == "" {
		return nil
	}
	if p.ClientHelloID != ClientHelloFirefox120 {
		return fmt.Errorf("unsupported pinned TLS ClientHello %q", p.ClientHelloID)
	}
	if len(p.CipherSuites) > 0 || len(p.Curves) > 0 || len(p.PointFormats) > 0 ||
		p.EnableGREASE || len(p.SignatureAlgorithms) > 0 || len(p.SupportedVersions) > 0 ||
		len(p.KeyShareGroups) > 0 || len(p.PSKModes) > 0 || len(p.Extensions) > 0 {
		return fmt.Errorf("pinned TLS ClientHello cannot be combined with manual fingerprint fields")
	}
	if len(p.ALPNProtocols) > 0 && (len(p.ALPNProtocols) != 1 || p.ALPNProtocols[0] != "http/1.1") {
		return fmt.Errorf("pinned TLS ClientHello requires HTTP/1.1 compatible ALPN")
	}
	return nil
}

func clientHelloSpecForProfile(p *Profile) (*utls.ClientHelloSpec, error) {
	if err := validatePinnedProfile(p); err != nil {
		return nil, err
	}
	if p == nil || p.ClientHelloID == "" {
		return buildClientHelloSpecFromProfile(p), nil
	}
	// Build a fresh spec for each handshake: ApplyPreset mutates the extension
	// objects to generate key shares and GREASE. Sharing them races and can
	// accidentally reuse handshake material across accounts.
	spec, err := utls.UTLSIdToSpec(utls.HelloFirefox_120)
	if err != nil {
		return nil, fmt.Errorf("load pinned Firefox 120 ClientHello: %w", err)
	}
	for _, extension := range spec.Extensions {
		if alpn, ok := extension.(*utls.ALPNExtension); ok {
			// This is the browser preset with an explicit compatibility change,
			// not a claim of an unmodified Firefox wire fingerprint. net/http
			// cannot negotiate HTTP/2 over its custom uTLS DialTLSContext.
			alpn.AlpnProtocols = []string{"http/1.1"}
			return &spec, nil
		}
	}
	return nil, fmt.Errorf("pinned Firefox 120 ClientHello is missing ALPN")
}
