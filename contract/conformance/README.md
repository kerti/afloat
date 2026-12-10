# Conformance harness

A black-box suite of HTTP cases, run against the real backend and its real
database (a SQLite file). Issue [#28](https://github.com/kerti/afloat/issues/28).

`make check` proves the backend is well-formed, and its own suite tests *how*
it works. This tests only *what comes out*: the answer a real server gives over
a real socket, and the rows it leaves behind, case by case, as written from
`contract/openapi.yaml` and the rulings behind it.

Covered: every endpoint, every reachable `ErrorCode`, the session cookie
attribute by attribute, the rows the stateful calls leave behind (where a case asserts `rows`), and the path shapes
and body cap ruled in #56. CI runs it as the `conformance` job in
`.github/workflows/ci.yml`.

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
make conformance          # builds the backend, boots it, runs the suite
```

It needs a Go toolchain and no docker. The script owns the whole lifecycle: a
temporary directory of its own holding the SQLite file, one server per
[profile](#profiles) started as a plain process on its §1 port against that one
file, a readiness wait on `GET /api/health`, and a teardown that prints every
log if anything failed and removes the directory.

**It empties nothing of yours.** The file is the run's own, never the one a
developer's `DATABASE_PATH` names; every case empties every Afloat table in it
and applies the seed.

To drive already-running servers by hand:

```sh
cd contract/conformance
AFLOAT_DATABASE_PATH=/path/the/servers/use.db AFLOAT_REQUIRE_CONFORMANCE=1 go test -v ./...
```

| Variable | Default | Meaning |
|---|---|---|
| `AFLOAT_BASE_URL` | `http://localhost:16703/api` | Where the `default` profile's server is |
| `AFLOAT_LOCAL_DISABLED_BASE_URL` | `http://localhost:5186/api` | The `local-disabled` profile's server |
| `AFLOAT_FOUNDING_DISABLED_BASE_URL` | `http://localhost:5187/api` | The `founding-disabled` profile's server |
| `AFLOAT_DATABASE_PATH` | a file in the system temporary directory | The SQLite file every server uses, which the runner resets, seeds and reads. It must exist (a server made it) and hold no Household: the harness never creates one, and refuses a file someone uses |
| `AFLOAT_REQUIRE_CONFORMANCE` | unset | `1` turns "no server answering" from a **skip** into a **failure** |

The skip is deliberate and so is the way to remove it. A machine with no backend
up must not fail for it, and a machine that is meant to have one must never
report green on a run that never happened.

`go test -short ./...` runs the case-file tests and nothing that needs a
server. That is what `make check` uses, so the committed files are validated by
the pre-push gate without the gate depending on a live backend.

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
  profile: default       # optional: which booted server it runs against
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

The seeded password's hash is one Argon2id PHC string at the §5.1 cost, which
the backend verifies by the parameters inside it.

### Given steps

`given` is how a case reaches a state without asserting on the way there:
signed in, throttled, a session near its expiry. A `request` step goes through
the case's cookie jar, so a login's cookie is presented by everything after it.
A `sql` step runs against the database, for what no request can
do — moving a session's `expires_at` into the past rather than waiting for it.

### SQL in a case: the rules

A case's SQL is SQLite's, and it runs on the harness's own connection to the
file the servers use. Four rules keep it saying what it means.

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
from the server's clock, which a black-box case cannot pin, so the case states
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

A profile is one server configuration, and `scripts/conformance.sh` boots a
server for each. A case runs against its own profile only — a case with none
runs against `default` — so the login cases are never also run against a
server where login is off.

| Profile | Differs from `default` | Port |
|---|---|---|
| `default` | — | `16703` |
| `local-disabled` | `AUTH_LOCAL_ENABLED=false`, `AUTH_GOOGLE_ENABLED=true` (the backend refuses to boot with no provider), `AUTO_MIGRATE=false` | `5186` |
| `founding-disabled` | `FOUNDING_DISABLED=true`, `AUTO_MIGRATE=false` | `5187` |

The other servers share the database and start only once the default one has
migrated it; nothing the `local-disabled` cases do writes a row, and the
`founding-disabled` ones write only what a `given: sql` step seeds (a
registration is refused there, so a handshake or an Invitation is inserted in
SQL, and the case sends its cookie or token itself). Only the
profiles some case uses are waited for.

Adding a profile means a constant in `case.go`, an entry in
`conformance_test.go`'s `servers`, an `*_env` function and a `start` line in
the script, and a §1 port.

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

## Design decisions, and what they rejected

Settled on #28 before any of this was written.

- **A Go test binary, in its own module** (`github.com/kerti/afloat/conformance`),
  not importing the backend. A separate `go.mod` makes that structural rather
  than a rule someone remembers: if this ever imports `backend/internal/...`,
  the thing being tested has leaked into the thing doing the testing. Rejected:
  hurl and schemathesis (another toolchain, and neither asserts persisted
  rows); `bash` + `jq` (no structure to grow into); putting it in the backend's
  suite, where it would silently become a white-box spec.
- **Hand-written expected answers.** Recording the backend's answers and
  diffing against them later would silently bless its bugs.
- **Built and run as a plain process**, not `go run`, which wraps the server in
  a parent that outlives a kill of itself, leaving a port bound and the next
  run failing for a reason unrelated to the code.

## What this does not do

It does not replace the backend's own suite, which tests *how* it works and
runs in seconds. This runs slower, on demand and in CI, and tests only *what
comes out*.
