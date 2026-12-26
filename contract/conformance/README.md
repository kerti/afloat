# Conformance harness

A suite of HTTP cases, run against the real server and its real database (a
SQLite file), in-process inside `go test`. Issue
[#28](https://github.com/kerti/afloat/issues/28); run in-process since
[#276](https://github.com/kerti/afloat/issues/276).

`make check` proves the backend is well-formed, and its own suite tests *how*
it works. This tests only *what comes out*: the answer a real server gives over
a real socket, and the rows it leaves behind, case by case, as written from
`contract/openapi.yaml` and the rulings behind it.

Covered: every endpoint, every reachable `ErrorCode`, the session cookie
attribute by attribute, the rows the stateful calls leave behind (where a case asserts `rows`), and the path shapes
and body cap ruled in #56. It is part of `go test ./...`, so `make check`
and CI's `check-backend` job run it.

Not covered, on purpose: the Argon2 concurrency cap (#33) has no observable
answer to assert without a load test. **A database that fails** is not here
either: a file database has no state an outside process can set that fails
reads (in WAL mode a held write lock fails writes only, and unlinking or
`chmod`-ing the file does not touch an open connection), so what those cases
proved, that a database failure is a `500` and never a statement about the
caller, is `backend/internal/httpserver/outage_test.go`'s, which builds the real
server over a real database and closes the pool before each request (ADR 0006,
P4).

## Running it

```sh
cd backend && go test -run TestConformance ./internal/conformance/
```

It is an ordinary Go test (`backend/internal/conformance/`) that reads the
cases and the seed from this directory by relative path, so it runs with
everything else in `make check` and needs no flag, script, docker or port. The
test builds one server per [profile](#profiles) from the same assembly the
binary uses (`backend/internal/app`: the handler stack and the `http.Server`
settings), each from a `config.Config` that `config.LoadFrom` parses out of an
explicit variable map (so the real defaults and validation apply, and the
caller's environment is not read), and serves it with `httptest` on a port the
OS picks: still a real HTTP socket. They share one SQLite file in a temporary
directory, opened once with the backend's own `sqlite.Open`, so the one write
connection of ADR 0006 is the harness's too.

**It empties nothing of yours.** The file is the test's own, never the one a
developer's `AFLOAT_DATABASE_PATH` names; every case empties every Afloat table in it
and applies the seed. The Backup directory (`AFLOAT_BACKUP_DIR`) is a temporary one
of the test's own as well, emptied before every case, and the Backup service runs on a
fixed clock (2026-12-19 03:04:05 UTC, `backupClock` in `conformance_test.go`) so a
Backup's name, which carries the second it was taken, can be written in a case; the
rest of the server runs on the real one.

The off-site settings routes run against a fake destination, never a real one
(`backend/internal/testutil/fakes3`, handed to the server through the same seam
`serve` fills with the S3 client). A host name picks how it answers
(`unreachable.example.test`, `denied.example.test`, `missing.example.test`,
`refused.example.test`, `broken.example.test`, `readonly.example.test`; any other
host is a working one), so a case says "an unreachable destination" by writing
that name, and nothing in a run opens a connection. The off-site settings
directory (beside the database) and the fake are emptied with the database
before every case. The uploader goroutine is not started: its behaviour, and
what the Backups list says of it, is `backend/internal/backup`'s own suite, so a
press of Take a Backup now with off-site storage set leaves `pending: true` on
`GET /offsite/status` for ever (#363). The uploader's memory outlives a case, as
the settings file's removal would on a real instance, so the harness gives the
uploader the one pass it would make (the seed Household, no settings: it forgets
the press and the destination) before every case. What a server remembers of mail it has sent, which
holds the Send a Backup now gap, is forgotten the same way, as a restart forgets it.

`make check-go` runs it with every other package, under `-race`.

There is no skip and no `-short` escape: a run that did not happen is not green.
The test also fails if the cases that ran are fewer than the cases loaded.

## The case format

`cases/*.yaml`, a list per file. Hand-written, from `contract/openapi.yaml` and
the decisions in this milestone.

```yaml
- name: health reports ok when the database is reachable
  issue: "26"            # optional: the decision this case pins
  given:                 # optional: steps run first, in order (see below)
    - request: {method: POST, path: /auth/local/login, headers: {...}, body: '...'}
      status: 204        #   required: a setup step that silently failed
                         #   would make the case about the wrong state
    - sql: UPDATE sessions SET expires_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '+1 hour')
  request:
    method: GET
    path: /health        # relative to the /api base, which the base URL carries
    headers: {}
    body: ""             # sent verbatim, so a case can send invalid JSON on purpose
    # body_file: backup/upload.bin   # or: bytes a YAML string cannot hold, read from
                                     #   fixtures/ and sent verbatim (see below)
  expect:
    status: 200
    headers: {}          # compared exactly, by value
    body_json: {...}     # parsed and deep-compared; key order does not matter.
                         #   A string "<re:REGEXP>" matches any string the whole of
                         #   which REGEXP matches (see below)
    # body_raw: "..."    # or: the bytes themselves are the assertion
    # body_json_at: {a.b: "x"}   # or alongside: parts of the answer, by dotted path
    # body_absent: [a.c]         #   (see below); each path must have no key
    # body_empty: true   # or: assert a zero-length body, as every 204 requires
    # body_file: x.bin   # or: the answer is exactly this file's bytes, or
    # body_prefix_hex: 1f8b   #   begins with these (see below)
    # same_as:           # or alongside: this answer must equal the server's
    #   method: GET      #   own answer to a second request (see below)
    #   path: /no-such-route
    cookies:             # optional: every Set-Cookie, attribute by attribute
      afloat_session:    #   `cookies: {}` asserts that none is set
        value_pattern: '[A-Za-z0-9_-]{43}'   # or value: "" for an exact value
        path: /
        max_age: 2592000
        http_only: true
        secure: false
        same_site: Lax
        expires: max-age # absent | past | max-age (Date + Max-Age)
    rows:                # optional: queries against the database,
      - sql: SELECT count(*) AS n FROM sessions  # run after the request
        rows: [{n: 1}]
  profile: default       # optional: which server it runs against
```

`body_json`, `body_raw` and `body_empty` are mutually exclusive, a case with no
`status` is rejected, two cases may not share a name, and an unknown key is
refused rather than ignored. A hand-written case
file's likeliest defect is an empty `expect` that passes against any answer at
all, so the loader refuses one. It also refuses a cookie expectation that
leaves any attribute but `domain` unpinned (an absent `domain` asserts a
host-only cookie), a `rows` entry with no `rows:` list (write `rows: []` to
assert none), and a request step with no `status`.

A header set to `""` is not sent. That is net/http's rule for `User-Agent`, and
it means a case cannot send an empty-valued header; #32 item 4 is pinned in the
backend's own suite for that reason. `Host` sets the request's host rather than
a header, so a case that compares `Origin` with `Host` means the same thing on
any port.

### Every case starts from the seed

Before each case, the runner empties every Afloat table
(discovered from `sqlite_schema`, not listed, so a new migration's table is
covered the day it lands; goose's ledger is not Afloat's) and applies
`fixtures/seed.sql`, in one transaction with foreign keys deferred to its end:
one Household, a User who can sign in,
one with no credential, and a soft-deleted one whose credential would verify.
Each case gets its own cookie jar. No case depends on another, and the order
they run in means nothing.

The seeded password's hash is one Argon2id PHC string at the cheapest cost
Argon2id allows (`m=8,t=1,p=1`), which the backend verifies by the parameters
inside it, so the suite does not pay the production cost for every sign-in;
hashes the handlers write stay at the §5.1 cost, and cases assert that.

### Given steps

`given` is how a case reaches a state without asserting on the way there:
signed in, throttled, a session near its expiry. A `request` step goes through
the case's cookie jar, so a login's cookie is presented by everything after it.
A `sql` step runs against the database, for what no request can
do — moving a session's `expires_at` into the past rather than waiting for it.

An `offsite_settings_file` step writes its text verbatim as the off-site settings
file, for the one state no request can reach: a file the server cannot read
(the directory is removed before every case).

An `offsite_object` step (`key`, `body_file`, and optionally `passphrase`) puts an
object in the fake destination, which the uploader would otherwise have written
(it is not running in the suite): the bytes of a file under `fixtures/`, or, when a
`passphrase` is named, those bytes encrypted with it (age, a passphrase recipient,
as the uploader writes), so a fixture stays a plain Backup and not a ciphertext
that differs on every run. The destination is emptied before every case, and the
key generation a save chooses is the larger of the stored one and one past the
highest the destination holds when it is saved (ADR 0009, M15), so the order of
the steps is part of the case.

A `request` step may `save` values of its JSON answer — `save: {handle: handle}`,
a name and a dotted path — and every request after it (the case's own included)
may say `{{handle}}` in its `path` or `body`. It is for the one thing no case can
know, a minted value: the Restore's staging handle, which the inspect answers and
the confirm must present. Only a string or a number can be saved, and a path the
answer lacks is a setup failure, not a pass.

### SQL in a case: the rules

A case's SQL is SQLite's, and it runs on the same connection the
servers use. Four rules keep it saying what it means.

- **An instant is named.** No column defaults to the database's clock (the
  application's is passed in, ADR 0006 R2), so every hand-written `INSERT`, and
  `fixtures/seed.sql`, names every instant it needs, in the stored form: UTC to
  the millisecond, `YYYY-MM-DDTHH:MM:SS.sssZ`. A fixed one is a literal
  (`'2026-01-05T00:00:00.000Z'`); *now*, or an offset from it, is
  `strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '+30 days')`. SQLite reads *now* once
  per statement, so two columns of one `INSERT` that both say `'now'` are equal.
  A comparison between instants is a string comparison, which is a time
  comparison in this form.
- **Money is written and read as the wire writes it.** A money column holds an
  `INTEGER` scaled by 10^4, and a case never states the scale. It writes an
  amount with `money()` (`money(25000)`, `money('999999999999.9999')`, a
  negative for a refund) and reads one back with `moneystr()`
  (`moneystr(amount) AS amount`), which is the four-decimal string the wire
  carries, `"25000.0000"`. The expected value in a case is therefore the wire's
  own string, and a case that reads a money column bare, as an integer, is
  reading the scale and not the amount. Both functions are registered by the
  harness on its own connection and exist nowhere else (`db.go`, with the unit
  tests that pin them: zero, a negative, `-0.5`, the 12-digit widest amount,
  more than four decimals refused). `sha256hex('token')` is a session or
  Invitation token's stored form.
- **A boolean is read as `0` or `1`.** The schema stores one as an `INTEGER`, a
  query returns it as such, and an expected `rows:` value for it is `1` or `0`,
  not `true` or `false`. (A `body_json` boolean is the wire's, and stays one.)
- **Only text, integers and `NULL` come back.** A `REAL` or a `BLOB` is
  refused with the column named, so nothing is compared by how a driver renders
  it. A Budget Period's label is `strftime('%Y-%m', 'now', '+3 hours')` for
  Jakarta (UTC+7, less the four-hour day start), and `, 'start of month',
  '-1 month'` appended for the one before.

### Cookies

`expect.cookies` holds every `Set-Cookie` to the case attribute by attribute,
not as bytes. A minted value is matched by `value_pattern`; `Expires` is
compared by meaning (`absent`, `past`, or `max-age`: Date plus Max-Age, to
within two seconds). Any attribute the case does not expect is a failure.

### `<re:...>`: an answer that carries the server's own date

`body_json` is compared exactly, key for key. A string of the form
`"<re:REGEXP>"` is the one exception: it matches any string the whole of which
the regexp matches, and nothing else in the body is loosened. It exists for the
Budget (#130), whose answer names the Budget Period Today falls in: Today comes
from the server's clock, which a case cannot pin, so the case states
the *shape* of the dates (`"<re:[0-9]{4}-[0-9]{2}-01>"`) and checks the rows
relative to the database's own clock. Exact-date assertions live in the backend's
suite, which injects a clock. A pattern that does not compile is refused when
the file loads.

### `body_json_at` and `body_absent`: part of an answer, by path

Where an answer is too clock-bound to state whole (`GET /dashboard`'s chart has a
point for each day of a Period whose length Today decides), a case names the
parts that matter by dotted path through objects. Each value under
`body_json_at` is compared as `body_json` is, `<re:...>` included, and a path
that is not there fails; each path under `body_absent` must have no key at all
(a key holding `null` is present, so it fails). They assert only what they
name, and may sit beside `body_json`. `cases/dashboard.yaml` uses them for
`buffer_days` arriving and leaving with `trajectory_variance`.

### Persisted state

`expect.rows` is a query run against the database after the request, and the
rows it must return, in order: a response can be right while the row behind it
is not. Every column is text, an integer or `NULL` — anything else is refused
rather than compared by how a driver renders it — and the money and boolean
rules above say how those two are written.

### Profiles

A profile is one server configuration, and the test builds a server for each. A
case runs against its own profile only — a case with none runs against
`default` — so the login cases are never also run against a server where login
is off.

| Profile | Differs from `default` |
|---|---|
| `default` | — |
| `local-disabled` | `AFLOAT_AUTH_LOCAL_ENABLED=false`, `AFLOAT_AUTH_GOOGLE_ENABLED=true` (the backend refuses to boot with no provider), `AFLOAT_AUTO_MIGRATE=false` |
| `founding-disabled` | `AFLOAT_FOUNDING_DISABLED=true`, `AFLOAT_AUTO_MIGRATE=false` |
| `mail-enabled` | `AFLOAT_SMTP_HOST`, `AFLOAT_SMTP_PORT` and `AFLOAT_EMAIL_FROM_ADDRESS` set (to a reserved `.test` host nothing connects to: the server's mailer is the harness's fake, which refuses any address holding `refused`), `AFLOAT_AUTO_MIGRATE=false` |

The other servers share the database, and only the default one's configuration
migrates it; nothing the `local-disabled` cases do writes a row, and the
`founding-disabled` ones write only what a `given: sql` step seeds (a
registration is refused there, so a handshake or an Invitation is inserted in
SQL, and the case sends its cookie or token itself).

Adding a profile means a constant in `case.go` and an entry in
`conformance_test.go`'s `profileEnv`.

### `same_as`: asserting a relation instead of bytes

`expect.same_as` is a second request sent to the **same** server; the case's
answer must equal it in status, every header, and the body bytes. `Date` and
`X-Request-Id` are skipped, since they are minted per response.

It exists for rulings that are relations. #24 says a disabled login route
answers *exactly like an unregistered path* — whatever that answer's bytes
are. `same_as` pins the ruling itself, so a change to the router's 404 cannot
break the case while the relation still holds. A `same_as` identical to the
case's own `request` is rejected at load time, since it would only ever
compare an answer to itself.

**Not generated from the OpenAPI spec, on purpose.** The spec says what a
response *may* look like; a case says what it *is* — which status a specific bad
body produces, what the envelope's `code` is, what the cookie's attributes are.
Generating these would re-derive the ambiguity the harness exists to remove.

### `raw_target`: bytes url.Parse would otherwise normalise away

`request.path` goes through Go's own `http.NewRequest`, which silently fixes
up anything the URL type doesn't like — an unescaped backslash becomes `%5C`,
for instance — before the request ever reaches the server. `request.raw_target`
is `path`'s alternative for a case that needs the literal bytes on the wire:
sent verbatim as the request line's target via `URL.Opaque`, never escaped,
never re-parsed. Relative to the API base and takes a leading slash the same
way `path` does, with two exceptions that are not nested under the base at
all: the bare asterisk-form `*` (RFC 9110 §7.1's `OPTIONS *`, and any
asterisk-form variant such as `*?x=1`) and an absolute-form target (a full
URI, such as `http://x*`) — recognised by a leading `*` or a `://` anywhere in
the value.

### `headers_hex`: header values that are not valid UTF-8

`request.headers` is a YAML string, which is Unicode text — it cannot hold an
arbitrary byte sequence, and a `\xHH` escape inside a quoted YAML scalar means
the Unicode code point U+00HH (encoded as however many UTF-8 bytes that takes),
never the raw byte `0xHH`. `request.headers_hex` is `headers`' alternative for
exactly that case (#70's invalid-UTF-8 `sessions.user_agent` rows): each value
is hex, decoded and sent as the header's exact bytes. A name may appear in only
one of `headers` or `headers_hex` (checked case-insensitively, since HTTP
header names are), and `Host` is rejected from `headers_hex` outright — `path`
gives it its own connection-level meaning (`req.Host`, never a literal header),
which raw bytes have no equivalent for. This client's own header-value check
still applies even writing bytes directly: it refuses NUL, `0x01`, `0x1B`,
`0x7F` and a bare CR or LF, and allows everything else, HTAB and any UTF-8/C1
byte (`0x80`–`0xFF`) included — a case naming one of the refused bytes needs a
raw socket instead (`backend/internal/httpserver/obs_fold_test.go`), not this
harness.

### `body_file`, `body_prefix_hex`: bodies that are bytes and not text

A request body is a YAML string, which is Unicode text, so it cannot hold a
gzip, or a multipart upload whose file part has a NUL in it (#321, the Backup
upload). `request.body_file` is `body`'s alternative: a slash-separated path
under `fixtures/` (the directory beside `cases/`, which also holds `seed.sql`),
sent verbatim. It is exclusive with `body` and `pad`, may not leave `fixtures/`
(no absolute path, no `..`, no backslash), and the loader refuses a case whose
file does not exist, in a `given` step and a `same_as` as much as in `request`.
Set `Content-Type` (and a multipart `boundary`) in `headers`, as for any body.

For an answer that is bytes, `expect.body_file` asserts the body equals a file
exactly, and `expect.body_prefix_hex` that it begins with the given hex, for an
answer whose rest a case cannot know. Both are exclusive with each other and
with `body_json`, `body_raw`, `body_empty`, `body_json_at` and `body_absent`. A
mismatch names the length or the first differing offset and never prints the
bytes: a Backup is not something to write into a log. A fixture is committed as
it is, so a diff of it is a diff of bytes, and it is small: a case that needs
the 32 MiB cap is a test in `backend/internal/httpserver`, which lowers the cap,
because a 33 MiB body the server answers before reading is a connection the
client sees reset rather than the 413.

## Design decisions, and what they rejected

Settled on #28 before any of this was written.

- **A Go test, first in its own module, now in the backend's.** The harness
  was a separate module (`github.com/kerti/afloat/conformance`) that could not
  import the backend, which made "black box" structural while there were two
  backends to hold to one suite. With the Kotlin backend gone (#91) it moved
  into `backend/internal/conformance` (#276): it still speaks only HTTP to the
  server and reads rows from the database, and shares nothing of the server's
  code but its construction. Rejected: hurl and schemathesis (another
  toolchain, and neither asserts persisted rows); `bash` + `jq` (no structure to
  grow into).
- **Hand-written expected answers.** Recording the backend's answers and
  diffing against them later would silently bless its bugs.

## What this does not do

It does not replace the backend's own suite, which tests *how* it works and
runs in seconds. This is the slow part of `go test` (real Argon2 hashes, a
real socket per case), and tests only *what comes out*.
