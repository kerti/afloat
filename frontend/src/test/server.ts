import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import type { components } from "@/api/schema.gen";

type Me = components["schemas"]["Me"];
type ErrorBody = components["schemas"]["Error"];
type RegisterBody = components["schemas"]["LocalRegisterRequest"];
type UpdateHouseholdBody = components["schemas"]["UpdateHouseholdRequest"];
type UpdateMeBody = components["schemas"]["UpdateMeRequest"];
type ChangeEmailBody = components["schemas"]["ChangeEmailRequest"];
type ChangePasswordBody = components["schemas"]["ChangePasswordRequest"];
type User = components["schemas"]["User"];
type Pocket = components["schemas"]["Pocket"];
type CreatePocketBody = components["schemas"]["CreatePocketRequest"];
type UpdatePocketBody = components["schemas"]["UpdatePocketRequest"];
type Category = components["schemas"]["Category"];
type CreateCategoryBody = components["schemas"]["CreateCategoryRequest"];
type UpdateCategoryBody = components["schemas"]["UpdateCategoryRequest"];
type Expense = components["schemas"]["Expense"];
type CreateExpenseBody = components["schemas"]["CreateExpenseRequest"];
type UpdateExpenseBody = components["schemas"]["UpdateExpenseRequest"];
type Budget = components["schemas"]["Budget"];
type Dashboard = components["schemas"]["Dashboard"];
type UpdateBudgetBody = components["schemas"]["UpdateBudgetRequest"];
type JoinBody = components["schemas"]["LocalJoinRequest"];
type InvitationPreview = components["schemas"]["InvitationPreview"];
type Invitation = components["schemas"]["Invitation"];
type CreateInvitationBody = components["schemas"]["CreateInvitationRequest"];
type ChoiceBody = components["schemas"]["OnboardingChoiceRequest"];

// The handshake a registration opens, as the fake server holds it.
export type Handshake = { email: string; user_display_name: string; locale: string };

export type State = {
  signedIn: boolean;
  me: Me;
  handshake?: Handshake | null;
  // Defaults to open. Set false to run an instance with AFLOAT_FOUNDING_DISABLED.
  foundingOpen?: boolean;
  // What the fake server was sent, for a test to assert on.
  registered?: RegisterBody;
  committed?: ChoiceBody;
  // The fake server's live Invitations by token (POST /invitations/lookup
  // answers 409 for any other), every token it was asked about, and every
  // POST /auth/local/join body. A join spends its token and signs in.
  invitations?: Record<string, InvitationPreview>;
  lookups?: string[];
  joins?: JoinBody[];
  // The Household's pending Invitations as GET /invitations lists them, oldest
  // first, every POST /invitations body, and the id of every DELETE. A create
  // appends and answers `inviteToken`; `inviteFails` makes the next create
  // answer that code instead (then cleared). A revoke of an id not listed is 404.
  pendingInvitations?: Invitation[];
  invitationPosts?: CreateInvitationBody[];
  invitationRevokes?: string[];
  inviteToken?: string;
  inviteFails?: { status: number; code: ErrorBody["code"]; args?: ErrorBody["args"] };
  // A code the next join answers with instead of applying (then cleared).
  joinFails?: { status: number; code: ErrorBody["code"]; args?: ErrorBody["args"] };
  // Every PATCH /household body, in order.
  patches?: UpdateHouseholdBody[];
  // Every PATCH /me body, change-email body and change-password body, in order.
  mePatches?: UpdateMeBody[];
  emailChanges?: ChangeEmailBody[];
  passwordChanges?: ChangePasswordBody[];
  // The fake server's Users, in the order given (GET /users, which sorts by name). Absent: the caller
  // alone, as `me` stands. Set it to two for a Household with another member.
  users?: User[];
  // The fake server's Pockets in the order given (the real one sorts by name), and every POST /pockets body
  // it was sent, for a test to assert on.
  pockets?: Pocket[];
  pocketPosts?: CreatePocketBody[];
  // Every PATCH /pockets/{id} body, in order.
  pocketPatches?: UpdatePocketBody[];
  // Pockets the fake server has soft-deleted, and the ids of every DELETE and put-back, in order.
  deletedPockets?: Pocket[];
  pocketDeletes?: string[];
  pocketPutBacks?: string[];
  // The Pocket capture offers first (GET /pockets `default_pocket_id`).
  defaultPocketId?: string;
  // How many GET /pockets the app made: a delete or put-back moves the default
  // Pocket, so it must refetch the list.
  pocketReads?: number;
  // The fake server's Expenses, newest first, every POST /expenses body it was
  // sent, and how many a GET /expenses page holds (default 25).
  expenses?: Expense[];
  expensePosts?: CreateExpenseBody[];
  // Every PATCH /expenses/{id}, in order, with the id it named.
  expensePatches?: { id: string; body: UpdateExpenseBody }[];
  expensePageSize?: number;
  // The query string of every GET /expenses, and the id of every GET /expenses/{id}.
  expenseListQueries?: string[];
  expenseGets?: string[];
  // The Recycle Bin, last deleted first (GET /expenses?deleted=true), and the
  // ids of every DELETE and put-back of an Expense, in order.
  deletedExpenses?: Expense[];
  expenseDeletes?: string[];
  expensePutBacks?: string[];
  // Ids of Pockets an Expense references: DELETE answers 409 POCKET_IN_USE.
  pocketsInUse?: string[];
  // The fake server's Categories in the order given (the real one sorts by name), and every POST /categories
  // body it was sent.
  categories?: Category[];
  categoryPosts?: CreateCategoryBody[];
  // Every PATCH /categories/{id}, in order, with the id it named.
  categoryPatches?: { id: string; body: UpdateCategoryBody }[];
  // Categories the fake server has soft-deleted, and the ids of every DELETE and put-back, in order.
  deletedCategories?: Category[];
  categoryDeletes?: string[];
  categoryPutBacks?: string[];
  // Ids of Categories that hold an allocation in an earlier Period: DELETE answers 409 CATEGORY_IN_USE.
  categoriesInUse?: string[];
  // Allocations set aside while their Category is deleted, so put back returns them exactly.
  deletedAllocations?: Budget["allocations"];
  // Where each deleted Category sat in the list, so put back returns it to its place (the list is by created_at).
  deletedCategoryIndex?: Record<string, number>;
  // A code the next PATCH /budget answers with instead of applying (then cleared).
  budgetPatchFails?: ErrorBody["code"];
  // The next PATCH /categories/:id is refused with this code and writes nothing.
  categoryPatchFails?: ErrorBody["code"];
  // The fake server's Budget for the current Period (absent: a first read
  // answers an empty one), and every PATCH /budget body, in order.
  budget?: Budget;
  budgetPatches?: UpdateBudgetBody[];
  // What GET and PATCH /budget?period= answer for a past Period, by its
  // `year_month`: a label in `dashboard.periods` with no entry is a gap (its
  // window, no Monthly Budget, no allocations); one outside that list is
  // refused as the server does. The `period` of each GET and PATCH /budget, in
  // order: null when it was left out.
  pastBudgets?: Record<string, Budget>;
  budgetRequests?: (string | null)[];
  budgetPatchPeriods?: (string | null)[];
  // What GET /dashboard answers (absent: the currency and the Period, a Household with no
  // Monthly Budget), and how many reads the app made: a write that can move a
  // figure must refetch it.
  dashboard?: Dashboard;
  dashboardReads?: number;
  // What GET /dashboard?period= answers for a past Period, by its `year_month`.
  // A label in `dashboard.periods` with no entry here is answered as a gap
  // (the Period and the list alone); one outside that list is refused as the
  // server does (`VALIDATION {period, pattern|invalid}`), and the current
  // Period is the same as no `period`.
  pastDashboards?: Record<string, Dashboard>;
  // The `period` of each GET /dashboard, in order: null when it was left out.
  dashboardRequests?: (string | null)[];
  // The one password the fake server accepts as "current". Defaults to the
  // login fixture's.
  password?: string;
};

// Shapes are the generated contract types, so a contract change that breaks
// these fixtures fails the typecheck rather than drifting silently.
export const alice: Me = {
  id: "0192f0a0-0000-7000-8000-0000000000a1",
  email: "alice@example.com",
  user_display_name: "Alice",
  locale: "en-GB",
  time_zone: "Asia/Jakarta",
  today: "2026-11-25",
  mail_enabled: false,
  appearance: "system",
  household: {
    id: "0192f0a0-0000-7000-8000-000000000001",
    household_display_name: "Test Household",
    reporting_currency: "IDR",
    period_start_day: 1,
    day_starts_at: "04:00",
    allowance_mode: "adaptive",
  },
};

// A Household's first read of a Period: a window and nothing planned yet.
export const emptyBudget: Budget = {
  period: { year_month: "2026-11", starts_on: "2026-11-01", ends_on: "2026-11-30" },
  allocations: [],
  commitments_budget: "0.0000",
};

// The Budget's figures from its allocations, as the server computes them (exact,
// four decimals, the Daily Pool and Unallocated only once a Monthly Budget is set).
// An amount at exactly four decimals, as the server answers it.
function canonicalAmount(a: string): string {
  const [int = "0", frac = ""] = a.split(".");
  return `${int}.${frac.padEnd(4, "0")}`;
}

function withFigures(b: Budget, categories: Category[]): Budget {
  const sum = (bucket: Category["bucket"]) =>
    b.allocations
      .filter((a) => categories.find((c) => c.id === a.category_id)?.bucket === bucket)
      .reduce((n, a) => n + Number(a.allocation), 0);
  const fixed = (n: number) => n.toFixed(4);
  const commitments = sum("commitment");
  return {
    ...b,
    commitments_budget: fixed(commitments),
    ...(b.monthly_budget !== undefined && {
      daily_pool: fixed(Number(b.monthly_budget) - commitments),
      unallocated: fixed(Number(b.monthly_budget) - commitments - sum("daily")),
    }),
  };
}

// The Period fields every GET /dashboard carries: the current Period, alone in
// the list. Tests that need past Periods build their own.
export const currentPeriod = (hasBudget = true): Pick<Dashboard, "period" | "periods"> => {
  const period = {
    year_month: "2026-11",
    starts_on: "2026-11-01",
    ends_on: "2026-11-30",
    is_current: true,
    has_budget: hasBudget,
  };
  return { period, periods: [period] };
};

export const envelope = (code: ErrorBody["code"], args?: ErrorBody["args"]): ErrorBody =>
  args ? { code, args } : { code };

// Default: signed out, local login enabled, alice/correct-horse signs in, and
// anyone else may register and found a Household (alice's address is taken).
// The Budget a `?period=` names: undefined for the current Period (or none), the
// Period's Budget (a gap when none was seeded), or the server's refusal.
function pastBudgetOf(state: State, period: string | null): Budget | Response | undefined {
  if (period === null) return undefined;
  if (!/^[0-9]{4}-(0[1-9]|1[0-2])$/.test(period)) {
    return HttpResponse.json(envelope("VALIDATION", { field: "period", rule: "pattern" }), {
      status: 400,
    });
  }
  const listed = (state.dashboard ?? { ...currentPeriod(false) }).periods;
  const named = listed.find((p) => p.year_month === period);
  if (!named) {
    return HttpResponse.json(envelope("VALIDATION", { field: "period", rule: "invalid" }), {
      status: 400,
    });
  }
  if (named.is_current) return undefined;
  return (
    state.pastBudgets?.[period] ?? {
      period: { year_month: named.year_month, starts_on: named.starts_on, ends_on: named.ends_on },
      allocations: [],
      commitments_budget: "0.0000",
    }
  );
}

export function defaultHandlers(state: State = { signedIn: false, me: alice }) {
  return [
    http.get("/api/auth/methods", () =>
      HttpResponse.json({
        local: true,
        google: false,
        founding_open: state.foundingOpen ?? true,
      }),
    ),
    http.get("/api/me", () =>
      state.signedIn
        ? HttpResponse.json(state.me)
        : HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 }),
    ),
    http.post("/api/auth/local/login", async ({ request }) => {
      const body = (await request.json()) as { email: string; password: string };
      if (body.email === state.me.email && body.password === "correct-horse") {
        state.signedIn = true;
        return new HttpResponse(null, { status: 204 });
      }
      return HttpResponse.json(envelope("INVALID_CREDENTIALS"), { status: 401 });
    }),
    http.post("/api/auth/local/register", async ({ request }) => {
      const body = (await request.json()) as RegisterBody;
      if (body.email === alice.email) {
        return HttpResponse.json(envelope("EMAIL_TAKEN"), { status: 409 });
      }
      if ([...body.password].length < 10) {
        return HttpResponse.json(envelope("WEAK_PASSWORD", { reason: "min" }), { status: 400 });
      }
      if (body.password === "password1234") {
        return HttpResponse.json(envelope("WEAK_PASSWORD", { reason: "breached" }), {
          status: 400,
        });
      }
      state.registered = body;
      state.handshake = {
        email: body.email,
        user_display_name: body.user_display_name ?? body.email.split("@")[0]!,
        locale: body.locale ?? "en-GB",
      };
      return new HttpResponse(null, { status: 204 });
    }),
    http.post("/api/invitations/lookup", async ({ request }) => {
      const { token } = (await request.json()) as { token: string };
      (state.lookups ??= []).push(token);
      const preview = state.invitations?.[token];
      return preview
        ? HttpResponse.json(preview)
        : HttpResponse.json(envelope("INVITATION_NO_LONGER_VALID"), { status: 409 });
    }),
    http.post("/api/auth/local/join", async ({ request }) => {
      const body = (await request.json()) as JoinBody;
      (state.joins ??= []).push(body);
      if (state.joinFails) {
        const { status, code, args } = state.joinFails;
        state.joinFails = undefined;
        return HttpResponse.json(envelope(code, args), { status });
      }
      if (!state.invitations?.[body.token]) {
        return HttpResponse.json(envelope("INVITATION_NO_LONGER_VALID"), { status: 409 });
      }
      delete state.invitations[body.token];
      state.signedIn = true;
      return new HttpResponse(null, { status: 204 });
    }),
    http.get("/api/onboarding/options", () =>
      state.handshake
        ? HttpResponse.json({
            email: state.handshake.email,
            user_display_name: state.handshake.user_display_name,
            founding_open: state.foundingOpen ?? true,
          })
        : HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 }),
    ),
    http.post("/api/onboarding/choice", async ({ request }) => {
      const body = (await request.json()) as ChoiceBody;
      const hs = state.handshake;
      if (!hs) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      if (state.foundingOpen === false) {
        return HttpResponse.json(envelope("FOUNDING_DISABLED"), { status: 403 });
      }
      state.committed = body;
      // Founding creates the one Pocket, as the server does.
      state.pockets = [
        {
          id: "0192f0a0-0000-7000-8000-0000000000b1",
          pocket_display_name: body.pocket_display_name.trim(),
          active: true,
        },
      ];
      state.handshake = null;
      state.signedIn = true;
      state.me = {
        ...alice,
        email: hs.email,
        user_display_name: hs.user_display_name,
        locale: hs.locale as Me["locale"],
        household: {
          ...alice.household,
          household_display_name: body.household_display_name.trim(),
        },
      };
      return new HttpResponse(null, { status: 204 });
    }),
    http.patch("/api/household", async ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as UpdateHouseholdBody;
      (state.patches ??= []).push(body);
      const { expected_monthly_income: income, ...rest } = body;
      const household = { ...state.me.household, ...rest };
      if (income === null) delete household.expected_monthly_income;
      else if (income !== undefined) household.expected_monthly_income = income;
      state.me = { ...state.me, household };
      return HttpResponse.json(state.me.household);
    }),
    http.patch("/api/me", async ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as UpdateMeBody;
      (state.mePatches ??= []).push(body);
      state.me = { ...state.me, ...body };
      return HttpResponse.json(state.me);
    }),
    http.post("/api/auth/local/change-email", async ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as ChangeEmailBody;
      (state.emailChanges ??= []).push(body);
      if (body.current_password !== (state.password ?? "correct-horse")) {
        return HttpResponse.json(envelope("INVALID_CURRENT_PASSWORD"), { status: 403 });
      }
      state.me = { ...state.me, email: body.email };
      return HttpResponse.json(state.me);
    }),
    http.post("/api/auth/local/change-password", async ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as ChangePasswordBody;
      (state.passwordChanges ??= []).push(body);
      if (body.current_password !== (state.password ?? "correct-horse")) {
        return HttpResponse.json(envelope("INVALID_CURRENT_PASSWORD"), { status: 403 });
      }
      state.password = body.new_password;
      return new HttpResponse(null, { status: 204 });
    }),
    // The Settings index counts the Backups; the Backups page's own tests
    // bring their own handlers.
    http.get("/api/backups", () => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      return HttpResponse.json({ items: [], offsite_state: "not_set" });
    }),
    // The Backups page's passphrase part reads whether one is set.
    http.get("/api/backups/passphrase", () => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      return HttpResponse.json({ set: false, key_generation: 0 });
    }),
    http.get("/api/users", () => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      return HttpResponse.json({
        items: state.users ?? [{ id: state.me.id, user_display_name: state.me.user_display_name }],
      });
    }),
    http.get("/api/invitations", () => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      return HttpResponse.json({ items: state.pendingInvitations ?? [] });
    }),
    http.post("/api/invitations", async ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as CreateInvitationBody;
      (state.invitationPosts ??= []).push(body);
      if (state.inviteFails) {
        const { status, code, args } = state.inviteFails;
        state.inviteFails = undefined;
        return HttpResponse.json(envelope(code, args), { status });
      }
      const invitation: Invitation = {
        id: `0192f0a0-0000-7000-8000-00000000c${String((state.pendingInvitations?.length ?? 0) + 1).padStart(3, "0")}`,
        invited_email: body.invited_email.trim().toLowerCase(),
        created_at: "2026-11-25T03:00:00Z",
        expires_at: "2026-11-28T03:00:00Z",
      };
      (state.pendingInvitations ??= []).push(invitation);
      return HttpResponse.json(
        { invitation, token: state.inviteToken ?? "invite-test-token-".padEnd(43, "x") },
        { status: 201 },
      );
    }),
    http.delete("/api/invitations/:id", ({ params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const id = params.id as string;
      (state.invitationRevokes ??= []).push(id);
      const list = state.pendingInvitations ?? [];
      if (!list.some((i) => i.id === id)) {
        return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      }
      state.pendingInvitations = list.filter((i) => i.id !== id);
      return new HttpResponse(null, { status: 204 });
    }),
    http.get("/api/pockets", () => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      state.pocketReads = (state.pocketReads ?? 0) + 1;
      return HttpResponse.json({
        items: state.pockets ?? [],
        ...(state.defaultPocketId !== undefined && { default_pocket_id: state.defaultPocketId }),
      });
    }),
    http.get("/api/expenses", ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      // The cursor is opaque to the client; here it is the offset of the next row.
      const params = new URL(request.url).searchParams;
      const offset = Number(params.get("after") ?? 0);
      const size = state.expensePageSize ?? 25;
      const live = state.expenses ?? [];
      (state.expenseListQueries ??= []).push(request.url.split("?")[1] ?? "");
      if (params.get("deleted") === "true") {
        const bin = state.deletedExpenses ?? [];
        const binItems = bin.slice(offset, offset + size);
        return HttpResponse.json({
          items: binItems,
          ...(offset + size < bin.length && { next: String(offset + size) }),
        });
      }
      // `uncategorised_count` is of the whole live list, whatever the filter.
      const uncategorised_count = live.filter((e) => e.category_id === undefined).length;
      const all =
        params.get("uncategorised") === "true"
          ? live.filter((e) => e.category_id === undefined)
          : live;
      const items = all.slice(offset, offset + size);
      const more = offset + size < all.length;
      return HttpResponse.json({
        items,
        ...(more && { next: String(offset + size) }),
        uncategorised_count,
      });
    }),
    http.get("/api/expenses/:id", ({ params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      (state.expenseGets ??= []).push(String(params.id));
      const held = state.expenses?.find((e) => e.id === params.id);
      return held
        ? HttpResponse.json(held)
        : HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
    }),
    http.post("/api/expenses", async ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as CreateExpenseBody;
      (state.expensePosts ??= []).push(body);
      const bad = (field: string, rule: string) =>
        HttpResponse.json(envelope("VALIDATION", { field, rule }), { status: 400 });
      // As the handler: the body's own rules first, then the references.
      if (/^-?0+(\.0+)?$/.test(body.amount)) return bad("amount", "nonzero");
      // As the handler: Ownership and its owner are a pair.
      if ((body.ownership === "sole_owner") !== (body.owner_user_id !== undefined)) {
        return bad("owner_user_id", "invalid");
      }
      if (body.description !== undefined && body.description.trim() === "") {
        return bad("description", "required");
      }
      const list = (state.expenses ??= []);
      const held = list.find((e) => e.id === body.id);
      if (held) return HttpResponse.json(held, { status: 200 });
      const pocket = state.pockets?.find((p) => p.id === body.pocket_id);
      if (!pocket) return bad("pocket_id", "invalid");
      if (!pocket.active) return bad("pocket_id", "inactive");
      if (body.category_id !== undefined) {
        const category = state.categories?.find((c) => c.id === body.category_id);
        if (!category) return bad("category_id", "invalid");
        if (!category.active) return bad("category_id", "inactive");
      }
      const expense: Expense = {
        id: body.id,
        occurred_on: body.occurred_on ?? state.me.today,
        ...(body.occurred_time !== undefined && { occurred_time: body.occurred_time }),
        captured_at: "2026-11-25T03:00:00Z",
        amount: body.amount,
        currency: state.me.household.reporting_currency,
        pocket_id: body.pocket_id,
        ...(body.category_id !== undefined && { category_id: body.category_id }),
        ...(body.description !== undefined && { description: body.description.trim() }),
        ownership: body.ownership ?? "joint",
        ...(body.owner_user_id !== undefined && { owner_user_id: body.owner_user_id }),
      };
      list.unshift(expense);
      return HttpResponse.json(expense, { status: 201 });
    }),
    http.patch("/api/expenses/:id", async ({ request, params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const id = String(params.id);
      const body = (await request.json()) as UpdateExpenseBody;
      (state.expensePatches ??= []).push({ id, body });
      const list = (state.expenses ??= []);
      const at = list.findIndex((e) => e.id === id);
      if (at < 0) return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      const bad = (field: string, rule: string) =>
        HttpResponse.json(envelope("VALIDATION", { field, rule }), { status: 400 });
      if (
        body.ownership === undefined
          ? body.owner_user_id !== undefined
          : (body.ownership === "sole_owner") !== (body.owner_user_id !== undefined)
      ) {
        return bad("owner_user_id", "invalid");
      }
      if (body.amount !== undefined && /^-?0+(\.0+)?$/.test(body.amount)) {
        return bad("amount", "nonzero");
      }
      if (typeof body.description === "string" && body.description.trim() === "") {
        return bad("description", "required");
      }
      // Merge: a field left out is unchanged, a null clears the optional ones.
      const { occurred_time, category_id, description, owner_user_id, ...rest } = list[at]!;
      // As the handler: a joint clears the owner, a sole_owner sets it.
      const nextOwner =
        body.ownership === "joint" ? undefined : (body.owner_user_id ?? owner_user_id);
      const next: Expense = {
        ...rest,
        ...(body.amount !== undefined && { amount: body.amount }),
        ...(body.pocket_id !== undefined && { pocket_id: body.pocket_id }),
        ...(body.occurred_on !== undefined && { occurred_on: body.occurred_on }),
        ...(body.ownership !== undefined && { ownership: body.ownership }),
        ...(nextOwner !== undefined && { owner_user_id: nextOwner }),
        ...(("occurred_time" in body ? body.occurred_time : occurred_time) != null && {
          occurred_time: ("occurred_time" in body ? body.occurred_time : occurred_time)!,
        }),
        ...(("category_id" in body ? body.category_id : category_id) != null && {
          category_id: ("category_id" in body ? body.category_id : category_id)!,
        }),
        ...(("description" in body ? body.description : description) != null && {
          description: ("description" in body ? body.description : description)!.trim(),
        }),
      };
      list[at] = next;
      return HttpResponse.json(next, { status: 200 });
    }),
    http.delete("/api/expenses/:id", ({ params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const list = (state.expenses ??= []);
      const held = list.find((e) => e.id === params.id);
      if (!held) return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      (state.expenseDeletes ??= []).push(held.id);
      state.expenses = list.filter((e) => e !== held);
      (state.deletedExpenses ??= []).unshift({ ...held, deleted_at: "2026-11-25T05:00:00Z" });
      return new HttpResponse(null, { status: 204 });
    }),
    http.post("/api/expenses/:id/put-back", ({ params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const gone = state.deletedExpenses?.find((e) => e.id === params.id);
      if (!gone) return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      (state.expensePutBacks ??= []).push(gone.id);
      state.deletedExpenses = state.deletedExpenses!.filter((e) => e !== gone);
      const live: Expense = { ...gone };
      delete live.deleted_at;
      (state.expenses ??= []).unshift(live);
      return HttpResponse.json(live);
    }),
    http.post("/api/pockets", async ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as CreatePocketBody;
      (state.pocketPosts ??= []).push(body);
      const list = (state.pockets ??= []);
      // As the server: the body is validated before the id is considered.
      const name = body.pocket_display_name.trim();
      if (name === "") {
        return HttpResponse.json(
          envelope("VALIDATION", { field: "pocket_display_name", rule: "required" }),
          { status: 400 },
        );
      }
      const held = list.find((p) => p.id === body.id);
      if (held) return HttpResponse.json(held, { status: 200 });
      if (list.some((p) => p.pocket_display_name.toLowerCase() === name.toLowerCase())) {
        return HttpResponse.json(envelope("NAME_TAKEN"), { status: 409 });
      }
      const pocket: Pocket = { id: body.id, pocket_display_name: name, active: true };
      list.push(pocket);
      return HttpResponse.json(pocket, { status: 201 });
    }),
    http.patch("/api/pockets/:id", async ({ request, params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as UpdatePocketBody;
      (state.pocketPatches ??= []).push(body);
      const list = (state.pockets ??= []);
      const held = list.find((p) => p.id === params.id);
      if (!held) return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      if (body.pocket_display_name !== undefined) {
        const name = body.pocket_display_name.trim();
        if (name === "") {
          return HttpResponse.json(
            envelope("VALIDATION", { field: "pocket_display_name", rule: "required" }),
            { status: 400 },
          );
        }
        if (
          list.some(
            (p) => p.id !== held.id && p.pocket_display_name.toLowerCase() === name.toLowerCase(),
          )
        ) {
          return HttpResponse.json(envelope("NAME_TAKEN"), { status: 409 });
        }
        held.pocket_display_name = name;
      }
      if (body.active !== undefined) held.active = body.active;
      return HttpResponse.json(held);
    }),
    // Soft delete: the Pocket leaves the list but is kept, so put back can bring it back.
    http.delete("/api/pockets/:id", ({ params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const list = (state.pockets ??= []);
      const held = list.find((p) => p.id === params.id);
      if (!held) return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      if (state.pocketsInUse?.includes(held.id)) {
        return HttpResponse.json(envelope("POCKET_IN_USE"), { status: 409 });
      }
      state.pocketDeletes = [...(state.pocketDeletes ?? []), held.id];
      (state.deletedPockets ??= []).push(held);
      state.pockets = list.filter((p) => p !== held);
      return new HttpResponse(null, { status: 204 });
    }),
    http.post("/api/pockets/:id/put-back", ({ params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const gone = state.deletedPockets?.find((p) => p.id === params.id);
      if (!gone) return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      state.pocketPutBacks = [...(state.pocketPutBacks ?? []), gone.id];
      const list = (state.pockets ??= []);
      const taken = list.some(
        (p) => p.pocket_display_name.toLowerCase() === gone.pocket_display_name.toLowerCase(),
      );
      if (taken) return HttpResponse.json(envelope("NAME_TAKEN"), { status: 409 });
      state.deletedPockets = state.deletedPockets!.filter((p) => p !== gone);
      list.push(gone);
      return HttpResponse.json(gone);
    }),
    http.get("/api/categories", () => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      return HttpResponse.json({ items: state.categories ?? [] });
    }),
    http.post("/api/categories", async ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as CreateCategoryBody;
      (state.categoryPosts ??= []).push(body);
      const list = (state.categories ??= []);
      const name = body.category_display_name.trim();
      if (name === "") {
        return HttpResponse.json(
          envelope("VALIDATION", { field: "category_display_name", rule: "required" }),
          { status: 400 },
        );
      }
      const held = list.find((c) => c.id === body.id);
      if (held) return HttpResponse.json(held, { status: 200 });
      if (list.some((c) => c.category_display_name.toLowerCase() === name.toLowerCase())) {
        return HttpResponse.json(envelope("NAME_TAKEN"), { status: 409 });
      }
      const category: Category = {
        id: body.id,
        category_display_name: name,
        bucket: body.bucket,
        active: true,
      };
      list.push(category);
      if (body.allocation != null) {
        // As the server: the allocation joins the Budget and the figures follow.
        const held = (state.budget ??= emptyBudget);
        const [int = "0", frac = ""] = body.allocation.split(".");
        const amount = `${int}.${frac.padEnd(4, "0")}`;
        const allocations = [...held.allocations, { category_id: body.id, allocation: amount }];
        const sum = (bucket: Category["bucket"]) =>
          allocations
            .filter((a) => list.find((c) => c.id === a.category_id)?.bucket === bucket)
            .reduce((n, a) => n + Number(a.allocation), 0);
        const commitments = sum("commitment");
        const fixed = (n: number) => n.toFixed(4);
        state.budget = {
          ...held,
          allocations,
          commitments_budget: fixed(commitments),
          ...(held.monthly_budget !== undefined && {
            daily_pool: fixed(Number(held.monthly_budget) - commitments),
            unallocated: fixed(Number(held.monthly_budget) - commitments - sum("daily")),
          }),
        };
      }
      return HttpResponse.json(category, { status: 201 });
    }),
    http.patch("/api/categories/:id", async ({ request, params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as UpdateCategoryBody;
      (state.categoryPatches ??= []).push({ id: params.id as string, body });
      const list = (state.categories ??= []);
      if (state.categoryPatchFails) {
        const code = state.categoryPatchFails;
        state.categoryPatchFails = undefined;
        return HttpResponse.json(envelope(code), { status: code === "INTERNAL" ? 500 : 400 });
      }
      const held = list.find((c) => c.id === params.id);
      if (!held) return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      const name = body.category_display_name?.trim();
      if (name === "") {
        return HttpResponse.json(
          envelope("VALIDATION", { field: "category_display_name", rule: "required" }),
          { status: 400 },
        );
      }
      if (
        name !== undefined &&
        list.some(
          (c) => c.id !== held.id && c.category_display_name.toLowerCase() === name.toLowerCase(),
        )
      ) {
        return HttpResponse.json(envelope("NAME_TAKEN"), { status: 409 });
      }
      if (name !== undefined) held.category_display_name = name;
      if (body.active !== undefined) held.active = body.active;
      if (body.bucket !== undefined && body.bucket !== held.bucket) {
        // As the server: a switch moves the allocation between the Commitments
        // Budget and Unallocated, and no allocation row changes.
        held.bucket = body.bucket;
        if (state.budget) state.budget = withFigures(state.budget, list);
      }
      if (body.allocation !== undefined) {
        // As the server: the same save writes the current Period's allocation
        // (null is none, for either Kind), and the figures follow.
        const cur = state.budget ?? emptyBudget;
        const rest = cur.allocations.filter((x) => x.category_id !== held.id);
        const next =
          body.allocation === null
            ? rest
            : [...rest, { category_id: held.id, allocation: canonicalAmount(body.allocation) }];
        state.budget = withFigures({ ...cur, allocations: next }, list);
      }
      return HttpResponse.json(held);
    }),
    // Soft delete, as the handler: unknown is 404, one held by an earlier Period
    // is 409, a repeat is 204. The Category leaves the list and the figures; its
    // allocations are kept so put back brings them back exactly.
    http.delete("/api/categories/:id", ({ params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const list = (state.categories ??= []);
      const held = list.find((c) => c.id === params.id);
      if (!held) {
        if (state.deletedCategories?.some((c) => c.id === params.id)) {
          return new HttpResponse(null, { status: 204 });
        }
        return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      }
      if (state.categoriesInUse?.includes(held.id)) {
        return HttpResponse.json(envelope("CATEGORY_IN_USE"), { status: 409 });
      }
      state.categoryDeletes = [...(state.categoryDeletes ?? []), held.id];
      (state.deletedCategoryIndex ??= {})[held.id] = list.indexOf(held);
      (state.deletedCategories ??= []).push(held);
      state.categories = list.filter((c) => c !== held);
      const cur = state.budget ?? emptyBudget;
      state.deletedAllocations = [
        ...(state.deletedAllocations ?? []),
        ...cur.allocations.filter((a) => a.category_id === held.id),
      ];
      state.budget = withFigures(
        { ...cur, allocations: cur.allocations.filter((a) => a.category_id !== held.id) },
        state.categories,
      );
      return new HttpResponse(null, { status: 204 });
    }),
    http.post("/api/categories/:id/put-back", ({ params }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const list = (state.categories ??= []);
      // As the handler: a live Category is answered as it stands, nothing written.
      const live = list.find((c) => c.id === params.id);
      if (live) return HttpResponse.json(live);
      const gone = state.deletedCategories?.find((c) => c.id === params.id);
      if (!gone) return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      const taken = list.some(
        (c) => c.category_display_name.toLowerCase() === gone.category_display_name.toLowerCase(),
      );
      if (taken) return HttpResponse.json(envelope("NAME_TAKEN"), { status: 409 });
      state.categoryPutBacks = [...(state.categoryPutBacks ?? []), gone.id];
      state.deletedCategories = state.deletedCategories!.filter((c) => c !== gone);
      list.splice(
        Math.min(state.deletedCategoryIndex?.[gone.id] ?? list.length, list.length),
        0,
        gone,
      );
      // The real handler puts back within the Period as it was, and after a
      // rollover carries the allocation forward into the current Period.
      // This fake has one Period, so both are the stashed allocation put back.
      const cur = state.budget ?? emptyBudget;
      state.budget = withFigures(
        {
          ...cur,
          allocations: [
            ...cur.allocations,
            ...(state.deletedAllocations ?? []).filter((a) => a.category_id === gone.id),
          ],
        },
        list,
      );
      state.deletedAllocations = state.deletedAllocations?.filter((a) => a.category_id !== gone.id);
      return HttpResponse.json(gone);
    }),
    http.get("/api/dashboard", ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      state.dashboardReads = (state.dashboardReads ?? 0) + 1;
      const period = new URL(request.url).searchParams.get("period");
      (state.dashboardRequests ??= []).push(period);
      const current: Dashboard = state.dashboard ?? {
        currency: state.me.household.reporting_currency,
        ...currentPeriod(false),
      };
      if (period === null) return HttpResponse.json(current);
      if (!/^[0-9]{4}-(0[1-9]|1[0-2])$/.test(period)) {
        return HttpResponse.json(envelope("VALIDATION", { field: "period", rule: "pattern" }), {
          status: 400,
        });
      }
      const named = current.periods.find((p) => p.year_month === period);
      if (!named) {
        return HttpResponse.json(envelope("VALIDATION", { field: "period", rule: "invalid" }), {
          status: 400,
        });
      }
      if (named.is_current) return HttpResponse.json(current);
      return HttpResponse.json(
        state.pastDashboards?.[period] ?? {
          currency: current.currency,
          period: named,
          periods: current.periods,
        },
      );
    }),
    http.get("/api/budget", ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const period = new URL(request.url).searchParams.get("period");
      (state.budgetRequests ??= []).push(period);
      const past = pastBudgetOf(state, period);
      if (past instanceof Response) return past;
      if (past) return HttpResponse.json(past);
      return HttpResponse.json((state.budget ??= emptyBudget));
    }),
    http.patch("/api/budget", async ({ request }) => {
      if (!state.signedIn) return HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 });
      const body = (await request.json()) as UpdateBudgetBody;
      (state.budgetPatches ??= []).push(body);
      const period = new URL(request.url).searchParams.get("period");
      (state.budgetPatchPeriods ??= []).push(period);
      const past = pastBudgetOf(state, period);
      if (past instanceof Response) return past;
      if (past) {
        const [int = "0", frac = ""] = (body.monthly_budget ?? "").split(".");
        const amount = `${int}.${frac.padEnd(4, "0")}`;
        const written: Budget = {
          ...past,
          ...(body.monthly_budget !== undefined && {
            monthly_budget: amount,
            daily_pool: amount,
            unallocated: amount,
          }),
          allocations: [
            ...past.allocations.filter(
              (x) => !body.allocations?.some((a) => a.category_id === x.category_id),
            ),
            ...(body.allocations ?? []).flatMap((a) =>
              a.allocation === null
                ? []
                : [{ category_id: a.category_id, allocation: a.allocation }],
            ),
          ],
        };
        (state.pastBudgets ??= {})[period!] = written;
        return HttpResponse.json(written);
      }
      if (state.budgetPatchFails) {
        const code = state.budgetPatchFails;
        state.budgetPatchFails = undefined;
        return HttpResponse.json(envelope(code), { status: code === "INTERNAL" ? 500 : 400 });
      }
      // As the handler: a repeated category_id is `unique`; then, item by item in
      // the order sent, a Category that is not a live one of this Household is
      // `invalid`. null is none, for either Kind.
      const items = body.allocations ?? [];
      const bad = (field: string, rule: string) =>
        HttpResponse.json(envelope("VALIDATION", { field, rule }), { status: 400 });
      if (new Set(items.map((i) => i.category_id)).size !== items.length) {
        return bad("category_id", "unique");
      }
      for (const item of items) {
        const known = state.categories?.find((c) => c.id === item.category_id);
        if (!known) return bad("category_id", "invalid");
      }
      const held = (state.budget ??= emptyBudget);
      if (body.monthly_budget !== undefined) {
        // As the server: the amount comes back at exactly four decimals.
        const [int = "0", frac = ""] = body.monthly_budget.split(".");
        const amount = `${int}.${frac.padEnd(4, "0")}`;
        state.budget = { ...held, monthly_budget: amount, daily_pool: amount, unallocated: amount };
      }
      if (body.allocations) {
        const cur = state.budget!;
        let allocations = cur.allocations;
        for (const a of body.allocations) {
          allocations = allocations.filter((x) => x.category_id !== a.category_id);
          if (a.allocation !== null) {
            const [int = "0", frac = ""] = a.allocation.split(".");
            allocations.push({
              category_id: a.category_id,
              allocation: `${int}.${frac.padEnd(4, "0")}`,
            });
          }
        }
        state.budget = { ...cur, allocations };
      }
      return HttpResponse.json(state.budget);
    }),
    http.post("/api/auth/logout", () => {
      state.signedIn = false;
      return new HttpResponse(null, { status: 204 });
    }),
  ];
}

export const server = setupServer();
