#!/usr/bin/env bash
# Apply backend/internal/migrations with the goose CLI against a real SQLite
# file: Up applies, an applied file edited in place is silently ignored
# (BOOTSTRAP.md §7.1), and Down drops everything Up created.
#
# What the schema itself enforces - defaults, CHECKs, unique indexes, foreign
# keys, cascades - is asserted in Go, by constraint name
# (backend/internal/migrations/schema_test.go, #12), inside make check.
#
# Through goose rather than the sqlite3 shell alone: the shell would run each
# file's Up AND Down, and going through the runner also catches a file goose
# cannot parse.
#
# The database is a file in a throwaway directory, removed on exit, so nothing
# of a developer's is touched and nothing needs starting. Needs go and the
# sqlite3 shell (read-only queries, to look at what goose left).
#
# Usage: test-migrations.sh

set -uo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$repo_root"

for tool in go sqlite3; do
  command -v "$tool" >/dev/null 2>&1 || { echo "test-migrations: $tool not found" >&2; exit 1; }
done

workdir=$(mktemp -d)
cleanup() { rm -rf "$workdir"; }
trap cleanup EXIT
DB="$workdir/afloat.db"

sqlite() { command sqlite3 -batch -noheader "$DB" "$@"; }

# The goose the binary links, not @latest: a runner newer than the one in
# production could accept a file the shipped one refuses.
goose_version=$(awk '$1 == "github.com/pressly/goose/v3" { print $2 }' backend/go.mod)
[ -n "$goose_version" ] || { echo "test-migrations: no goose version in backend/go.mod" >&2; exit 1; }
# goose DIR COMMAND...
goose() {
  local dir=$1; shift
  go run "github.com/pressly/goose/v3/cmd/goose@$goose_version" -dir "$dir" \
    sqlite3 "$DB" "$@" 2>&1
}

pass=0
fail=0
value() { sqlite "$1" 2>&1 | head -1; }

echo "up"
up_out=$(goose backend/internal/migrations up)
if grep -q "successfully migrated database to version: 1" <<<"$up_out"; then
  echo "  PASS  00001 applies clean"; pass=$((pass + 1))
else
  echo "  FAIL  goose up did not apply:"; tail -5 <<<"$up_out"
  exit 1
fi

# ---------------------------------------------------------------------------
# The §7.1 hazard. Edit an applied migration in place and re-run goose
# against a database that already has version 1: it must silently do nothing.
# The edit goes into a scratch copy, so the tree is never written to.
# ---------------------------------------------------------------------------
echo "in-place edit (BOOTSTRAP.md §7.1)"
edited=$(mktemp -d)
cp backend/internal/migrations/*.sql "$edited"/
awk '/^-- \+goose Down$/ { print "ALTER TABLE households ADD COLUMN edit_probe TEXT;"; print "" } { print }' \
  backend/internal/migrations/00001_baseline.sql >"$edited"/00001_baseline.sql
# Without this guard a reformatted Down marker leaves the copy unedited, and
# both assertions below would pass on a probe that never happened.
if ! grep -q '^ALTER TABLE households ADD COLUMN edit_probe' "$edited"/00001_baseline.sql; then
  echo "  FAIL  the probe edit did not land - is the '-- +goose Down' marker still there?"; fail=$((fail + 1))
fi
edit_out=$(goose "$edited" up)
if grep -q "no migrations to run" <<<"$edit_out"; then
  echo "  PASS  goose reports nothing to do"; pass=$((pass + 1))
else
  echo "  FAIL  goose did not report 'no migrations to run': $(tail -2 <<<"$edit_out")"; fail=$((fail + 1))
fi
probe=$(value "SELECT count(*) FROM pragma_table_info('households') WHERE name = 'edit_probe';")
if [ "$probe" = "0" ]; then
  echo "  PASS  goose left the OLD schema in place, silently — §7.1 confirmed"; pass=$((pass + 1))
else
  echo "  FAIL  goose applied the edit; §7.1's claim is wrong and the doc needs correcting"; fail=$((fail + 1))
fi
rm -rf "$edited"

echo "down"
down_out=$(goose backend/internal/migrations down)
if grep -q "OK" <<<"$down_out"; then
  echo "  PASS  00001 Down applies clean"; pass=$((pass + 1))
else
  echo "  FAIL  goose down did not apply: $(tail -2 <<<"$down_out")"; fail=$((fail + 1))
fi
# goose_db_version is goose's own ledger and survives a down by design. Indexes
# count: a Down that drops a table drops its indexes with it, and one that does
# not leaves a name the next Up would collide with.
left=$(value "SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite\\_%' ESCAPE '\\' AND name <> 'goose_db_version';")
if [ "$left" = "0" ]; then
  echo "  PASS  Down left no tables or indexes behind"; pass=$((pass + 1))
else
  echo "  FAIL  Down left $left object(s) behind"; fail=$((fail + 1))
fi

echo
echo "$pass passed, $fail failed"
[ "$fail" -eq 0 ]
