// Copied from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/errors.go).
// Unchanged except where "Afloat:" comments or the package's provenance note say otherwise.
// Uruni is not changed by this copy; a fix there is ported by hand (ADR 0007, Q9).

package offsite

import (
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Category is what the UI and the logs say about a failure. It is deliberately
// coarse: the Member is told what to look at, never what the provider wrote.
type Category string

// The categories. Each is stable text: logs and the UI key off it.
const (
	CategoryCannotConnect  Category = "cannot_connect"  // no route, DNS, TLS, timeout, stall
	CategoryAddressRefused Category = "address_refused" // the dialled address is never allowed
	CategoryUseHTTPS       Category = "use_https"       // plain http to an address that is not private
	CategoryAccessDenied   Category = "access_denied"   // bad key, bad secret, or a missing permission
	CategoryBucketMissing  Category = "bucket_missing"
	CategoryWrongRegion    Category = "wrong_region"
	CategoryClockSkew      Category = "clock_skew"
	CategoryNotFound       Category = "not_found" // the object does not exist
	// CategoryBadPassphrase is the connection test's own: the object came back and
	// the stored passphrase does not open it.
	CategoryBadPassphrase Category = "bad_passphrase"
	CategoryOther         Category = "other"
)

var categoryText = map[Category]string{
	CategoryCannotConnect:  "cannot connect",
	CategoryAddressRefused: "address refused",
	CategoryUseHTTPS:       "plain http is only allowed to a private address, use https",
	CategoryAccessDenied:   "access denied",
	CategoryBucketMissing:  "bucket missing",
	CategoryWrongRegion:    "wrong region",
	CategoryClockSkew:      "clock skew",
	CategoryNotFound:       "object not found",
	CategoryBadPassphrase:  "bad passphrase",
	CategoryOther:          "request failed",
}

// ErrStalled is the cause of a request cancelled because no byte moved for the
// no-progress window.
var ErrStalled = errors.New("no data moved within the no-progress window")

// Error is the one error type this package returns for a failed call. Its text
// holds the operation, the category, the numeric status and the S3 error Code
// (restricted to a short alphanumeric token), and for a transport failure the
// network error. It never holds the provider's Message or body, a credential or a
// signed header, so it is safe to log and to show as a category.
type Error struct {
	Op       string   // PutObject, GetObject, ListObjectsV2
	Category Category // what to tell the Member
	Status   int      // HTTP status, 0 when the request never got an answer
	Code     string   // S3 <Code>, empty when absent or not a plain token
	Err      error    // transport cause only, never derived from a response body
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("offsite")
	if e.Op != "" {
		b.WriteString(": " + e.Op)
	}
	text, ok := categoryText[e.Category]
	if !ok {
		text = categoryText[CategoryOther]
	}
	b.WriteString(": " + text)
	if e.Status != 0 {
		b.WriteString(" (status " + strconv.Itoa(e.Status))
		if e.Code != "" {
			b.WriteString(", code " + e.Code)
		}
		b.WriteString(")")
	} else if e.Code != "" {
		b.WriteString(" (code " + e.Code + ")")
	}
	if e.Err != nil {
		b.WriteString(": " + e.Err.Error())
	}
	return b.String()
}

func (e *Error) Unwrap() error { return e.Err }

// codeToken is what an S3 Code looks like. A provider-supplied value that is
// anything else is dropped rather than echoed.
var codeToken = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// s3ErrorBody is the only part of an S3 error document that is ever decoded:
// Message and every other element are not even read into memory.
type s3ErrorBody struct {
	Code   string `xml:"Code"`
	Region string `xml:"Region"`
}

const maxErrorBody = 64 << 10

// statusError turns a non-2xx response into an *Error and drains nothing else.
func statusError(op string, resp *http.Response) *Error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	var doc s3ErrorBody
	_ = xml.Unmarshal(raw, &doc) // a body that is not S3 XML just yields no code
	code := doc.Code
	if !codeToken.MatchString(code) {
		code = ""
	}
	hasRegion := strings.TrimSpace(doc.Region) != "" || resp.Header.Get("X-Amz-Bucket-Region") != ""
	return &Error{
		Op:       op,
		Category: categorize(op, resp.StatusCode, code, hasRegion),
		Status:   resp.StatusCode,
		Code:     code,
	}
}

func categorize(op string, status int, code string, regionHint bool) Category {
	switch code {
	case "AccessDenied", "InvalidAccessKeyId", "SignatureDoesNotMatch", "AllAccessDisabled",
		"AccountProblem", "InvalidSecurity", "ExpiredToken", "InvalidToken", "NotSignedUp":
		return CategoryAccessDenied
	case "NoSuchBucket":
		return CategoryBucketMissing
	case "NoSuchKey":
		return CategoryNotFound
	case "RequestTimeTooSkewed":
		return CategoryClockSkew
	case "AuthorizationHeaderMalformed":
		if regionHint {
			return CategoryWrongRegion
		}
		return CategoryOther
	case "PermanentRedirect", "IllegalLocationConstraintException", "InvalidRegionName":
		return CategoryWrongRegion
	}
	switch {
	case status >= 300 && status < 400 && regionHint:
		return CategoryWrongRegion
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return CategoryAccessDenied
	case status == http.StatusNotFound && op == opGet:
		return CategoryNotFound
	case status == http.StatusNotFound:
		// With no S3 Code, a 404 on a write or a listing can only be the bucket: only
		// a read can ask for an object that is not there.
		return CategoryBucketMissing
	}
	return CategoryOther
}

// CategoryOf is what to tell the Member about err from a call through this
// package: the category of an *Error, bad_passphrase for ErrWrongPassphrase, and
// other for anything else (a damaged file, a local failure).
func CategoryOf(err error) Category {
	var e *Error
	switch {
	case errors.As(err, &e):
		if _, known := categoryText[e.Category]; known {
			return e.Category
		}
	case errors.Is(err, ErrWrongPassphrase):
		return CategoryBadPassphrase
	}
	return CategoryOther
}
