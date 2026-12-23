// Copied from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/sigv4_test.go).
// Unchanged except where "Afloat:" comments or the package's provenance note say otherwise.
// Uruni is not changed by this copy; a fix there is ported by hand (ADR 0007, Q9).

package offsite

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// AWS's published SigV4 examples for S3, "Signature Version 4 examples" in the S3
// API reference. Same key pair, region, bucket and instant in every one.
//
//nolint:gosec // AWS's published documentation key pair, not a credential
const (
	exampleAccess = "AKIAIOSFODNN7EXAMPLE"
	exampleSecret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
)

func exampleTime() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }

func hexSum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestSignRequestAWSExamples(t *testing.T) {
	tests := []struct {
		name          string
		method        string
		rawURL        string
		headers       map[string]string
		body          string
		wantSigned    string
		wantSignature string
	}{
		{
			name:          "GET Object with Range",
			method:        "GET",
			rawURL:        "https://examplebucket.s3.amazonaws.com/test.txt",
			headers:       map[string]string{"Range": "bytes=0-9"},
			wantSigned:    "host;range;x-amz-content-sha256;x-amz-date",
			wantSignature: "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41",
		},
		{
			name:   "PUT Object with a key that needs encoding",
			method: "PUT",
			rawURL: "https://examplebucket.s3.amazonaws.com/test$file.text",
			headers: map[string]string{
				"Date":                "Fri, 24 May 2013 00:00:00 GMT",
				"x-amz-storage-class": "REDUCED_REDUNDANCY",
			},
			body:          "Welcome to Amazon S3.",
			wantSigned:    "date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class",
			wantSignature: "98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd",
		},
		{
			name:          "GET Bucket lifecycle (valueless query parameter)",
			method:        "GET",
			rawURL:        "https://examplebucket.s3.amazonaws.com/?lifecycle",
			wantSigned:    "host;x-amz-content-sha256;x-amz-date",
			wantSignature: "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543",
		},
		{
			name:          "GET Bucket (List Objects) with prefix and max-keys",
			method:        "GET",
			rawURL:        "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J",
			wantSigned:    "host;x-amz-content-sha256;x-amz-date",
			wantSignature: "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, tc.rawURL, nil)
			if err != nil {
				t.Fatal(err)
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			signRequest(req, credentials{exampleAccess, exampleSecret}, "us-east-1", hexSum(tc.body), exampleTime())

			want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request," +
				" SignedHeaders=" + tc.wantSigned + ", Signature=" + tc.wantSignature
			if got := req.Header.Get("Authorization"); got != want {
				t.Fatalf("Authorization\n got: %s\nwant: %s", got, want)
			}
			if got := req.Header.Get("X-Amz-Date"); got != "20130524T000000Z" {
				t.Errorf("x-amz-date = %q", got)
			}
			if got := req.Header.Get("X-Amz-Content-Sha256"); got == "UNSIGNED-PAYLOAD" || got != hexSum(tc.body) {
				t.Errorf("x-amz-content-sha256 = %q, want the real payload hash", got)
			}
		})
	}
}

func TestSignRequestUsesUTCForALocalClock(t *testing.T) {
	zone := time.FixedZone("WIB", 7*3600)
	local := time.Date(2013, 5, 24, 7, 0, 0, 0, zone) // the same instant as 00:00:00Z
	req, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	req.Header.Set("Range", "bytes=0-9")
	signRequest(req, credentials{exampleAccess, exampleSecret}, "us-east-1", hexSum(""), local)
	if !strings.HasSuffix(req.Header.Get("Authorization"), "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41") {
		t.Fatalf("a non-UTC clock changed the signature: %s", req.Header.Get("Authorization"))
	}
}

func TestUriEncode(t *testing.T) {
	tests := []struct {
		in        string
		keepSlash bool
		want      string
	}{
		{"abcXYZ019-_.~", false, "abcXYZ019-_.~"},
		{"a b", false, "a%20b"},
		{"a+b", false, "a%2Bb"},
		{"a/b", false, "a%2Fb"},
		{"a/b", true, "a/b"},
		{"test$file.text", true, "test%24file.text"},
		{"100%", true, "100%25"},
		{"caf\u00e9", true, "caf%C3%A9"},
		{"", true, ""},
	}
	for _, tc := range tests {
		if got := uriEncode(tc.in, tc.keepSlash); got != tc.want {
			t.Errorf("uriEncode(%q, %v) = %q, want %q", tc.in, tc.keepSlash, got, tc.want)
		}
	}
}

func TestCanonicalQuerySortsAndEncodes(t *testing.T) {
	q := url.Values{"prefix": {"a b"}, "list-type": {"2"}, "continuation-token": {"x/y+z=="}}
	want := "continuation-token=x%2Fy%2Bz%3D%3D&list-type=2&prefix=a%20b"
	if got := canonicalQuery(q); got != want {
		t.Errorf("canonicalQuery = %q, want %q", got, want)
	}
	if got := canonicalQuery(nil); got != "" {
		t.Errorf("canonicalQuery(nil) = %q", got)
	}
}
