// Copied from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/offsite.go).
// Unchanged except where "Afloat:" comments or the package's provenance note say otherwise.
// Uruni is not changed by this copy; a fix there is ported by hand (ADR 0007, Q9).

// Package offsite is the transport for Afloat's off-site Backups (ADR 0007; Uruni's ADR-053): a
// small S3 client built on net/http and a hand-written SigV4 signer, with no AWS
// SDK. It imports nothing else from Afloat or from Uruni.
//
// It makes three calls and no others: PutObject, GetObject and ListObjectsV2.
// Where it may connect is decided on the address actually dialled (dial.go), so
// the client cannot be turned against the host's own network.
//
// age.go is the other half: encryption and decryption of the dump (filippo.io/age,
// a passphrase recipient only), with the one process-wide scrypt slot.
package offsite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	opPut  = "PutObject"
	opGet  = "GetObject"
	opList = "ListObjectsV2"

	// DefaultHeaderTimeout is how long to wait for response headers once a request
	// is sent, and for connecting and the TLS handshake.
	DefaultHeaderTimeout = 30 * time.Second
	// DefaultStallTimeout is the no-progress window: a request or response body
	// that moves no byte for this long is cancelled. It measures progress, not the
	// clock, so a slow healthy upload is never killed and a dead one never hangs.
	DefaultStallTimeout = time.Minute

	maxListPageBytes = 8 << 20
	maxListPages     = 100000
	maxListKeys      = 1000000 // total objects one List may return
)

// ErrInvalidKey is the cause of an *Error returned for an object key that is empty,
// starts with "/", or has an empty, "." or ".." path segment. Some S3-compatible
// servers and every proxy in front of them normalise such paths, which would make
// the signed path differ from the one the server acts on.
var ErrInvalidKey = errors.New("invalid object key")

// Store is the seam the rest of the app depends on and tests fake. Client is its
// only real implementation.
//
// There is no DeleteObject here, and there never is one: the app never deletes
// anything remote, so the credentials it is given need only put, get and list and
// a stolen server cannot ask the bucket to destroy the backups. The bucket's own
// lifecycle rule prunes (ADR-053, "Remote retention").
type Store interface {
	// Put uploads one object in a single PUT. size is the exact length of body and
	// sha256Hex its lowercase hex SHA-256; both must be known before the first byte
	// is sent, which is why the caller streams from a file.
	Put(ctx context.Context, key string, body io.ReaderAt, size int64, sha256Hex string) error
	// Get opens an object for streaming. The caller must Close the body: Close is
	// what releases the request's context and connection, and a body that is never
	// closed leaks both. The no-progress deadline only runs while a Read is blocked,
	// so a caller may hold the open body between reads (for example while queued
	// for something else) without it being cancelled.
	Get(ctx context.Context, key string) (*Object, error)
	// List returns objects under opts.Prefix, see ListOptions.
	List(ctx context.Context, opts ListOptions) ([]ObjectInfo, error)
}

// Object is an opened remote object.
type Object struct {
	Body io.ReadCloser
	Size int64 // Content-Length, -1 when the server did not say
}

// ObjectInfo is one listing entry.
type ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// ListOptions narrows a listing. With MaxKeys <= 0 every page is fetched by
// following continuation tokens. With MaxKeys > 0 exactly one request is made
// with that max-keys and at most that many objects come back, which is what a
// one-key connection test needs (it must not walk a whole bucket).
//
// Afloat: Accept and Limit are additions. A bucket is untrusted input to a reader
// (a listing that ignores the prefix, or a writer who fills the bucket), so the
// caller can say which objects it keeps, and List keeps only those as the pages
// arrive instead of holding every key until the end; Limit bounds how many keys
// one listing may even look at.
type ListOptions struct {
	Prefix  string
	MaxKeys int
	// Accept, when set, is asked of every listed object as its page arrives, and
	// only an object it accepts is kept: what List returns, and what it holds in
	// memory, is what Accept let through. It is called on one goroutine, in
	// listing order, and must not keep or change the object's key.
	Accept func(ObjectInfo) bool
	// Limit, when > 0, is the most keys a listing with MaxKeys <= 0 may read, kept
	// or not, before it fails as a listing too large; it replaces the default of
	// one million and cannot raise it.
	Limit int
}

// Config describes one bucket. The endpoint's scheme decides http or https.
type Config struct {
	Endpoint  string // e.g. https://s3.eu-central-003.backblazeb2.com or http://10.0.0.5:9000
	Bucket    string
	Region    string // the signing region; "auto" for R2
	PathStyle bool   // https://endpoint/bucket/key instead of https://bucket.endpoint/key
	AccessKey string
	SecretKey string

	// HeaderTimeout and StallTimeout default to the package constants; tests inject
	// small ones. Now defaults to time.Now and is injected for signing tests.
	HeaderTimeout time.Duration
	StallTimeout  time.Duration
	Now           func() time.Time
}

// Client implements Store over net/http. It is safe for concurrent use.
type Client struct {
	cfg      Config
	scheme   string
	host     string // endpoint host[:port]
	cred     credentials
	http     *http.Client
	stall    time.Duration
	nowFunc  func() time.Time
	emptySum string
	maxKeys  int // total-object cap for List, maxListKeys unless a test lowers it
}

var _ Store = (*Client)(nil)

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// Messages for the shape checks, shared by New and Settings.Validate so the two
// cannot drift apart.
var (
	errEndpointShape   = errors.New("offsite: endpoint must be an http:// or https:// address")
	errEndpointExtras  = errors.New("offsite: endpoint must be a scheme and host only")
	errBucketShape     = errors.New("offsite: bucket name is not a valid bucket name")
	errRegionRequired  = errors.New("offsite: region is required")
	errKeysRequired    = errors.New("offsite: access key and secret key are required")
	errKeysShape       = errors.New("offsite: access key and secret key must not contain spaces or control characters")
	errIPNeedsPathForm = errors.New("offsite: an IP-address endpoint needs path-style addressing")
)

// parseEndpoint is the endpoint rule: an http or https scheme and a host, nothing
// else.
func parseEndpoint(endpoint string) (*url.URL, error) {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, errEndpointShape
	}
	if u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errEndpointExtras
	}
	return u, nil
}

// validBucket is the bucket-name rule.
func validBucket(name string) bool {
	return bucketName.MatchString(name) && !strings.Contains(name, "..")
}

// New validates cfg and builds a Client. It makes no network call.
func New(cfg Config) (*Client, error) {
	u, err := parseEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	if !validBucket(cfg.Bucket) {
		return nil, errBucketShape
	}
	if cfg.Region == "" {
		return nil, errRegionRequired
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, errKeysRequired
	}
	if hasSpaceOrControl(cfg.AccessKey) || hasSpaceOrControl(cfg.SecretKey) {
		return nil, errKeysShape
	}
	if !cfg.PathStyle {
		if _, err := netip.ParseAddr(u.Hostname()); err == nil {
			return nil, errIPNeedsPathForm
		}
	}
	if cfg.HeaderTimeout <= 0 {
		cfg.HeaderTimeout = DefaultHeaderTimeout
	}
	if cfg.StallTimeout <= 0 {
		cfg.StallTimeout = DefaultStallTimeout
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	sum := sha256.Sum256(nil)
	return &Client{
		cfg:    cfg,
		scheme: u.Scheme,
		host:   normalizeHost(u),
		cred:   credentials{accessKey: cfg.AccessKey, secretKey: cfg.SecretKey},
		http: &http.Client{
			Transport: newTransport(u.Scheme, cfg.HeaderTimeout, cfg.HeaderTimeout),
			// Every redirect is refused, not just a foreign one. S3 answers a wrong
			// region with a 301 that names the right endpoint, and following it would
			// mean re-signing for another host; a same-host redirect has no honest use.
			// The 3xx comes back to us and becomes an *Error (wrong region or other).
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		stall:    cfg.StallTimeout,
		nowFunc:  now,
		emptySum: hex.EncodeToString(sum[:]),
		maxKeys:  maxListKeys,
	}, nil
}

func hasSpaceOrControl(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// normalizeHost lowercases the endpoint host and drops the scheme's default port,
// so the Host header that is signed is the one every server and proxy agrees on
// (net/http would otherwise send, and we sign, "S3.Example.com:443").
func normalizeHost(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") { // an IPv6 literal
		host = "[" + host + "]"
	}
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host += ":" + port
	}
	return host
}

// validateKey rejects keys whose path would not survive a normalising server.
func validateKey(op, key string) error {
	bad := key == "" || strings.HasPrefix(key, "/")
	if !bad {
		for _, seg := range strings.Split(key, "/") {
			if seg == "" || seg == "." || seg == ".." {
				bad = true
				break
			}
		}
	}
	if bad {
		return &Error{Op: op, Category: CategoryOther, Err: ErrInvalidKey}
	}
	return nil
}

// objectURL builds the request URL. The path and query are encoded by the same
// functions the signer canonicalises with (S3 is not double-encoded), and are set
// as RawPath and RawQuery so the wire bytes equal what was signed. Virtual-hosted
// style puts the bucket in the host, path-style in the path.
func (c *Client) objectURL(key string, query url.Values) *url.URL {
	host := c.host
	path := "/" + key
	if c.cfg.PathStyle {
		path = "/" + c.cfg.Bucket
		if key != "" {
			path += "/" + key
		}
	} else {
		host = c.cfg.Bucket + "." + c.host
	}
	return &url.URL{
		Scheme:   c.scheme,
		Host:     host,
		Path:     path,
		RawPath:  uriEncode(path, true),
		RawQuery: canonicalQuery(query),
	}
}

func (c *Client) newRequest(k *call, method string, u *url.URL, payloadHash string, body io.Reader, size int64) (*http.Request, error) {
	req, err := http.NewRequestWithContext(k.ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if body == nil {
		req.ContentLength = 0
	} else {
		req.ContentLength = size
	}
	signRequest(req, c.cred, c.cfg.Region, payloadHash, c.nowFunc())
	return req, nil
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// newPutRequest builds the signed PUT. GetBody hands net/http a fresh reader from
// offset 0, so it can retry safely if a kept-alive connection turns out to be dead
// before any byte was accepted.
func (c *Client) newPutRequest(k *call, key string, body io.ReaderAt, size int64, hash string) (*http.Request, error) {
	var rd io.Reader = http.NoBody
	if size > 0 {
		rd = k.progressReader(io.NewSectionReader(body, 0, size))
	}
	req, err := c.newRequest(k, http.MethodPut, c.objectURL(key, nil), hash, rd, size)
	if err != nil {
		return nil, err
	}
	if size > 0 {
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(k.progressReader(io.NewSectionReader(body, 0, size))), nil
		}
	}
	return req, nil
}

// Put implements Store.
func (c *Client) Put(ctx context.Context, key string, body io.ReaderAt, size int64, hash string) error {
	if err := validateKey(opPut, key); err != nil {
		return err
	}
	if size < 0 || !sha256Hex.MatchString(hash) {
		return errors.New("offsite: PutObject needs a non-negative size and a lowercase hex sha256")
	}
	k := c.begin(ctx, opPut)
	defer k.end()

	req, err := c.newPutRequest(k, key, body, size, hash)
	if err != nil {
		return k.fail(err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return k.fail(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return statusError(opPut, resp)
	}
	// Drain so the connection can be reused, still inside the no-progress window.
	if _, err := io.Copy(io.Discard, io.LimitReader(k.progressReader(resp.Body), maxErrorBody)); err != nil {
		return k.fail(err)
	}
	return nil
}

// Get implements Store.
func (c *Client) Get(ctx context.Context, key string) (*Object, error) {
	if err := validateKey(opGet, key); err != nil {
		return nil, err
	}
	k := c.begin(ctx, opGet)
	req, err := c.newRequest(k, http.MethodGet, c.objectURL(key, nil), c.emptySum, nil, 0)
	if err != nil {
		k.end()
		return nil, k.fail(err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		k.end()
		return nil, k.fail(err)
	}
	if resp.StatusCode/100 != 2 {
		defer k.end()
		defer func() { _ = resp.Body.Close() }()
		return nil, statusError(opGet, resp)
	}
	// From here the timer runs only while a Read is blocked (see getBody.Read): the
	// caller may sit on the open body for as long as it likes.
	k.timer.Stop()
	return &Object{Body: &getBody{rc: resp.Body, k: k}, Size: resp.ContentLength}, nil
}

// getBody is a response body that counts as progress, turns a stall into
// ErrStalled, and releases the call (and its context) on Close.
type getBody struct {
	rc io.ReadCloser
	k  *call
}

func (g *getBody) Read(p []byte) (int, error) {
	g.k.arm()
	n, err := g.rc.Read(p)
	g.k.disarm()
	if err != nil && err != io.EOF {
		return n, g.k.fail(err)
	}
	return n, err
}

func (g *getBody) Close() error {
	err := g.rc.Close()
	g.k.end()
	return err
}

type listResult struct {
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
	Contents              []struct {
		Key          string `xml:"Key"`
		Size         int64  `xml:"Size"`
		LastModified string `xml:"LastModified"`
	} `xml:"Contents"`
}

// List implements Store.
func (c *Client) List(ctx context.Context, opts ListOptions) ([]ObjectInfo, error) {
	k := c.begin(ctx, opList)
	defer k.end()

	var out []ObjectInfo
	token := ""
	seen := map[string]bool{}
	read := 0
	limit := c.maxKeys
	if opts.Limit > 0 && opts.Limit < limit {
		limit = opts.Limit
	}
	for page := 0; page < maxListPages; page++ {
		q := url.Values{"list-type": {"2"}}
		if opts.Prefix != "" {
			q.Set("prefix", opts.Prefix)
		}
		if opts.MaxKeys > 0 {
			q.Set("max-keys", strconv.Itoa(opts.MaxKeys))
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		res, err := c.listPage(k, q)
		if err != nil {
			return nil, err
		}
		// Afloat: the cap counts the keys read, not the keys kept, so a listing that
		// is mostly rejected by opts.Accept still ends at the cap.
		read += len(res.Contents)
		if opts.MaxKeys <= 0 && read > limit {
			return nil, &Error{Op: opList, Category: CategoryOther, Status: http.StatusOK}
		}
		for _, o := range res.Contents {
			mod, err := time.Parse(time.RFC3339, o.LastModified)
			if err != nil {
				return nil, &Error{Op: opList, Category: CategoryOther, Status: http.StatusOK}
			}
			info := ObjectInfo{Key: o.Key, Size: o.Size, LastModified: mod}
			if opts.Accept != nil && !opts.Accept(info) {
				continue
			}
			out = append(out, info)
		}
		if opts.MaxKeys > 0 {
			if len(out) > opts.MaxKeys {
				out = out[:opts.MaxKeys]
			}
			return out, nil
		}
		if !res.IsTruncated {
			return out, nil
		}
		// A truncated page with no token, or any token seen before (A, B, A is a cycle
		// as much as A, A), would loop for ever against a broken or hostile server.
		if res.NextContinuationToken == "" || seen[res.NextContinuationToken] {
			return nil, &Error{Op: opList, Category: CategoryOther, Status: http.StatusOK}
		}
		seen[res.NextContinuationToken] = true
		token = res.NextContinuationToken
	}
	return nil, &Error{Op: opList, Category: CategoryOther, Status: http.StatusOK}
}

func (c *Client) listPage(k *call, q url.Values) (*listResult, error) {
	req, err := c.newRequest(k, http.MethodGet, c.objectURL("", q), c.emptySum, nil, 0)
	if err != nil {
		return nil, k.fail(err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, k.fail(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return nil, statusError(opList, resp)
	}
	raw, err := io.ReadAll(io.LimitReader(k.progressReader(resp.Body), maxListPageBytes+1))
	if err != nil {
		return nil, k.fail(err)
	}
	if len(raw) > maxListPageBytes {
		return nil, &Error{Op: opList, Category: CategoryOther, Status: resp.StatusCode}
	}
	var res listResult
	if err := xml.Unmarshal(raw, &res); err != nil {
		return nil, &Error{Op: opList, Category: CategoryOther, Status: resp.StatusCode}
	}
	return &res, nil
}

// call is the lifetime of one operation: a context cancelled when the no-progress
// timer fires, and the timer itself.
type call struct {
	op     string
	parent context.Context
	ctx    context.Context
	cancel context.CancelCauseFunc
	timer  *time.Timer
	window time.Duration
}

func (c *Client) begin(parent context.Context, op string) *call {
	ctx, cancel := context.WithCancelCause(parent)
	k := &call{op: op, parent: parent, ctx: ctx, cancel: cancel, window: c.stall}
	k.timer = time.AfterFunc(c.stall, func() { cancel(ErrStalled) })
	return k
}

// progress records that bytes moved. It does nothing once the call is over, so a
// late read cannot re-arm the timer.
func (k *call) progress() {
	if k.ctx.Err() == nil {
		k.timer.Reset(k.window)
	}
}

// arm starts the no-progress window and disarm stops it. Get uses them around
// each Read so only time spent blocked inside a read counts as a stall.
func (k *call) arm() {
	if k.ctx.Err() == nil {
		k.timer.Reset(k.window)
	}
}

func (k *call) disarm() { k.timer.Stop() }

func (k *call) end() {
	k.timer.Stop()
	k.cancel(nil)
}

type progressReader struct {
	r io.Reader
	k *call
}

func (p progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.k.progress()
	}
	return n, err
}

func (k *call) progressReader(r io.Reader) io.Reader { return progressReader{r: r, k: k} }

// fail turns whatever the transport returned into this package's error. A caller
// cancelling comes back as the context error itself; a stall, a dial refusal and
// every other transport failure come back as *Error.
func (k *call) fail(err error) error {
	if perr := k.parent.Err(); perr != nil {
		return fmt.Errorf("offsite: %s: %w", k.op, perr)
	}
	if errors.Is(context.Cause(k.ctx), ErrStalled) {
		return &Error{Op: k.op, Category: CategoryCannotConnect, Err: ErrStalled}
	}
	var e *Error
	if errors.As(err, &e) {
		cp := *e
		cp.Op = k.op
		return &cp
	}
	// net/http wraps everything in a *url.Error whose text repeats the request URL;
	// the cause underneath is what is worth keeping.
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		err = fmt.Errorf("timed out: %w", err)
	}
	return &Error{Op: k.op, Category: CategoryCannotConnect, Err: err}
}
