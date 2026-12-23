// Copied from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/dial_test.go).
// Unchanged except where "Afloat:" comments or the package's provenance note say otherwise.
// Uruni is not changed by this copy; a fix there is ported by hand (ADR 0007, Q9).

package offsite

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"
)

func TestCheckAddr(t *testing.T) {
	refused, useHTTPS := CategoryAddressRefused, CategoryUseHTTPS
	var none Category
	tests := []struct {
		name   string
		scheme string
		addr   string
		want   Category // none = allowed
	}{
		// Always refused, http or https.
		{"https link-local v4 metadata", "https", "169.254.169.254", refused},
		{"http link-local v4 metadata", "http", "169.254.169.254", refused},
		{"https link-local v4 low end", "https", "169.254.0.1", refused},
		{"https link-local v4 high end", "https", "169.254.255.254", refused},
		{"https link-local v6", "https", "fe80::1", refused},
		{"http link-local v6", "http", "fe80::1", refused},
		{"https link-local v6 with zone", "https", "fe80::1%eth0", refused},
		{"https ec2 v6 metadata", "https", "fd00:ec2::254", refused},
		{"http ec2 v6 metadata", "http", "fd00:ec2::254", refused},
		{"https unspecified v4", "https", "0.0.0.0", refused},
		{"http unspecified v4", "http", "0.0.0.0", refused},
		{"https unspecified v6", "https", "::", refused},
		{"https multicast v4", "https", "224.0.0.1", refused},
		{"https multicast v6", "https", "ff02::1", refused},
		{"https link-local multicast v6", "https", "ff02::fb", refused},
		{"http multicast v4", "http", "239.255.255.250", refused},
		// IPv4-mapped IPv6 forms are judged as the IPv4 address they carry.
		{"https mapped metadata", "https", "::ffff:169.254.169.254", refused},
		{"http mapped metadata", "http", "::ffff:169.254.169.254", refused},
		{"https mapped unspecified", "https", "::ffff:0.0.0.0", refused},
		{"http mapped loopback", "http", "::ffff:127.0.0.1", none},
		{"http mapped private", "http", "::ffff:10.1.2.3", none},
		{"http mapped public", "http", "::ffff:8.8.8.8", useHTTPS},
		{"https mapped public", "https", "::ffff:8.8.8.8", none},

		// https reaches anything else, including private and loopback.
		{"https public v4", "https", "93.184.216.34", none},
		{"https public v6", "https", "2606:4700:4700::1111", none},
		{"https loopback", "https", "127.0.0.1", none},
		{"https private", "https", "192.168.1.5", none},

		// Plain http: loopback, RFC 1918 and fc00::/7 only.
		{"http loopback v4", "http", "127.0.0.1", none},
		{"http loopback v4 other", "http", "127.8.9.10", none},
		{"http loopback v6", "http", "::1", none},
		{"http 10/8", "http", "10.0.0.5", none},
		{"http 172.16/12 low", "http", "172.16.0.1", none},
		{"http 172.16/12 high", "http", "172.31.255.255", none},
		{"http 192.168/16", "http", "192.168.1.5", none},
		{"http unique-local fc00", "http", "fc00::1", none},
		{"http unique-local fd", "http", "fd12:3456:789a::1", none},
		{"http just outside 172.16/12", "http", "172.32.0.1", useHTTPS},
		{"http just below 172.16/12", "http", "172.15.255.255", useHTTPS},
		{"http just outside 192.168/16", "http", "192.169.0.1", useHTTPS},
		{"http just outside 10/8", "http", "11.0.0.1", useHTTPS},
		{"http public v4", "http", "8.8.8.8", useHTTPS},
		{"http public v6", "http", "2606:4700:4700::1111", useHTTPS},
		{"http CGNAT is not private", "http", "100.64.0.1", useHTTPS},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := checkAddr(tc.scheme, netip.MustParseAddr(tc.addr))
			if tc.want == none {
				if err != nil {
					t.Fatalf("checkAddr(%s, %s) = %v, want allowed", tc.scheme, tc.addr, err)
				}
				return
			}
			var e *Error
			if !errors.As(err, &e) || e.Category != tc.want {
				t.Fatalf("checkAddr(%s, %s) = %v, want category %s", tc.scheme, tc.addr, err, tc.want)
			}
		})
	}
}

func TestCheckAddrInvalidIsRefused(t *testing.T) {
	var e *Error
	if err := checkAddr("https", netip.Addr{}); !errors.As(err, &e) || e.Category != CategoryAddressRefused {
		t.Fatalf("zero Addr = %v, want address refused", err)
	}
}

func TestDialControlParsesTheResolvedAddress(t *testing.T) {
	tests := []struct {
		scheme, address string
		want            Category
	}{
		{"http", "127.0.0.1:9000", ""},
		{"http", "[::1]:9000", ""},
		{"http", "10.0.0.5:9000", ""},
		{"http", "93.184.216.34:80", CategoryUseHTTPS},
		{"https", "93.184.216.34:443", ""},
		{"https", "169.254.169.254:443", CategoryAddressRefused},
		{"https", "[fe80::1%eth0]:443", CategoryAddressRefused},
		{"https", "[::ffff:169.254.169.254]:443", CategoryAddressRefused},
		{"https", "example.com:443", CategoryAddressRefused}, // not a resolved address: never allowed
		{"https", "garbage", CategoryAddressRefused},
	}
	for _, tc := range tests {
		err := dialControl(tc.scheme)("tcp", tc.address, nil)
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s %s: %v, want allowed", tc.scheme, tc.address, err)
			}
			continue
		}
		var e *Error
		if !errors.As(err, &e) || e.Category != tc.want {
			t.Errorf("%s %s: %v, want %s", tc.scheme, tc.address, err, tc.want)
		}
	}
}

func TestTransportPolicy(t *testing.T) {
	tr := newTransport("https", time.Second, time.Second)
	if tr.Proxy != nil {
		t.Error("Proxy must be nil: HTTP_PROXY and friends are ignored")
	}
	if tr.TLSClientConfig != nil && tr.TLSClientConfig.InsecureSkipVerify {
		t.Error("certificate verification must never be skipped")
	}
	if tr.DialContext == nil {
		t.Error("DialContext must carry the Control hook")
	}
}

// The hook is installed on a real client's dialler: a request to an address the
// policy refuses fails before any packet is sent, with the policy's own error.
// (Control runs after the socket exists and before connect, so these need no
// network.)
func TestClientDialsThroughThePolicy(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		want     Category
	}{
		{"metadata over http", "http://169.254.169.254", CategoryAddressRefused},
		{"metadata over https", "https://169.254.169.254", CategoryAddressRefused},
		{"unspecified over https", "https://0.0.0.0", CategoryAddressRefused},
		{"public over http", "http://8.8.8.8", CategoryUseHTTPS},
		{"mapped metadata over http", "http://[::ffff:169.254.169.254]", CategoryAddressRefused},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(Config{Endpoint: tc.endpoint, Bucket: "backups", Region: "r", PathStyle: true, AccessKey: "a", SecretKey: "s"})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err = c.List(ctx, ListOptions{MaxKeys: 1})
			var e *Error
			if !errors.As(err, &e) || e.Category != tc.want {
				t.Fatalf("List = %v, want category %s", err, tc.want)
			}
			if e.Op != opList {
				t.Errorf("Op = %q, want %q", e.Op, opList)
			}
			_, err = c.Get(ctx, "k")
			if !errors.As(err, &e) || e.Category != tc.want {
				t.Fatalf("Get = %v, want category %s", err, tc.want)
			}
		})
	}
}
