// Copied from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/dial.go).
// Unchanged except where "Afloat:" comments or the package's provenance note say otherwise.
// Uruni is not changed by this copy; a fix there is ported by hand (ADR 0007, Q9).

package offsite

import (
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// The address rules (ADR-053, "Where the client may connect is decided on the
// address actually dialled"). They are judged in a net.Dialer Control hook, which
// sees each resolved IP just before connect, so a name that resolves somewhere
// else, or changes its answer between saving settings and using them, is judged
// where it lands.

var (
	errAddressRefused = &Error{Category: CategoryAddressRefused}
	errUseHTTPS       = &Error{Category: CategoryUseHTTPS}

	// The IPv6 form of the EC2 metadata service. fd00::/8 is inside fc00::/7, so
	// it must be refused before the private-range test lets it through.
	ec2MetadataV6 = netip.MustParseAddr("fd00:ec2::254")
)

// checkAddr decides whether a client speaking scheme ("http" or "https") may
// dial ip. It returns nil, errAddressRefused or errUseHTTPS.
//
// Always refused, https or not: link-local (169.254.0.0/16, fe80::/10, which is
// where every cloud's metadata service sits), fd00:ec2::254, the unspecified
// address and multicast. https may reach anything else. Plain http only reaches
// loopback, RFC 1918 private and fc00::/7 unique-local addresses.
func checkAddr(scheme string, ip netip.Addr) error {
	ip = ip.Unmap().WithZone("") // ::ffff:169.254.169.254 is 169.254.169.254
	switch {
	case !ip.IsValid(),
		ip.IsUnspecified(),
		ip.IsMulticast(),
		ip.IsLinkLocalUnicast(),
		ip.IsLinkLocalMulticast(),
		ip == ec2MetadataV6:
		return errAddressRefused
	}
	if scheme == "https" {
		return nil
	}
	if ip.IsLoopback() || ip.IsPrivate() {
		return nil
	}
	return errUseHTTPS
}

// dialControl is the net.Dialer Control hook enforcing checkAddr. address is the
// resolved "ip:port" the dialer is about to connect to.
func dialControl(scheme string) func(network, address string, _ syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return errAddressRefused // an address we cannot read is not one we allow
		}
		return checkAddr(scheme, ap.Addr())
	}
}

// newTransport builds the transport for one client. Proxy is explicitly nil so
// HTTP_PROXY and friends are ignored (credentials never travel through a proxy
// nobody configured for them), and nothing here ever skips certificate
// verification. connectTimeout bounds the dial and the TLS handshake;
// headerTimeout bounds the wait for response headers once the request is sent.
//
// HTTP/1.1 is deliberate: a custom DialContext without ForceAttemptHTTP2 keeps
// net/http off HTTP/2, and that is what we want. S3's API speaks HTTP/1.1, a few
// sequential large transfers gain nothing from multiplexing, and one request per
// connection keeps the no-progress deadline about one stream (ADR-053). Do not
// set ForceAttemptHTTP2.
func newTransport(scheme string, connectTimeout, headerTimeout time.Duration) *http.Transport {
	dialer := &net.Dialer{
		Timeout:   connectTimeout,
		KeepAlive: 30 * time.Second,
		Control:   dialControl(scheme),
	}
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   connectTimeout,
		ResponseHeaderTimeout: headerTimeout,
		DisableCompression:    true, // object bytes arrive exactly as stored
		MaxIdleConns:          2,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       30 * time.Second,
	}
}
