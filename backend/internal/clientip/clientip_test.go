package clientip_test

import (
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/clientip"
)

const dockerRanges = "172.16.0.0/12,192.168.0.0/16"

// request builds a request from remoteAddr carrying the given X-Forwarded-For
// values, each one header line, so repeated headers are expressible.
func request(remoteAddr string, xff ...string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/auth/local/login", nil)
	req.RemoteAddr = remoteAddr
	for _, v := range xff {
		req.Header.Add("X-Forwarded-For", v)
	}
	return req
}

func TestParse(t *testing.T) {
	valid := []struct {
		name  string
		in    string
		count int
	}{
		{"blank trusts nothing", "", 0},
		{"whitespace only trusts nothing", "  \t ", 0},
		{"one CIDR", "172.16.0.0/12", 1},
		{"two CIDRs", dockerRanges, 2},
		{"bare IPv4", "172.18.0.2", 1},
		{"bare IPv6", "fd00::2", 1},
		{"IPv6 CIDR", "fd00::/8", 1},
		{"IPv4-mapped prefix", "::ffff:10.0.0.0/104", 1},
		{"IPv4-mapped bare address", "::ffff:172.18.0.2", 1},
		{"whitespace around entries", "  172.16.0.0/12 ,\t192.168.0.0/16  ", 2},
		{"a host bit set is masked, not refused", "172.18.0.2/12", 1},
		{"/1 is not /0", "128.0.0.0/1", 1},
		{"/32 and /128", "10.0.0.1/32,fd00::1/128", 2},
	}
	for _, c := range valid {
		t.Run(c.name, func(t *testing.T) {
			got, err := clientip.Parse(c.in)
			if err != nil {
				t.Fatalf("Parse(%q): %v", c.in, err)
			}
			if got.Len() != c.count {
				t.Errorf("Len = %d, want %d", got.Len(), c.count)
			}
		})
	}

	invalid := []struct {
		name string
		in   string
		// names is the entry the error must name.
		names string
	}{
		{"garbage", "not-an-ip", "not-an-ip"},
		{"garbage after a valid entry", "172.16.0.0/12, nope", "nope"},
		{"empty entry in the middle", "172.16.0.0/12,,192.168.0.0/16", ""},
		{"trailing comma", "172.16.0.0/12,", ""},
		{"leading comma", ",172.16.0.0/12", ""},
		{"/33 on IPv4", "10.0.0.0/33", "10.0.0.0/33"},
		{"/129 on IPv6", "fd00::/129", "fd00::/129"},
		{"negative prefix length", "10.0.0.0/-1", "10.0.0.0/-1"},
		{"a port", "10.0.0.1:80", "10.0.0.1:80"},
		{"the preset Balances has is not here", "fly", "fly"},
		{"IPv4 /0", "0.0.0.0/0", "0.0.0.0/0"},
		{"IPv6 /0", "::/0", "::/0"},
		{"IPv4-mapped /96, which is 0.0.0.0/0", "::ffff:0:0/96", "::ffff:0:0/96"},
		{"IPv4-mapped /0", "::ffff:0:0/0", "::ffff:0:0/0"},
		{"an IPv4 /0 spelled with host bits", "10.1.2.3/0", "10.1.2.3/0"},
		{"a /0 after a valid entry", "172.16.0.0/12,0.0.0.0/0", "0.0.0.0/0"},
	}
	for _, c := range invalid {
		t.Run(c.name, func(t *testing.T) {
			got, err := clientip.Parse(c.in)
			if err == nil {
				t.Fatalf("Parse(%q) accepted it", c.in)
			}
			if got.Len() != 0 {
				t.Errorf("a refused list still carries %d entries", got.Len())
			}
			if !strings.Contains(err.Error(), c.names) {
				t.Errorf("error %q does not name %q", err, c.names)
			}
		})
	}
}

func TestClientIP(t *testing.T) {
	cases := []struct {
		name    string
		trusted string
		remote  string
		xff     []string
		want    string
	}{
		// Nothing trusted: the peer keys the request, whatever the header says.
		{"empty list ignores a forged XFF", "", "203.0.113.9:1234", []string{"198.51.100.1"}, "203.0.113.9"},
		{"empty list, no header", "", "203.0.113.9:1234", nil, "203.0.113.9"},
		{"empty list, IPv6 peer", "", "[2001:db8::9]:1234", []string{"198.51.100.1"}, "2001:db8::9"},

		// Untrusted peer under a list: a forged header changes nothing.
		{"untrusted peer, forged XFF", dockerRanges, "203.0.113.9:1234", []string{"198.51.100.1"}, "203.0.113.9"},
		{"untrusted peer, a fresh forged value is the same key", dockerRanges, "203.0.113.9:5555", []string{"198.51.100.99"}, "203.0.113.9"},
		{"untrusted peer, forged trusted hop", dockerRanges, "203.0.113.9:1234", []string{"172.18.0.2"}, "203.0.113.9"},

		// Trusted peer, one proxy: the hop it appended is the client.
		{"one proxy", dockerRanges, "172.18.0.2:4000", []string{"198.51.100.5"}, "198.51.100.5"},
		{"one proxy, forged leftmost ignored", dockerRanges, "172.18.0.2:4000", []string{"6.6.6.6, 198.51.100.5"}, "198.51.100.5"},
		{"forged entry on a second header line is to the left", dockerRanges, "172.18.0.2:4000", []string{"6.6.6.6", "198.51.100.5"}, "198.51.100.5"},

		// Two trusted proxies: skip both, land on the real client.
		{"two proxies, one header", "10.0.0.0/8,172.16.0.0/12", "172.18.0.2:1", []string{"198.51.100.5, 10.1.1.1"}, "198.51.100.5"},
		{"two proxies over repeated headers", "10.0.0.0/8,172.16.0.0/12", "172.18.0.2:1", []string{"6.6.6.6", "198.51.100.5", "10.1.1.1"}, "198.51.100.5"},
		{"forged leftmost entries before the real client", "10.0.0.0/8,172.16.0.0/12", "172.18.0.2:1", []string{"6.6.6.6, 7.7.7.7, 198.51.100.5, 10.1.1.1"}, "198.51.100.5"},
		{"bare IP proxies", "172.18.0.2,10.1.1.1", "172.18.0.2:1", []string{"198.51.100.5, 10.1.1.1"}, "198.51.100.5"},
		{"evil, real", dockerRanges, "172.18.0.2:4000", []string{"evil, 198.51.100.5"}, "198.51.100.5"},

		// The walk cannot name an untrusted hop.
		{"a peer inside a trusted range can name itself whatever it likes", dockerRanges, "192.168.1.50:4000", []string{"6.6.6.6, 192.168.1.50"}, "6.6.6.6"},
		{"trusted peer, no XFF", dockerRanges, "172.18.0.2:4000", nil, "172.18.0.2"},
		{"rule 2: every hop trusted gives the rightmost, not the forgeable leftmost", dockerRanges, "172.18.0.2:4000", []string{"192.168.1.50, 192.168.9.9"}, "192.168.9.9"},
		{"rule 2 across repeated headers", dockerRanges, "172.18.0.2:4000", []string{"192.168.1.50", "192.168.9.9"}, "192.168.9.9"},
		{"a LAN client behind one proxy", dockerRanges, "172.18.0.2:4000", []string{"192.168.1.50"}, "192.168.1.50"},
		{"rule 1: an unparseable rightmost hop stops the walk at the peer", dockerRanges, "172.18.0.2:4000", []string{"198.51.100.5, not-an-ip"}, "172.18.0.2"},
		{"rule 1: an unparseable hop after a trusted one", dockerRanges, "172.18.0.2:4000", []string{"198.51.100.5, junk, 192.168.1.1"}, "172.18.0.2"},
		{"garbage left of a real client is never reached", dockerRanges, "172.18.0.2:4000", []string{"not-an-ip, 198.51.100.5"}, "198.51.100.5"},
		{"an empty hop stops the walk", dockerRanges, "172.18.0.2:4000", []string{"198.51.100.5, "}, "172.18.0.2"},
		{"all garbage", dockerRanges, "172.18.0.2:4000", []string{"unknown"}, "172.18.0.2"},
		{"a bracketed hop with no port is not an address", dockerRanges, "172.18.0.2:4000", []string{"[2001:db8::7]"}, "172.18.0.2"},

		// Spellings collapse to one canonical key.
		{"IPv4-mapped trusted peer is matched as IPv4", "172.16.0.0/12", "[::ffff:172.18.0.2]:4000", []string{"198.51.100.5"}, "198.51.100.5"},
		{"IPv4-mapped untrusted peer keys as IPv4", "172.16.0.0/12", "[::ffff:203.0.113.9]:4000", []string{"198.51.100.5"}, "203.0.113.9"},
		{"IPv4-mapped client hop keys as IPv4", dockerRanges, "172.18.0.2:4000", []string{"::ffff:198.51.100.5"}, "198.51.100.5"},
		{"IPv4-mapped prefix in the list", "::ffff:172.16.0.0/108", "172.18.0.2:4000", []string{"198.51.100.5"}, "198.51.100.5"},
		{"IPv6 client", dockerRanges, "172.18.0.2:4000", []string{"2001:db8::7"}, "2001:db8::7"},
		{"IPv6 client, uppercase", dockerRanges, "172.18.0.2:4000", []string{"2001:DB8::AB"}, "2001:db8::ab"},
		{"IPv6 client, uncompressed", dockerRanges, "172.18.0.2:4000", []string{"2001:0db8:0000:0000:0000:0000:0000:0007"}, "2001:db8::7"},
		{"IPv6 peer in an IPv6 CIDR", "fd00::/8", "[fd00::2]:4000", []string{"2001:db8::7"}, "2001:db8::7"},
		{"zone on a client hop is dropped", dockerRanges, "172.18.0.2:4000", []string{"fe80::1%eth0"}, "fe80::1"},
		{"zone on the peer is dropped", "", "[fe80::1%eth0]:4000", nil, "fe80::1"},
		{"port on a client hop is dropped", dockerRanges, "172.18.0.2:4000", []string{"198.51.100.5:6000"}, "198.51.100.5"},
		{"bracketed IPv6 with a port on a hop", dockerRanges, "172.18.0.2:4000", []string{"[2001:db8::7]:6000"}, "2001:db8::7"},
		{"RemoteAddr without a port", dockerRanges, "203.0.113.9", nil, "203.0.113.9"},
		{"whitespace around a hop", dockerRanges, "172.18.0.2:4000", []string{"  198.51.100.5  "}, "198.51.100.5"},

		// A RemoteAddr that is no address is returned trimmed, never a header.
		{"unparseable RemoteAddr", dockerRanges, "not-an-address", []string{"198.51.100.5"}, "not-an-address"},
		{"empty RemoteAddr", dockerRanges, "", []string{"198.51.100.5"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			trusted, err := clientip.Parse(c.trusted)
			if err != nil {
				t.Fatalf("Parse(%q): %v", c.trusted, err)
			}
			if got := trusted.ClientIP(request(c.remote, c.xff...)); got != c.want {
				t.Errorf("ClientIP = %q, want %q", got, c.want)
			}
		})
	}
}

// Only X-Forwarded-For is read. Forwarded (RFC 7239) and X-Real-IP from a
// trusted peer name nothing: the answer is the peer.
func TestOtherForwardingHeadersAreNotRead(t *testing.T) {
	trusted, err := clientip.Parse(dockerRanges)
	if err != nil {
		t.Fatal(err)
	}
	req := request("172.18.0.2:4000")
	req.Header.Set("Forwarded", "for=198.51.100.5;proto=https")
	req.Header.Set("X-Real-IP", "198.51.100.6")
	if got := trusted.ClientIP(req); got != "172.18.0.2" {
		t.Errorf("ClientIP = %q, want the peer: Forwarded and X-Real-IP are not read", got)
	}

	// With X-Forwarded-For present, those two still change nothing.
	req.Header.Add("X-Forwarded-For", "198.51.100.7")
	if got := trusted.ClientIP(req); got != "198.51.100.7" {
		t.Errorf("ClientIP = %q, want the X-Forwarded-For hop", got)
	}
}

func TestZeroValueTrustsNothing(t *testing.T) {
	var zero clientip.Trusted
	if got := zero.ClientIP(request("172.18.0.2:1", "198.51.100.5")); got != "172.18.0.2" {
		t.Errorf("zero value read a header: %q", got)
	}
}

// randomAddr is a random IPv4 or IPv6 address.
func randomAddr(rng *rand.Rand) netip.Addr {
	if rng.Intn(2) == 0 {
		var b [4]byte
		rng.Read(b[:])
		return netip.AddrFrom4(b)
	}
	var b [16]byte
	rng.Read(b[:])
	return netip.AddrFrom16(b)
}

// randomJunk is a header value an attacker might send: an address in some
// spelling, or something that is not one.
func randomJunk(rng *rand.Rand) string {
	switch rng.Intn(6) {
	case 0:
		return randomAddr(rng).String()
	case 1:
		return strings.ToUpper(randomAddr(rng).String())
	case 2:
		return netip.AddrPortFrom(randomAddr(rng), uint16(rng.Intn(65536))).String()
	case 3:
		return "::ffff:" + netip.AddrFrom4([4]byte{byte(rng.Intn(256)), byte(rng.Intn(256)), 1, 1}).String()
	case 4:
		return randomAddr(rng).String() + "%eth" + string(rune('0'+rng.Intn(10)))
	default:
		return []string{"", "unknown", "evil", "[::1]", "1.2.3", ",,", "172.18.0.2"}[rng.Intn(7)]
	}
}

// Property (a): for any peer outside the list and any X-Forwarded-For, the
// answer is the peer's canonical address and nothing the caller sent.
func TestPropertyUntrustedPeerIgnoresEveryHeader(t *testing.T) {
	trusted, err := clientip.Parse("172.16.0.0/12,192.168.0.0/16,fd00::/8")
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(110))
	checked := 0
	for range 5000 {
		peer := randomAddr(rng)
		if p := peer; p.Is4() && (p.As4()[0] == 172 && p.As4()[1]&0xf0 == 16 || p.As4()[0] == 192 && p.As4()[1] == 168) || p.Is6() && p.As16()[0] == 0xfd {
			continue
		}
		var lines []string
		for range rng.Intn(4) {
			var hops []string
			for range 1 + rng.Intn(4) {
				hops = append(hops, randomJunk(rng))
			}
			lines = append(lines, strings.Join(hops, ", "))
		}
		remote := netip.AddrPortFrom(peer, uint16(1+rng.Intn(65535))).String()
		if got := trusted.ClientIP(request(remote, lines...)); got != peer.Unmap().String() {
			t.Fatalf("peer %s with XFF %q keyed as %q, want %q", remote, lines, got, peer.Unmap())
		}
		checked++
	}
	if checked < 4000 {
		t.Fatalf("only %d cases reached the property; the generator is skipping too much", checked)
	}
}

// spellings is every way a test can write one address.
func spellings(a netip.Addr) []string {
	out := []string{a.String(), strings.ToUpper(a.String())}
	if a.Is4() {
		out = append(out, "::ffff:"+a.String(), netip.AddrPortFrom(a, 4242).String())
	} else {
		out = append(out, netip.AddrPortFrom(a, 4242).String(), a.StringExpanded(), strings.ToUpper(a.StringExpanded()), a.String()+"%eth0")
	}
	return out
}

// Property (b): any two spellings of one address, arriving through a trusted
// peer, are one key.
func TestPropertySpellingsOfOneAddressAreOneKey(t *testing.T) {
	trusted, err := clientip.Parse("172.16.0.0/12")
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(111))
	for range 2000 {
		a := randomAddr(rng)
		if a.Is4() && a.As4()[0] == 172 && a.As4()[1]&0xf0 == 16 {
			continue
		}
		var first string
		for _, s := range spellings(a) {
			got := trusted.ClientIP(request("172.18.0.2:4000", s))
			if first == "" {
				first = got
			}
			if got != first || got != a.String() {
				t.Fatalf("%s as %q keyed as %q, want %q", a, s, got, a.String())
			}
		}
	}
}
