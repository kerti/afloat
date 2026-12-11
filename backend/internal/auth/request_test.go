package auth

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// #70: the storage rule for sessions.user_agent, in order - fold HTAB to SP
// and trim SP/HTAB from both ends, absent/empty is NULL (#32 item 4,
// unchanged), not-valid-UTF-8 is NULL (a stored invalid header used to fail
// the whole login under PostgreSQL with a 500), otherwise truncated to 512 Unicode
// code points on a code point boundary. The obs-fold-specific rows (a real
// fold's CRLF, which cannot be sent through this function directly) are
// obs_fold_test.go's.
func TestSanitizeUserAgent(t *testing.T) {
	longEmoji := strings.Repeat("a", 511) + "💚" + "a" // 513 code points, multibyte at the cut

	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"empty is empty (nullString turns this into NULL)", "", ""},
		{"ordinary ASCII passes through", "conformance/1.0", "conformance/1.0"},
		{"valid multibyte UTF-8 passes through", "Afloat — test 🔐", "Afloat — test 🔐"},
		{"lone continuation byte 0x85 is invalid UTF-8", "x\x85y", ""},
		{"overlong encoding C0 AF is invalid UTF-8", "x\xc0\xafy", ""},
		{"a truncated 3-byte sequence is invalid UTF-8", "x\xe2\x80y", ""},
		{"a lone 0xFF is invalid UTF-8", "x\xffy", ""},
		{"Latin-1 'café' (not UTF-8) is invalid UTF-8", "caf\xe9", ""},
		{"valid text with one invalid byte is invalid UTF-8 as a whole", "abc\x85def", ""},
		{"a UTF-8-encoded lone high surrogate (U+D800) is invalid UTF-8", "x\xed\xa0\x80y", ""},
		{"a UTF-8-encoded lone low surrogate (U+DFFF) is invalid UTF-8", "x\xed\xbf\xbfy", ""},
		{"a code point past U+10FFFF is invalid UTF-8", "x\xf4\x90\x80\x80y", ""},
		{"a pre-RFC-3629 5-byte form is invalid UTF-8", "x\xf8\x88\x80\x80\x80y", ""},
		{"a pre-RFC-3629 6-byte form is invalid UTF-8", "x\xfc\x84\x80\x80\x80\x80y", ""},
		{"an internal tab is folded to a space", "before\tafter", "before after"},
		{"leading and trailing spaces are trimmed", "  padded  ", "padded"},
		{"a leading tab is trimmed like a space", "\tpadded", "padded"},
		{"511 code points is untouched", strings.Repeat("a", 511), strings.Repeat("a", 511)},
		{
			"512 code points, multibyte at the boundary, is untouched",
			strings.Repeat("a", 511) + "💚",
			strings.Repeat("a", 511) + "💚",
		},
		{
			"513 code points, multibyte astride the cut, truncates to 512 without splitting it",
			longEmoji,
			strings.Repeat("a", 511) + "💚",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitizeUserAgent(tc.raw)
			if got != tc.want {
				t.Errorf("sanitizeUserAgent(%q) = %q, want %q", tc.raw, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Errorf("sanitizeUserAgent(%q) = %q, which is not valid UTF-8", tc.raw, got)
			}
			if n := utf8.RuneCountInString(got); n > maxUserAgentCodePoints {
				t.Errorf("sanitizeUserAgent(%q) has %d code points, want at most %d", tc.raw, n, maxUserAgentCodePoints)
			}
		})
	}
}

// An IPv4 address keys as itself; an IPv6 one as its /64 in the `<prefix>/64`
// spelling, which no bare address can be mistaken for (#110).
func TestIPKeyPart(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7":                      "203.0.113.7",
		"::ffff:203.0.113.7":               "203.0.113.7",
		"2001:db8:1:2:aaaa:bbbb:cccc:dddd": "2001:db8:1:2::/64",
		"2001:DB8:1:2::1":                  "2001:db8:1:2::/64",
		"2001:db8:1:2::1%eth0":             "2001:db8:1:2::/64",
		"::1":                              "::/64",
		// Not an address at all (net/http never produces one): left alone.
		"not-an-address": "not-an-address",
		"":               "",
	} {
		if got := ipKeyPart(in); got != want {
			t.Errorf("ipKeyPart(%q) = %q, want %q", in, got, want)
		}
	}
}
