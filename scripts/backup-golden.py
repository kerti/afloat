#!/usr/bin/env python3
"""Regenerates contract/testdata/backup.json from the rules of contract/backup-format.md.

Reads: nothing (the Household's rows are written in this file, in a different order from the
file's; the script sorts them, serialises them by the spec's byte rules, sums them in exact
integers and hashes the sections). Reads no backend code.
Writes: contract/testdata/backup.json, relative to this script's repository, whatever the
working directory. Not run by CI or `make check`; python3 is needed only to regenerate.
Run from the repo root:  python3 scripts/backup-golden.py   (BOOTSTRAP.md section 6)
"""
import hashlib
import json
import os

HOUSEHOLD = "0192f0a0-0000-7000-8000-000000000001"
ALICE = "0192f0a0-0000-7000-8000-0000000000a1"
BOB = "0192f0a0-0000-7000-8000-0000000000b1"
CAROL = "0192f0a0-0000-7000-8000-0000000000c1"
P_CASH = "0192f0a0-0000-7000-8001-000000000001"
P_BCA = "0192f0a0-0000-7000-8001-000000000002"
P_OLD = "0192f0a0-0000-7000-8001-000000000003"
P_BOX = "0192f0a0-0000-7000-8001-000000000004"
C_GROC = "0192f0a0-0000-7000-8002-000000000001"
C_RENT = "0192f0a0-0000-7000-8002-000000000002"
C_CAFE = "0192f0a0-0000-7000-8002-000000000003"
C_GYM = "0192f0a0-0000-7000-8002-000000000004"
C_OLDG = "0192f0a0-0000-7000-8002-000000000005"


def e(n):
    return "0192f0a0-0000-7000-8003-%012x" % n


def money(scaled):
    """A scaled integer (units of 1e-4) as the wire string at four decimals; zero is never negative."""
    sign = "-" if scaled < 0 else ""
    n = abs(scaled)
    return "%s%d.%04d" % (sign, n // 10000, n % 10000)


def m(text):
    """'85000.5' -> scaled integer, exactly, without floats."""
    neg = text.startswith("-")
    text = text.lstrip("-")
    whole, _, frac = text.partition(".")
    return (-1 if neg else 1) * (int(whole) * 10000 + int((frac + "0000")[:4]))


def instant(s):
    return s


T0 = "2026-10-01T02:00:00.000Z"

household = {
    "household_display_name": "Rumah Contoh",
    "reporting_currency": "IDR",
    "period_start_day": 25,
    "day_starts_at": "04:00",
    "expected_monthly_income": money(m("12000000")),
    "allowance_mode": "adaptive",
    "created_at": T0,
    "updated_at": "2026-12-01T03:15:00.250Z",
    "deleted_at": None,
}

users = [
    {"id": BOB, "email": "bob@example.com", "user_display_name": "Bob", "locale": "en-GB",
     "time_zone": "Europe/London", "appearance": "light", "created_at": "2026-10-03T08:00:00.000Z",
     "updated_at": "2026-10-03T08:00:00.000Z", "deleted_at": None},
    {"id": CAROL, "email": "carol@example.com", "user_display_name": "Carol", "locale": "en-GB",
     "time_zone": "Asia/Jakarta", "appearance": "system", "created_at": "2026-10-04T08:00:00.000Z",
     "updated_at": "2026-11-20T08:00:00.000Z", "deleted_at": "2026-11-20T08:00:00.000Z"},
    {"id": ALICE, "email": "alice@example.com", "user_display_name": "Alice", "locale": "id-ID",
     "time_zone": "Asia/Jakarta", "appearance": "dark", "created_at": T0,
     "updated_at": "2026-11-02T01:00:00.000Z", "deleted_at": None},
]

pockets = [
    {"id": P_BOX, "pocket_display_name": "Cash", "active": True, "created_at": "2026-10-01T02:05:00.000Z",
     "updated_at": "2026-10-20T02:05:00.000Z", "deleted_at": "2026-10-20T02:05:00.000Z"},
    {"id": P_OLD, "pocket_display_name": "Old wallet", "active": False, "created_at": T0,
     "updated_at": "2026-11-05T02:00:00.000Z", "deleted_at": None},
    {"id": P_CASH, "pocket_display_name": "Cash", "active": True, "created_at": T0,
     "updated_at": T0, "deleted_at": None},
    {"id": P_BCA, "pocket_display_name": "BCA debit", "active": True, "created_at": T0,
     "updated_at": T0, "deleted_at": None},
]

categories = [
    {"id": C_OLDG, "category_display_name": "Groceries", "bucket": "daily", "active": True,
     "created_at": "2026-10-01T02:10:00.000Z", "updated_at": "2026-10-10T02:10:00.000Z",
     "deleted_at": "2026-10-10T02:10:00.000Z"},
    {"id": C_GYM, "category_display_name": "Gym", "bucket": "commitment", "active": False,
     "created_at": T0, "updated_at": "2026-11-05T02:00:00.000Z", "deleted_at": None},
    {"id": C_GROC, "category_display_name": "Groceries", "bucket": "daily", "active": True,
     "created_at": T0, "updated_at": T0, "deleted_at": None},
    {"id": C_RENT, "category_display_name": "Rent", "bucket": "commitment", "active": True,
     "created_at": T0, "updated_at": T0, "deleted_at": None},
    {"id": C_CAFE, "category_display_name": "Café & Kopi <3 日本", "bucket": "daily", "active": True,
     "created_at": T0, "updated_at": T0, "deleted_at": None},
]

budgets = [
    {"year_month": "2026-11", "created_at": "2026-11-25T03:00:00.000Z"},
    {"year_month": "2026-10", "created_at": T0},
]

monthly_budgets = [
    {"year_month": "2026-11", "monthly_budget": money(m("9500000")), "updated_at": "2026-11-25T03:00:00.000Z"},
    {"year_month": "2026-10", "monthly_budget": money(m("9000000.5")), "updated_at": "2026-10-12T04:00:00.000Z"},
]

allocations = [
    {"year_month": "2026-11", "category_id": C_RENT, "allocation": money(m("4000000")), "updated_at": "2026-11-25T03:00:00.000Z"},
    {"year_month": "2026-10", "category_id": C_GYM, "allocation": None, "updated_at": T0},
    {"year_month": "2026-11", "category_id": C_GROC, "allocation": money(m("3200000")), "updated_at": "2026-11-25T03:00:00.000Z"},
    {"year_month": "2026-10", "category_id": C_GROC, "allocation": money(m("3000000")), "updated_at": T0},
    {"year_month": "2026-11", "category_id": C_GYM, "allocation": money(m("0")), "updated_at": "2026-11-25T03:00:00.000Z"},
    {"year_month": "2026-10", "category_id": C_RENT, "allocation": money(m("4000000")), "updated_at": T0},
]


def expense(n, on, at, captured, amount, pocket, category, description, ownership="joint", owner=None, deleted=None):
    return {"id": e(n), "occurred_on": on, "occurred_time": at, "captured_at": captured,
            "amount": money(m(amount)), "currency": "IDR", "pocket_id": pocket, "category_id": category,
            "description": description, "ownership": ownership, "owner_user_id": owner,
            "created_at": captured, "updated_at": deleted or captured, "deleted_at": deleted}


expenses = [
    expense(9, "2026-11-30", "23:59", "2026-12-01T01:00:00.000Z", "0.0001", P_CASH, C_GROC, "smallest"),
    expense(2, "2026-10-31", None, "2026-10-31T10:00:00.000Z", "4000000", P_BCA, C_RENT, None),
    expense(7, "2026-11-20", "12:00", "2026-11-20T05:01:02.003Z", "54321.0001", P_CASH, C_CAFE,
            "line\u2028break, a \"quote\", a \\, a\ttab, a ramen \U0001F35C, an e and a combining acute e\u0301 and \u05e9\u05dc\u05d5\u05dd", "sole_owner", BOB),
    expense(1, "2026-10-26", "12:30", "2026-10-26T05:31:00.000Z", "85000.5", P_CASH, C_GROC, "Pasar Minggu"),
    expense(5, "2026-11-10", None, "2026-11-10T14:00:00.000Z", "25000", P_OLD, None, None),
    expense(3, "2026-11-03", "18:05", "2026-11-03T11:05:30.100Z", "120000.25", P_BCA, C_CAFE, "Kopi & kue <enak>",
            "sole_owner", ALICE),
    expense(8, "2026-10-02", "07:00", "2026-10-02T00:00:00.000Z", "10.5", P_CASH, None, "before the first Budget"),
    expense(4, "2026-11-04", "09:00", "2026-11-04T02:00:00.000Z", "-35000", P_CASH, C_GROC, "Refund: wrong item"),
    expense(6, "2026-11-12", "10:00", "2026-11-12T03:00:00.000Z", "999999999999.9999", P_BOX, C_GROC, "in the Bin",
            deleted="2026-11-13T03:00:00.000Z"),
]

# ---- canonical order -------------------------------------------------------------------------------
users.sort(key=lambda r: r["id"])
pockets.sort(key=lambda r: r["id"])
categories.sort(key=lambda r: r["id"])
expenses.sort(key=lambda r: r["id"])
budgets.sort(key=lambda r: r["year_month"])
monthly_budgets.sort(key=lambda r: r["year_month"])
allocations.sort(key=lambda r: (r["year_month"], r["category_id"]))

KEYS = {
    "household": ["household_display_name", "reporting_currency", "period_start_day", "day_starts_at",
                  "expected_monthly_income", "allowance_mode", "created_at", "updated_at", "deleted_at"],
    "users": ["id", "email", "user_display_name", "locale", "time_zone", "appearance", "created_at",
              "updated_at", "deleted_at"],
    "pockets": ["id", "pocket_display_name", "active", "created_at", "updated_at", "deleted_at"],
    "categories": ["id", "category_display_name", "bucket", "active", "created_at", "updated_at", "deleted_at"],
    "budgets": ["year_month", "created_at"],
    "monthly_budgets": ["year_month", "monthly_budget", "updated_at"],
    "allocations": ["year_month", "category_id", "allocation", "updated_at"],
    "expenses": ["id", "occurred_on", "occurred_time", "captured_at", "amount", "currency", "pocket_id",
                 "category_id", "description", "ownership", "owner_user_id", "created_at", "updated_at",
                 "deleted_at"],
}
SECTIONS = ["household", "users", "pockets", "categories", "budgets", "monthly_budgets", "allocations", "expenses"]
DATA = {"household": household, "users": users, "pockets": pockets, "categories": categories,
        "budgets": budgets, "monthly_budgets": monthly_budgets, "allocations": allocations, "expenses": expenses}
for name in SECTIONS:
    rows = [DATA[name]] if name == "household" else DATA[name]
    for r in rows:
        assert list(r.keys()) == KEYS[name] or sorted(r.keys()) == sorted(KEYS[name]), (name, r.keys())


def ordered(name, row):
    return [(k, row[k]) for k in KEYS[name]]


# ---- the spec's byte rules for a string ------------------------------------------------------------
SHORT = {0x22: '\\"', 0x5C: "\\\\", 0x08: "\\b", 0x0C: "\\f", 0x0A: "\\n", 0x0D: "\\r", 0x09: "\\t"}


def string(s):
    out = ['"']
    for ch in s:
        c = ord(ch)
        if c in SHORT:
            out.append(SHORT[c])
        elif c < 0x20 or c in (0x2028, 0x2029):
            out.append("\\u%04x" % c)
        else:
            out.append(ch)
    out.append('"')
    return "".join(out)


def scalar(v):
    if v is None:
        return "null"
    if v is True:
        return "true"
    if v is False:
        return "false"
    if isinstance(v, int):
        return str(v)
    return string(v)


# A value is a scalar, a list of values, or a list of (key, value) pairs wrapped in Obj.
class Obj(list):
    pass


def compact(v):
    if isinstance(v, Obj):
        return "{" + ",".join(string(k) + ":" + compact(x) for k, x in v) + "}"
    if isinstance(v, list):
        return "[" + ",".join(compact(x) for x in v) + "]"
    return scalar(v)


def pretty(v, depth=0):
    pad = "  " * (depth + 1)
    end = "  " * depth
    # A row (an object of scalars) is one line: the file holds some 900 of them.
    if isinstance(v, Obj) and depth >= 2 and all(not isinstance(x, (Obj, list)) for _, x in v):
        return compact(v)
    if isinstance(v, Obj):
        if not v:
            return "{}"
        return "{\n" + ",\n".join(pad + string(k) + ": " + pretty(x, depth + 1) for k, x in v) + "\n" + end + "}"
    if isinstance(v, list):
        if not v:
            return "[]"
        return "[\n" + ",\n".join(pad + pretty(x, depth + 1) for x in v) + "\n" + end + "]"
    return scalar(v)


def row_obj(name, row):
    return Obj(ordered(name, row))


sections = {
    "household": row_obj("household", household),
    "users": [row_obj("users", r) for r in users],
    "pockets": [row_obj("pockets", r) for r in pockets],
    "categories": [row_obj("categories", r) for r in categories],
    "budgets": [row_obj("budgets", r) for r in budgets],
    "monthly_budgets": [row_obj("monthly_budgets", r) for r in monthly_budgets],
    "allocations": [row_obj("allocations", r) for r in allocations],
    "expenses": [row_obj("expenses", r) for r in expenses],
}

# ---- the change hash: SHA-256 of the sections, serialised as the file serialises them ---------------
body = "{" + ",".join(string(n) + ":" + compact(sections[n]) for n in SECTIONS) + "}"
change_hash = hashlib.sha256(body.encode("utf-8")).hexdigest()

# ---- totals, exact -----------------------------------------------------------------------------------
def total(rows, col):
    return sum(m(r[col]) for r in rows if r[col] is not None)


by_month = {}
for r in expenses:
    by_month.setdefault(r["occurred_on"][:7], 0)
    by_month[r["occurred_on"][:7]] += m(r["amount"])

totals = Obj([
    ("rows", Obj([("households", 1), ("users", len(users)), ("pockets", len(pockets)),
                  ("categories", len(categories)), ("budgets", len(budgets)),
                  ("monthly_budgets", len(monthly_budgets)), ("allocations", len(allocations)),
                  ("expenses", len(expenses))])),
    ("sums", Obj([("expected_monthly_income", money(total([household], "expected_monthly_income"))),
                  ("monthly_budgets", money(total(monthly_budgets, "monthly_budget"))),
                  ("allocations", money(total(allocations, "allocation"))),
                  ("expenses", money(total(expenses, "amount")))])),
    ("expenses_by_month", [Obj([("month", k), ("amount", money(by_month[k]))]) for k in sorted(by_month)]),
])

TAKEN_AT = "2026-12-18T09:30:00.000Z"
backup = Obj([
    ("format_version", 1),
    ("taken_at", TAKEN_AT),
    ("app_version", "0.1.0-alpha.5"),
    ("household_id", HOUSEHOLD),
    ("totals", totals),
    *[(n, sections[n]) for n in SECTIONS],
])

file_name = "afloat-%s-20261218-093000-manual-fv1-%s.json.gz" % (HOUSEHOLD, change_hash[:12])

comment = [
    "The Backup file's golden (#321, contract/backup-format.md, BOOTSTRAP.md §6). `backup` is the file as a",
    "reader sees it; the file's bytes are that object compacted (every space and newline outside a string removed,",
    "no trailing newline, keys in the order written here), which is also what a test compares a written file to:",
    "the gzip of it is not golden, its bytes are not stable across Go releases, so `.gz` is only ever a decode test.",
    "`change_hash` is the SHA-256 of the eight sections (`household` to `expenses`, serialised as the file serialises",
    "them, in canonical row order, wrapped in one object and nothing else), as 64 lowercase hex; `file_name` is the",
    "name a manual Backup of it, taken at `taken_at`, would carry: its last segment is the first 12 hex.",
    "The Household's `period_start_day` is 25, so a calendar month is not a Period, which is what `expenses_by_month`",
    "is for (D6: it deliberately does not read Budget Periods).",
    "Covered on purpose: a soft-deleted Pocket, Category, User and Expense (the Bin, one with a name a live row also",
    "holds, which a deleted row may), an inactive Pocket and an inactive Category, both Kinds (`bucket`), a refund",
    "(a negative amount), the largest amount the schema holds, the smallest,",
    "a null `occurred_time`, `category_id`, `description` and `allocation`, an allocation of zero, two Users with",
    "different `time_zone`s, a sole-owner Expense, Expenses in two calendar months, two Budget Periods, and a",
    "category name and descriptions that the string rules must escape (`\"`, `\\`, a tab, U+2028) or leave alone",
    "(`&`, `<`, `>`, accented and CJK letters, an emoji, a combining mark, right-to-left text). Every string is one the handlers store as it is (none ends in whitespace, which a write trims), so a Restore takes the file. The rows are one to a line. A sum past 9223372036854775807 once",
    "scaled by 10^4 (which no 64-bit integer holds) needs more than 922 rows of the largest amount, too many to read",
    "here, so the writer's unit test in #322 proves that case instead of this file.",
    "The totals and the hash were computed from the rows by a small script that follows the spec's rules and reads no",
    "backend code, as dashboard.json's were: exact integers at four decimals. They are never typed by hand; a change to the backed-up columns changes the spec first, then",
    "the rows in scripts/backup-golden.py, then the totals and the hash by running it, and the slice-2 test that writes",
    "this file from the same rows is what proves the writer and the spec agree.",
]

doc = Obj([("_comment", comment), ("file_name", file_name), ("change_hash", change_hash), ("backup", backup)])
out = pretty(doc) + "\n"
path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "contract", "testdata", "backup.json")
with open(path, "w", encoding="utf-8", newline="\n") as f:
    f.write(out)

json.loads(out)  # the wrapper is valid JSON
json.loads(compact(backup))
print("hash", change_hash)
print("file", file_name)
print("rows", compact(totals))
