// The development seed: an invented Household (IDR, Asia/Jakarta, two adults and a kid)
// with months of history, written through the API of a running `make backend-dev`.
// For development only: it is not the public demo's seed, which is held (#223).
//
//   make seed          fresh: an empty database; registers, sets up, backfills --months (6)
//   make seed-topup    topup: the seeded Household; fills the last --days (14) up to now
//
// Options: --base (backend origin, http://127.0.0.1:16731), --db (the database file,
// fresh only), --email (demo@afloat.test), --password (afloat-demo-pass).
//
// fresh writes the earliest Period's Budget row with the sqlite3 shell: the API cannot
// name a Period before the Household's first Budget. Everything else goes through the
// API. Each Expense id is derived from its day and slot, so a re-run over the same days
// adds nothing (POST is idempotent on the client id); today gets only what has happened
// by now, so a later topup adds the rest of the day.
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";

const args = process.argv.slice(2);
const mode = args[0];
const opt = (k, d) => {
  const i = args.indexOf(`--${k}`);
  return i >= 0 ? args[i + 1] : d;
};
const ORIGIN = opt("base", "http://127.0.0.1:16731");
const DB = opt("db", ".run/dev/afloat.db");
const EMAIL = opt("email", "demo@afloat.test");
const PASSWORD = opt("password", "afloat-demo-pass");
if (!["fresh", "topup"].includes(mode)) {
  console.error("usage: node scripts/seed-dev.mjs fresh|topup [--months N] [--days N] [--base URL] [--db PATH]");
  process.exit(2);
}

let cookie = "";
async function call(method, path, body, { ok = [] } = {}) {
  const r = await fetch(`${ORIGIN}/api${path}`, {
    method,
    headers: { "Content-Type": "application/json", Origin: ORIGIN, Cookie: cookie },
    body: body ? JSON.stringify(body) : undefined,
  });
  const sc = r.headers.getSetCookie?.() ?? [];
  if (sc.length) cookie = sc.map((c) => c.split(";")[0]).join("; ");
  const t = await r.text();
  if (r.status >= 300 && !ok.includes(r.status)) throw new Error(`${method} ${path} -> ${r.status} ${t}`);
  return t ? JSON.parse(t) : null;
}

// ---- deterministic randomness -------------------------------------------------
const hashBytes = (s) => createHash("sha256").update(s).digest();
function rng(seed) {
  let x = hashBytes(seed).readUInt32LE(0) || 1;
  return () => {
    x ^= x << 13; x >>>= 0; x ^= x >>> 17; x ^= x << 5; x >>>= 0;
    return x / 2 ** 32;
  };
}
function idFor(key, ms) {
  const b = hashBytes(`afloat-seed:${key}`).subarray(0, 16);
  for (let i = 0; i < 6; i++) b[i] = Number((BigInt(ms) >> BigInt(8 * (5 - i))) & 0xffn);
  b[6] = (b[6] & 0x0f) | 0x70;
  b[8] = (b[8] & 0x3f) | 0x80;
  const h = b.toString("hex");
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}
const money = (n) => `${Math.round(n)}.0000`;

// ---- the Household's shape ----------------------------------------------------
const POCKETS = ["Cash", "Bank", "Credit card", "E-wallet"];
// alloc: [before raise, after raise]; the Monthly Budget rose from 20M to 22M two Periods ago.
const CATEGORIES = [
  { name: "Groceries", bucket: "daily", alloc: [2900000, 3200000] },
  { name: "Eating out", bucket: "daily", alloc: [1600000, 1800000] },
  { name: "Transport", bucket: "daily", alloc: [600000, 700000] },
  { name: "Fuel", bucket: "daily", alloc: [700000, 700000] },
  { name: "Coffee", bucket: "daily", alloc: [500000, 500000] },
  { name: "Household", bucket: "daily", alloc: [600000, 600000] },
  { name: "Health", bucket: "daily", alloc: [400000, 400000] },
  { name: "Kids", bucket: "daily", alloc: [750000, 800000] },
  { name: "Gifts", bucket: "daily", alloc: [null, null] },
  { name: "Fun", bucket: "daily", alloc: [600000, 600000] },
  { name: "Rent", bucket: "commitment", alloc: [6500000, 6500000] },
  { name: "School", bucket: "commitment", alloc: [1750000, 1750000] },
  { name: "Electricity", bucket: "commitment", alloc: [800000, 900000] },
  { name: "Water", bucket: "commitment", alloc: [250000, 250000] },
  { name: "Internet", bucket: "commitment", alloc: [450000, 450000] },
  { name: "Phone", bucket: "commitment", alloc: [300000, 300000] },
  { name: "Insurance", bucket: "commitment", alloc: [1200000, 1200000] },
];
const BUDGET = [20000000, 22000000];

// Bills: [category, day of month, amount range, pocket, description]
const BILLS = [
  ["Rent", 1, [6500000, 6500000], "Bank", "Rent"],
  ["School", 3, [1750000, 1750000], "Bank", "School fees"],
  ["Electricity", 5, [690000, 1040000], "E-wallet", "PLN token"],
  ["Water", 8, [170000, 265000], "Bank", "Water bill"],
  ["Internet", 10, [449000, 449000], "Credit card", "Home internet"],
  ["Phone", 12, [150000, 150000], "E-wallet", "Phone plan"],
  ["Phone", 12, [100000, 150000], "E-wallet", "Phone plan (2nd line)"],
  ["Insurance", 15, [1185000, 1185000], "Bank", "Health insurance"],
  ["Fun", 18, [186000, 186000], "Credit card", "Streaming"],
];

const pick = (r, a) => a[Math.floor(r() * a.length)];
const between = (r, lo, hi, step = 1000) => Math.round((lo + r() * (hi - lo)) / step) * step;
const hhmm = (r, lo, hi) => {
  const m = Math.floor((lo + r() * (hi - lo)) * 60);
  return `${String(Math.floor(m / 60)).padStart(2, "0")}:${String(m % 60).padStart(2, "0")}`;
};

// One day's Expenses. Slot names keep ids stable across runs.
function dayPlan(date) {
  const r = rng(`day:${date}`);
  const d = new Date(`${date}T00:00:00Z`);
  const dow = d.getUTCDay(); // 0 Sun
  const dom = d.getUTCDate();
  const weekend = dow === 0 || dow === 6;
  const mood = 0.8 + rng(`month:${date.slice(0, 7)}`)() * 0.25; // some months run hot
  const december = date.slice(5, 7) === "12";
  const out = [];
  const add = (slot, cat, amount, pocket, desc, time) =>
    out.push({ slot, cat, amount, pocket, desc: r() < 0.2 && cat ? null : desc, time: r() < 0.15 ? null : time });

  for (const [cat, day, [lo, hi], pocket, desc] of BILLS)
    if (dom === day) add(`bill:${cat}:${desc}`, cat, between(r, lo, hi), pocket, desc, hhmm(r, 7, 10));

  if (!weekend && r() < 0.75)
    add("coffee", "Coffee", between(r, 22000, 58000, 500), pick(r, ["E-wallet", "E-wallet", "Cash"]),
      pick(r, ["Iced latte", "Kopi susu", "Flat white", "Coffee + pastry"]), hhmm(r, 7.5, 10));
  if (!weekend && r() < 0.8)
    add("commute", "Transport", between(r, 12000, 48000, 500), "E-wallet",
      pick(r, ["Ojek to office", "Commuter train top-up", "Taxi home", "Ojek home"]), hhmm(r, 7, 19));
  if (!weekend && r() < 0.4)
    add("lunch", "Eating out", between(r, 25000, 70000, 500), pick(r, ["Cash", "E-wallet"]),
      pick(r, ["Lunch", "Nasi padang", "Bakso", "Office canteen", "Noodles"]), hhmm(r, 11.5, 13.5));
  if (dow === 6)
    add("weekly-shop", "Groceries", between(r, 380000, 720000, 50) * mood, pick(r, ["Credit card", "Bank"]),
      "Weekly shop", hhmm(r, 9, 12));
  if (r() < 0.25)
    add("top-up", "Groceries", between(r, 35000, 220000, 50), pick(r, ["Cash", "E-wallet"]),
      pick(r, ["Minimarket", "Wet market veg", "Eggs and bread", "Fruit", "Rice"]), hhmm(r, 6, 20));
  if (weekend && r() < 0.5)
    add("meal-out", "Eating out", between(r, 140000, 380000, 500) * mood, pick(r, ["Credit card", "E-wallet"]),
      pick(r, ["Family dinner", "Sunday lunch", "Sushi", "Pizza night", "Satay", "Dim sum"]), hhmm(r, 12, 20.5));
  if (Math.floor(d.getTime() / 864e5) % 9 === 0 || r() < 0.03)
    add("fuel", "Fuel", between(r, 150000, 320000), pick(r, ["Cash", "Credit card"]), "Petrol", hhmm(r, 7, 18));
  if (r() < 0.1)
    add("household", "Household", between(r, 35000, 380000, 500), pick(r, ["E-wallet", "Credit card"]),
      pick(r, ["Detergent and soap", "Light bulbs", "Gas cylinder", "Laundry", "Drinking water", "Cleaning help"]), hhmm(r, 9, 20));
  if (r() < 0.2)
    add("kids", "Kids", between(r, 20000, 180000, 500), pick(r, ["Cash", "E-wallet", "Credit card"]),
      pick(r, ["Snacks", "School supplies", "Swimming lesson", "Diapers", "Toy", "Pocket money"]), hhmm(r, 7, 19));
  if (r() < 0.06)
    add("health", "Health", between(r, 45000, r() < 0.2 ? 850000 : 320000, 500), pick(r, ["Cash", "Credit card"]),
      pick(r, ["Pharmacy", "Vitamins", "Clinic visit", "Dentist"]), hhmm(r, 9, 20));
  if (weekend && r() < 0.25 * mood)
    add("fun", "Fun", between(r, 50000, 300000, 500), pick(r, ["Credit card", "E-wallet"]),
      pick(r, ["Cinema", "Playground", "Books", "Museum", "Bowling"]), hhmm(r, 13, 21));
  if (r() < (december && dom >= 15 && dom <= 26 ? 0.3 : 0.025))
    add("gift", "Gifts", between(r, 150000, 750000, 5000), "Credit card",
      pick(r, ["Birthday present", "Wedding gift", "Christmas presents", "Hampers"]), hhmm(r, 10, 21));
  if (r() < 0.04)
    add("misc", null, between(r, 10000, 150000, 500), "Cash",
      pick(r, ["Parking", "Tip", "Donation", "Photocopy", null]), hhmm(r, 8, 21));
  if (r() < 0.03)
    add("refund", pick(r, ["Groceries", "Household", "Kids"]), -between(r, 25000, 180000, 500), "Credit card",
      "Refund", hhmm(r, 10, 18));
  return out;
}

// ---- helpers over the API -----------------------------------------------------
async function itemsOf(path) {
  const res = await call("GET", path);
  return res.items ?? res;
}
function ymRange(fromYm, toYm) {
  const out = [];
  let [y, m] = fromYm.split("-").map(Number);
  const [ty, tm] = toYm.split("-").map(Number);
  while (y < ty || (y === ty && m <= tm)) {
    out.push(`${y}-${String(m).padStart(2, "0")}`);
    if (++m > 12) { m = 1; y++; }
  }
  return out;
}
const addDays = (date, n) => new Date(Date.parse(`${date}T00:00:00Z`) + n * 864e5).toISOString().slice(0, 10);

async function seedDays(from, to, me, pocketIds, catIds) {
  const nowHM = new Intl.DateTimeFormat("en-GB", { timeZone: me.time_zone, hour: "2-digit", minute: "2-digit", hourCycle: "h23" }).format(new Date());
  let n = 0;
  for (let day = from; day <= to; day = addDays(day, 1)) {
    for (const e of dayPlan(day)) {
      if (day === me.today && (e.time ?? "12:00") > nowHM) continue;
      const body = {
        id: idFor(`${day}:${e.slot}`, Date.parse(`${day}T${e.time ?? "12:00"}:00+07:00`)),
        amount: money(e.amount),
        pocket_id: pocketIds[e.pocket],
        occurred_on: day,
      };
      if (e.cat) body.category_id = catIds[e.cat];
      if (e.time) body.occurred_time = e.time;
      if (e.desc) body.description = e.desc;
      await call("POST", "/expenses", body);
      n++;
    }
  }
  return n;
}

// ---- modes --------------------------------------------------------------------
try {
  await fetch(`${ORIGIN}/api/health`);
} catch {
  console.error(`no backend at ${ORIGIN}: start make backend-dev first`);
  process.exit(1);
}
if (mode === "fresh") {
  const months = Number(opt("months", "6"));
  const users = execFileSync("sqlite3", ["-readonly", DB, "SELECT count(*) FROM users;"], { encoding: "utf8" }).trim();
  if (users !== "0") {
    console.error(`${DB} already holds ${users} User(s): seed wants an empty database (make db-reset, restart make backend-dev, make seed), or run make seed-topup`);
    process.exit(1);
  }
  await call("POST", "/auth/local/register", { email: EMAIL, password: PASSWORD, user_display_name: "Demo" });
  await call("POST", "/onboarding/choice", { found: true, household_display_name: "Demo Household", pocket_display_name: "Cash" });
  for (const name of POCKETS.slice(1)) await call("POST", "/pockets", { id: idFor(`pocket:${name}`, Date.now()), pocket_display_name: name });
  for (const c of CATEGORIES)
    await call("POST", "/categories", { id: idFor(`cat:${c.name}`, Date.now()), category_display_name: c.name, bucket: c.bucket });

  const me = await call("GET", "/me");
  const current = (await call("PATCH", "/budget", { monthly_budget: money(BUDGET[1]) })).period?.year_month ?? me.today.slice(0, 7);
  const [cy, cm] = current.split("-").map(Number);
  const first = new Date(Date.UTC(cy, cm - 1 - months, 1)).toISOString().slice(0, 7);

  // The API cannot name a Period before the first one with a Budget: give it one row.
  const stamp = new Date().toISOString().replace(/\.(\d{3})\d*Z$/, ".$1Z");
  execFileSync("sqlite3", ["-cmd", ".timeout 5000", DB,
    `INSERT INTO budgets (household_id, year_month, created_at) VALUES ('${me.household.id}', '${first}', '${stamp}');
     INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES ('${me.household.id}', '${first}', ${BUDGET[0] * 10000}, '${stamp}');`]);

  const cats = Object.fromEntries((await itemsOf("/categories")).map((c) => [c.category_display_name, c.id]));
  const periods = ymRange(first, current);
  for (const [i, ym] of periods.entries()) {
    const v = i >= periods.length - 2 ? 1 : 0;
    await call("PATCH", `/budget?period=${ym}`, {
      monthly_budget: money(BUDGET[v]),
      allocations: CATEGORIES.map((c) => ({ category_id: cats[c.name], allocation: c.alloc[v] === null ? null : money(c.alloc[v]) })),
    });
  }
  const pockets = Object.fromEntries((await itemsOf("/pockets")).map((p) => [p.pocket_display_name, p.id]));
  const n = await seedDays(`${first}-01`, me.today, me, pockets, cats);
  console.log(`fresh: ${periods.length} Periods (${first}..${current}), ${n} Expenses through ${me.today}`);
} else {
  await call("POST", "/auth/local/login", { email: EMAIL, password: PASSWORD });
  const me = await call("GET", "/me");
  await call("GET", "/budget"); // materialises a new Period if one has started
  const cats = Object.fromEntries((await itemsOf("/categories")).map((c) => [c.category_display_name, c.id]));
  const pockets = Object.fromEntries((await itemsOf("/pockets")).map((p) => [p.pocket_display_name, p.id]));
  const missing = [...new Set([...POCKETS.filter((p) => !pockets[p]), ...CATEGORIES.map((c) => c.name).filter((c) => !cats[c])])];
  if (missing.length) throw new Error(`not the seed Household (missing ${missing.join(", ")}): run fresh on an empty DB`);
  const days = Number(opt("days", "14"));
  const n = await seedDays(addDays(me.today, -days), me.today, me, pockets, cats);
  console.log(`topup: ${n} Expenses offered for the last ${days} days through ${me.today} (re-runs are no-ops)`);
}
