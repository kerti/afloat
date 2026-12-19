// Package clientip decides which address keys the login and registration rate
// limiters. A forwarding header is only evidence when the host that sent it is
// one the operator vouched for, so the TCP peer is checked first and every
// header is ignored unless the peer is inside AFLOAT_TRUSTED_PROXIES (BOOTSTRAP.md §12,
// #110).
//
// It is a port of Balances' internal/clientip, with two differences. It has no
// `fly` preset (the public demo may need one; not yet). And Parse refuses a /0
// prefix in either family, `::ffff:0:0/96` (0.0.0.0/0 spelled the long way)
// included, which Balances accepts: a /0 typo would trust every peer and hand
// every attacker the choice of rate-limit key, so it is a boot failure here.
//
// The package reads no environment (docs/adr/go/0003): config hands Parse the
// string.
package clientip

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
)

// Trusted is the parsed AFLOAT_TRUSTED_PROXIES setting. The zero value trusts
// nothing: every request is keyed on its TCP peer, which is today's behaviour
// exactly.
type Trusted struct {
	nets []netip.Prefix
}

// Parse reads a AFLOAT_TRUSTED_PROXIES value: a comma-separated list of CIDRs, a bare
// address being a /32 or /128. Blank means trust nothing. An entry that is
// empty, is not an address, or is a /0 prefix is an error that names it.
func Parse(s string) (Trusted, error) {
	var t Trusted
	if strings.TrimSpace(s) == "" {
		return t, nil
	}
	for _, raw := range strings.Split(s, ",") {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			return Trusted{}, fmt.Errorf("AFLOAT_TRUSTED_PROXIES: empty entry in %q", s)
		}
		p, err := parseEntry(entry)
		if err != nil {
			return Trusted{}, fmt.Errorf("AFLOAT_TRUSTED_PROXIES: invalid entry %q (want a CIDR such as 10.0.0.0/8, or a bare IP)", entry)
		}
		if p.Bits() == 0 {
			return Trusted{}, fmt.Errorf("AFLOAT_TRUSTED_PROXIES: entry %q would trust every address; a /0 prefix is refused", entry)
		}
		t.nets = append(t.nets, p)
	}
	return t, nil
}

func parseEntry(entry string) (netip.Prefix, error) {
	if strings.Contains(entry, "/") {
		p, err := netip.ParsePrefix(entry)
		if err != nil {
			return netip.Prefix{}, err
		}
		// An IPv4-mapped prefix (::ffff:10.0.0.0/104) is the IPv4 range spelled
		// the long way; contains unmaps addresses, so unmap the prefix too. This
		// is also what turns ::ffff:0:0/96 into the 0.0.0.0/0 Parse then refuses.
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			return netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96).Masked(), nil
		}
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(entry)
	if err != nil {
		return netip.Prefix{}, err
	}
	a = a.Unmap().WithZone("")
	return netip.PrefixFrom(a, a.BitLen()), nil
}

// Len is the number of trusted entries, for the one line boot logs.
func (t Trusted) Len() int { return len(t.nets) }

func (t Trusted) contains(a netip.Addr) bool {
	for _, p := range t.nets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ClientIP returns the address that keys r, as netip.Addr.String() spells it:
// lowercase, compressed, no zone, IPv4-mapped unmapped, no port, no brackets.
// Every spelling of one address is therefore one key.
//
//   - Peer not trusted (or nothing configured): the peer. No header is read.
//   - Peer trusted: every X-Forwarded-For value (repeated headers and comma
//     lists alike) is walked right to left, skipping trusted hops; the first
//     untrusted address is the client. Forwarded (RFC 7239) is not read.
//
// The walk ends in the peer, not the leftmost entry, when it cannot name an
// untrusted hop. An unparseable entry stops the walk: whatever sits left of it
// is not something we can vouch for, and the peer is a key no caller chooses.
// When every hop is trusted (a client inside a trusted range) the answer is the
// rightmost entry, the one the proxy nearest the app wrote itself, never the
// leftmost, which a caller on a trusted network is free to forge into a fresh
// key per request.
//
// A trusted peer can therefore name itself: a client inside a trusted range
// that sends `X-Forwarded-For: <forged>, <its own address>` is keyed on
// <forged>, because the walk skips its own (trusted) address. That is inherent
// to reading from the right, so the proxy must overwrite, not append to, an
// X-Forwarded-For that arrives from an untrusted client (BOOTSTRAP.md §12).
//
// A RemoteAddr that is not an address at all comes back trimmed and otherwise
// as it was, as it always has; net/http never produces one.
func (t Trusted) ClientIP(r *http.Request) string {
	peer, ok := parsePeer(r.RemoteAddr)
	if !ok {
		return strings.TrimSpace(r.RemoteAddr)
	}
	if !t.contains(peer) {
		return peer.String()
	}

	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	var rightmost netip.Addr
	for i := len(hops) - 1; i >= 0; i-- {
		a, ok := parseHop(hops[i])
		if !ok {
			return peer.String()
		}
		if !t.contains(a) {
			return a.String()
		}
		if !rightmost.IsValid() {
			rightmost = a
		}
	}
	if rightmost.IsValid() {
		return rightmost.String()
	}
	return peer.String()
}

// parsePeer reads RemoteAddr (host:port, or a bare address in tests).
func parsePeer(remote string) (netip.Addr, bool) {
	remote = strings.TrimSpace(remote)
	if ap, err := netip.ParseAddrPort(remote); err == nil {
		return ap.Addr().Unmap().WithZone(""), true
	}
	if a, err := netip.ParseAddr(remote); err == nil {
		return a.Unmap().WithZone(""), true
	}
	return netip.Addr{}, false
}

// parseHop reads one forwarded address. The zone is dropped (a caller varying
// `fe80::1%x` would otherwise mint a new key per request), an IPv4-mapped IPv6
// form collapses to its IPv4, and a port some proxies append is ignored.
func parseHop(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap().WithZone(""), true
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().Unmap().WithZone(""), true
	}
	return netip.Addr{}, false
}
