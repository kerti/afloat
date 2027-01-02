import type { components } from "./schema.gen";

export type ErrorCode = components["schemas"]["ErrorCode"];
export type Me = components["schemas"]["Me"];
export type Household = components["schemas"]["Household"];
export type UpdateHouseholdRequest = components["schemas"]["UpdateHouseholdRequest"];
export type UpdateMeRequest = components["schemas"]["UpdateMeRequest"];
export type ChangePasswordRequest = components["schemas"]["ChangePasswordRequest"];
export type ChangeEmailRequest = components["schemas"]["ChangeEmailRequest"];
export type User = components["schemas"]["User"];
export type UserList = components["schemas"]["UserList"];
export type Pocket = components["schemas"]["Pocket"];
export type PocketList = components["schemas"]["PocketList"];
export type CreatePocketRequest = components["schemas"]["CreatePocketRequest"];
export type UpdatePocketRequest = components["schemas"]["UpdatePocketRequest"];
export type Category = components["schemas"]["Category"];
export type CategoryList = components["schemas"]["CategoryList"];
export type CreateCategoryRequest = components["schemas"]["CreateCategoryRequest"];
export type UpdateCategoryRequest = components["schemas"]["UpdateCategoryRequest"];
export type Expense = components["schemas"]["Expense"];
export type ExpenseList = components["schemas"]["ExpenseList"];
export type CreateExpenseRequest = components["schemas"]["CreateExpenseRequest"];
export type UpdateExpenseRequest = components["schemas"]["UpdateExpenseRequest"];
export type Bucket = components["schemas"]["Bucket"];
export type Budget = components["schemas"]["Budget"];
export type UpdateBudgetRequest = components["schemas"]["UpdateBudgetRequest"];
export type Dashboard = components["schemas"]["Dashboard"];
export type CategoryFigure = components["schemas"]["CategoryFigure"];
export type PocketFigure = components["schemas"]["PocketFigure"];
export type Commitments = components["schemas"]["Commitments"];
export type CommitmentFigure = components["schemas"]["CommitmentFigure"];
export type Trajectory = components["schemas"]["Trajectory"];
export type DashboardPeriod = components["schemas"]["DashboardPeriod"];
export type PeriodOutcome = components["schemas"]["PeriodOutcome"];
export type Chart = components["schemas"]["Chart"];
export type ChartPoint = components["schemas"]["ChartPoint"];
export type AuthMethods = components["schemas"]["AuthMethods"];
export type LocalLoginRequest = components["schemas"]["LocalLoginRequest"];
export type LocalRegisterRequest = components["schemas"]["LocalRegisterRequest"];
export type LocalJoinRequest = components["schemas"]["LocalJoinRequest"];
export type InvitationLookupRequest = components["schemas"]["InvitationLookupRequest"];
export type InvitationPreview = components["schemas"]["InvitationPreview"];
export type Invitation = components["schemas"]["Invitation"];
export type InvitationList = components["schemas"]["InvitationList"];
export type CreateInvitationRequest = components["schemas"]["CreateInvitationRequest"];
export type InvitationCreated = components["schemas"]["InvitationCreated"];
export type OnboardingOptions = components["schemas"]["OnboardingOptions"];
export type Backup = components["schemas"]["Backup"];
export type BackupList = components["schemas"]["BackupList"];
export type RestorePreview = components["schemas"]["RestorePreview"];
export type RestoreResult = components["schemas"]["RestoreResult"];
export type RestoreUndo = components["schemas"]["RestoreUndo"];
export type OffsiteSettings = components["schemas"]["OffsiteSettings"];
export type BackupPassphrase = components["schemas"]["BackupPassphrase"];
export type MailSettings = components["schemas"]["MailSettings"];
export type BackupsByMail = components["schemas"]["BackupsByMail"];
export type SetMailSettingsRequest = components["schemas"]["SetMailSettingsRequest"];
export type CurrentPasswordRequest = components["schemas"]["CurrentPasswordRequest"];
export type SendNowResult = components["schemas"]["SendNowResult"];
export type SaveOffsiteRequest = components["schemas"]["SaveOffsiteRequest"];
export type OffsiteTestResult = components["schemas"]["OffsiteTestResult"];
export type OffsiteCheck = components["schemas"]["OffsiteCheck"];
export type OffsiteBackup = components["schemas"]["OffsiteBackup"];
export type OffsiteBackupList = components["schemas"]["OffsiteBackupList"];
export type OffsiteState = components["schemas"]["OffsiteState"];
export type OffsiteStatus = components["schemas"]["OffsiteStatus"];
export type OffsiteCategory = components["schemas"]["OffsiteCategory"];
export type OnboardingChoiceRequest = components["schemas"]["OnboardingChoiceRequest"];

// The contract's base path (servers[0].url). Same origin as the page: the Go
// binary serves both in production, the Vite proxy in development.
const base = "/api";

// What a failed call means to the UI. `code` is the contract's ErrorCode, or
// one of three the client mints itself: NETWORK when no answer arrived (PRD
// N14: a write must fail visibly, never silently), TIMEOUT when a write was
// given up at its time limit, and UNKNOWN when an answer arrived without the
// envelope. The frontend owns every string (CLAUDE.md rule 7).
export class ApiError extends Error {
  readonly status: number;
  readonly code: ErrorCode | "NETWORK" | "TIMEOUT" | "UNKNOWN";
  readonly args: Record<string, unknown>;
  readonly retryAfterSeconds?: number;

  constructor(
    status: number,
    code: ApiError["code"],
    args: Record<string, unknown> = {},
    retryAfterSeconds?: number,
  ) {
    super(code);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.args = args;
    this.retryAfterSeconds = retryAfterSeconds;
  }
}

// A Record over the generated union, so adding a code to the contract and
// regenerating fails the typecheck here until the client knows it too.
const errorCodeKnown: Record<ErrorCode, true> = {
  VALIDATION: true,
  INVALID_JSON_BODY: true,
  INVALID_CREDENTIALS: true,
  TOO_MANY_ATTEMPTS: true,
  UNAUTHORIZED: true,
  CROSS_SITE_REQUEST_BLOCKED: true,
  EMAIL_TAKEN: true,
  WEAK_PASSWORD: true,
  FOUNDING_DISABLED: true,
  INVALID_CURRENT_PASSWORD: true,
  ID_TAKEN: true,
  NAME_TAKEN: true,
  CATEGORY_IN_USE: true,
  POCKET_IN_USE: true,
  CURRENCY_LOCKED: true,
  LAST_POCKET: true,
  INVITATION_NO_LONGER_VALID: true,
  NOT_FOUND: true,
  NOT_AVAILABLE_IN_DEMO: true,
  BACKUP_UNREADABLE: true,
  BACKUP_FORMAT_TOO_NEW: true,
  BACKUP_WRONG_HOUSEHOLD: true,
  BACKUP_TOTALS_MISMATCH: true,
  BACKUP_TOO_LARGE: true,
  BACKUP_UNKNOWN_MEMBER: true,
  BACKUP_RESTORER_NOT_MEMBER: true,
  BACKUP_ID_CLASH: true,
  BACKUP_EMAIL_TAKEN: true,
  BACKUP_RETRY: true,
  BACKUP_WRITE_FAILED: true,
  BACKUP_HANDLE_GONE: true,
  RESTORE_UNDO_UNAVAILABLE: true,
  BACKUP_PASSPHRASE_REQUIRED: true,
  BACKUP_WRONG_PASSPHRASE: true,
  BACKUP_WORK_FACTOR_TOO_HIGH: true,
  BACKUP_OFFSITE_UNREACHABLE: true,
  BACKUP_OFFSITE_NOT_SET: true,
  BACKUP_OFFSITE_SETTINGS_UNREADABLE: true,
  BACKUP_OFFSITE_SETTINGS_FULL: true,
  BACKUP_OFFSITE_TEST_RUNNING: true,
  BACKUP_OFFSITE_GENERATION_TOO_HIGH: true,
  BACKUP_PASSPHRASE_NOT_SET: true,
  BACKUP_PASSPHRASE_USED_BY_OFFSITE: true,
  BACKUP_PASSPHRASE_USED_BY_MAIL: true,
  MAIL_NOT_ENABLED: true,
  BACKUPS_BY_MAIL_NEEDS_PASSPHRASE: true,
  SEND_NOW_NEEDS_PASSPHRASE: true,
  SEND_NOW_NO_BACKUP: true,
  SEND_NOW_TOO_SOON: true,
  SEND_NOW_FAILED: true,
  SEND_NOW_IN_PROGRESS: true,
  INTERNAL: true,
};
export const errorCodes = Object.keys(errorCodeKnown) as ErrorCode[];
const knownCodes: ReadonlySet<string> = new Set(errorCodes);

// A write whose answer never came: the request may have reached the server and
// gone through. An error page of a proxy's, or a 200 whose body was cut off, says
// no more than silence does.
export const isLostAnswer = (err: unknown) =>
  !(err instanceof ApiError) ||
  err.code === "NETWORK" ||
  err.code === "TIMEOUT" ||
  err.code === "UNKNOWN";

async function toApiError(res: Response): Promise<ApiError> {
  const retryAfter = Number.parseInt(res.headers.get("Retry-After") ?? "", 10);
  const retryAfterSeconds = Number.isFinite(retryAfter) && retryAfter >= 0 ? retryAfter : undefined;
  try {
    const body = (await res.json()) as Partial<components["schemas"]["Error"]>;
    if (typeof body.code === "string" && knownCodes.has(body.code)) {
      return new ApiError(res.status, body.code, body.args ?? {}, retryAfterSeconds);
    }
  } catch {
    // Not JSON: an unregistered-path 404, a proxy's error page.
  }
  return new ApiError(res.status, "UNKNOWN", {}, retryAfterSeconds);
}

// How long a write waits for its answer before the client gives up, as Uruni's
// web client has it (#435). A read has no limit. Giving up does not stop the
// server, so it says the outcome is not known, never that the write failed.
const writeLimitMs = 20_000;
// An upload, an inspect, a Restore or its undo, and what may first list a slow
// bucket or wait behind a save that does.
const longLimitMs = 120_000;
// Longer than the server allows itself for a send (about five and a half
// minutes, SELF-HOSTING.md).
const sendLimitMs = 15 * 60_000;

type RequestOptions = RequestInit & {
  limitMs?: number;
  // Sign-in, a look-up or an inspect: nothing is changed by it, so giving up
  // reads as a lost connection.
  changesNothing?: boolean;
  // The answer is a file: the limit is on the wait for it, never on a file
  // that is still arriving.
  file?: boolean;
};

export async function request(
  path: string,
  { limitMs = writeLimitMs, changesNothing, file, ...init }: RequestOptions = {},
): Promise<Response> {
  const method = (init.method ?? "GET").toUpperCase();
  const limit = method === "GET" || method === "HEAD" ? undefined : new AbortController();
  let expired = false;
  const timer =
    limit &&
    setTimeout(() => {
      expired = true;
      limit.abort();
    }, limitMs);
  try {
    let signal = init.signal;
    if (limit) signal = signal ? AbortSignal.any([signal, limit.signal]) : limit.signal;
    let res = await fetch(base + path, { credentials: "same-origin", ...init, signal });
    // A write's answer is in only once its body is, so the body is read while
    // the limit still runs.
    if (limit && !(file && res.ok)) {
      const body = await res.arrayBuffer();
      res = new Response(body.byteLength > 0 ? body : null, res);
    }
    if (!res.ok) throw await toApiError(res);
    return res;
  } catch (err) {
    if (err instanceof ApiError) throw err;
    throw new ApiError(0, expired && !changesNothing ? "TIMEOUT" : "NETWORK");
  } finally {
    clearTimeout(timer);
  }
}

export async function getMe(): Promise<Me> {
  return (await request("/me")).json() as Promise<Me>;
}

export async function getAuthMethods(): Promise<AuthMethods> {
  return (await request("/auth/methods")).json() as Promise<AuthMethods>;
}

export async function localLogin(body: LocalLoginRequest): Promise<void> {
  await request("/auth/local/login", {
    method: "POST",
    changesNothing: true,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
}

// Registration opens a handshake and answers 204; the cookie it sets is the
// onboarding gate's credential, held by the browser and never read here.
export async function localRegister(body: LocalRegisterRequest): Promise<void> {
  await request("/auth/local/register", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
}

// What a live Invitation is for, read without consuming it. The token rides the
// body, never a URL; a dead one is 409 INVITATION_NO_LONGER_VALID.
export async function lookupInvitation(body: InvitationLookupRequest): Promise<InvitationPreview> {
  return (
    await request("/invitations/lookup", {
      method: "POST",
      changesNothing: true,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<InvitationPreview>;
}

// One step: consumes the Invitation, creates the account and answers 204 with
// the session cookie, which the browser keeps and the client never reads.
export async function localJoin(body: LocalJoinRequest): Promise<void> {
  await request("/auth/local/join", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
}

export async function getOnboardingOptions(): Promise<OnboardingOptions> {
  return (await request("/onboarding/options")).json() as Promise<OnboardingOptions>;
}

export async function commitOnboardingChoice(body: OnboardingChoiceRequest): Promise<void> {
  await request("/onboarding/choice", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
}

export async function updateHousehold(body: UpdateHouseholdRequest): Promise<Household> {
  return (
    await request("/household", {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<Household>;
}

export async function updateMe(body: UpdateMeRequest): Promise<Me> {
  return (
    await request("/me", {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<Me>;
}

export async function changeEmail(body: ChangeEmailRequest): Promise<Me> {
  return (
    await request("/auth/local/change-email", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<Me>;
}

// Answers 204 and sets a fresh session cookie the browser keeps; the client
// reads none and holds no token.
export async function changePassword(body: ChangePasswordRequest): Promise<void> {
  await request("/auth/local/change-password", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
}

export async function logout(): Promise<void> {
  await request("/auth/logout", { method: "POST" });
}

// The Household's Users, by display name: an id and a name each, never an address.
export async function listUsers(): Promise<UserList> {
  return (await request("/users")).json() as Promise<UserList>;
}

// The Household's pending Invitations, by invited email: never a token.
export async function listInvitations(): Promise<InvitationList> {
  return (await request("/invitations")).json() as Promise<InvitationList>;
}

// Not replay-safe: each call mints a new token (and the server an id), and the
// token is in this answer only.
export async function createInvitation(body: CreateInvitationRequest): Promise<InvitationCreated> {
  return (
    await request("/invitations", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<InvitationCreated>;
}

// A real delete: 204, then 404 for an id already gone.
export async function revokeInvitation(id: string): Promise<void> {
  await request(`/invitations/${encodeURIComponent(id)}`, { method: "DELETE" });
}

export async function listPockets(): Promise<PocketList> {
  return (await request("/pockets")).json() as Promise<PocketList>;
}

// Idempotent on the client's id: 201 the first time, 200 with the Pocket as it
// stands on a replay. Both are a success and both resolve to the Pocket.
export async function createPocket(body: CreatePocketRequest): Promise<Pocket> {
  return (
    await request("/pockets", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<Pocket>;
}

// Merge update: only the fields sent change. The answer is the Pocket as it
// now stands. 404 NOT_FOUND covers unknown, another Household's and deleted.
export async function updatePocket(id: string, body: UpdatePocketRequest): Promise<Pocket> {
  return (
    await request(`/pockets/${encodeURIComponent(id)}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<Pocket>;
}

// A soft delete, answered with an empty 204. Deleting a Pocket that is already
// deleted is a 204 too; 404 NOT_FOUND covers unknown and another Household's.
export async function deletePocket(id: string): Promise<void> {
  await request(`/pockets/${encodeURIComponent(id)}`, { method: "DELETE" });
}

// The Undo of a delete: 200 with the Pocket, 409 NAME_TAKEN when another Pocket
// has taken its name meanwhile, 404 NOT_FOUND when it is not deleted.
export async function putBackPocket(id: string): Promise<Pocket> {
  return (
    await request(`/pockets/${encodeURIComponent(id)}/put-back`, { method: "POST" })
  ).json() as Promise<Pocket>;
}

// The current Budget Period's Budget, or the past Period's named by `period` (its
// `YYYY-MM` label from the dashboard's `periods`, passed on as given). The first
// read of the current Period may write it (the server carries the last Period
// forward); a past Period is never written by a read. The figures are computed
// there, and the client derives none.
export async function getBudget(period?: string): Promise<Budget> {
  return (await request(`/budget${periodQuery(period)}`)).json() as Promise<Budget>;
}

const periodQuery = (period?: string) =>
  period === undefined ? "" : `?${new URLSearchParams({ period })}`;

// Merge update: only the fields sent change. The answer is the whole Budget. With
// `period` it writes that past Period's Budget instead of the current one's.
export async function updateBudget(body: UpdateBudgetRequest, period?: string): Promise<Budget> {
  return (
    await request(`/budget${periodQuery(period)}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<Budget>;
}

// The Household's figures for the Budget Period it is in, as one answer, or for
// the past Period named by `period` (its `YYYY-MM` label from `periods`, passed
// on as given: the server decides what can be named, and answers `VALIDATION
// {period}` otherwise). Every figure is computed there, and the client derives
// none; `trajectory` is absent while there is no Monthly Budget, and for a past
// Period, which answers `outcome` instead. Like the Budget's, the first read of
// the current Period may write it (the server carries the last Period forward);
// naming any other Period writes nothing.
export async function getDashboard(period?: string): Promise<Dashboard> {
  return (await request(`/dashboard${periodQuery(period)}`)).json() as Promise<Dashboard>;
}

export async function listCategories(): Promise<CategoryList> {
  return (await request("/categories")).json() as Promise<CategoryList>;
}

// Idempotent on the client's id: 201 the first time, 200 with the Category as it
// stands on a replay (its allocation is then neither compared nor applied).
export async function createCategory(body: CreateCategoryRequest): Promise<Category> {
  return (
    await request("/categories", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<Category>;
}

// Merge update: only the fields sent change (`bucket` and the allocation are not
// accepted here; the allocation is the Budget's). 404 NOT_FOUND, 409 NAME_TAKEN.
export async function updateCategory(id: string, body: UpdateCategoryRequest): Promise<Category> {
  return (
    await request(`/categories/${encodeURIComponent(id)}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<Category>;
}

// A soft delete, answered with an empty 204; a repeat is a 204 too. 404 NOT_FOUND
// covers unknown and another Household's; 409 CATEGORY_IN_USE when another
// Budget Period holds an allocation for it.
export async function deleteCategory(id: string): Promise<void> {
  await request(`/categories/${encodeURIComponent(id)}`, { method: "DELETE" });
}

// The Undo of a delete: 200 with the Category (a Commitment comes back with its
// allocation), 409 NAME_TAKEN when another Category has taken its name meanwhile.
export async function putBackCategory(id: string): Promise<Category> {
  return (
    await request(`/categories/${encodeURIComponent(id)}/put-back`, { method: "POST" })
  ).json() as Promise<Category>;
}

// One page of the Household's Expenses, newest first. `after` is the previous
// page's opaque `next`; a page without `next` is the last.
// The list's filters (#192, PRD E11): a Category, a Pocket and a Period by its
// `year_month`, each optional. The server filters and derives the window.
// `q` is the search text (#309), trimmed, empty meaning none; the server searches.
export type ExpenseFilter = { category?: string; pocket?: string; period?: string; q?: string };

export async function listExpenses(
  after?: string,
  uncategorised?: boolean,
  deleted?: boolean,
  filter: ExpenseFilter = {},
): Promise<ExpenseList> {
  const params = new URLSearchParams();
  if (after !== undefined) params.set("after", after);
  if (uncategorised) params.set("uncategorised", "true");
  if (filter.category) params.set("category_id", filter.category);
  if (filter.pocket) params.set("pocket_id", filter.pocket);
  if (filter.period) params.set("period", filter.period);
  if (filter.q) params.set("q", filter.q);
  // The Recycle Bin: only deleted Expenses, the last deleted first.
  if (deleted) params.set("deleted", "true");
  const query = params.size > 0 ? `?${params.toString()}` : "";
  return (await request(`/expenses${query}`)).json() as Promise<ExpenseList>;
}

// One live Expense. 404 NOT_FOUND covers unknown, another Household's and deleted.
export async function getExpense(id: string): Promise<Expense> {
  return (await request(`/expenses/${encodeURIComponent(id)}`)).json() as Promise<Expense>;
}

// A soft delete: 204, and the Expense is in the Recycle Bin. Repeat is 204 too.
export async function deleteExpense(id: string): Promise<void> {
  await request(`/expenses/${encodeURIComponent(id)}`, { method: "DELETE" });
}

// Takes an Expense out of the Recycle Bin: 200 with the Expense as it was. 404
// NOT_FOUND when it is unknown or another Household's.
export async function putBackExpense(id: string): Promise<Expense> {
  return (
    await request(`/expenses/${encodeURIComponent(id)}/put-back`, { method: "POST" })
  ).json() as Promise<Expense>;
}

// Idempotent on the client's id: 201 the first time, 200 with the Expense as it
// stands on a replay. Both are a success and both resolve to the Expense.
export async function createExpense(body: CreateExpenseRequest): Promise<Expense> {
  return (
    await request("/expenses", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<Expense>;
}

// Merge update: only the fields sent change; `null` clears the time, Category or
// description. The answer is the Expense as it now stands. 404 NOT_FOUND covers
// unknown, another Household's and deleted.
export async function updateExpense(id: string, body: UpdateExpenseRequest): Promise<Expense> {
  return (
    await request(`/expenses/${encodeURIComponent(id)}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<Expense>;
}

// The Household's Backups, newest first, read from the files on the volume: no
// password, no Expense handed over.
export async function listBackups(): Promise<BackupList> {
  return (await request("/backups")).json() as Promise<BackupList>;
}

// Take a Backup now. 201 is a new Backup; 200 carries the newest one and says
// nothing is new (O6), so the status is part of the answer.
export async function takeBackup(): Promise<{ backup: Backup; created: boolean }> {
  const res = await request("/backups", { method: "POST", limitMs: longLimitMs });
  return { backup: (await res.json()) as Backup, created: res.status === 201 };
}

// The stored file itself, raw gzip. A wrong password is 403
// INVALID_CURRENT_PASSWORD and a request inside the backoff 429
// TOO_MANY_ATTEMPTS, as the change-password route answers.
export async function downloadBackup(name: string, currentPassword: string): Promise<Blob> {
  const res = await request("/backups/download", {
    method: "POST",
    limitMs: longLimitMs,
    changesNothing: true,
    file: true,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name, current_password: currentPassword }),
  });
  return res.blob();
}

export async function inspectStoredBackup(name: string): Promise<RestorePreview> {
  return (
    await request("/restore/inspect/stored", {
      method: "POST",
      limitMs: longLimitMs,
      changesNothing: true,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name }),
    })
  ).json() as Promise<RestorePreview>;
}

// A Backup file the person picked. Multipart: the passphrase part, when there
// is one, goes FIRST so the server has it before the file starts to arrive,
// and the file is the last part (contract, `POST /restore/inspect/upload`). The
// passphrase is for an `.age` file; it travels in this body and nowhere else.
export async function inspectUploadedBackup(
  file: File,
  passphrase?: string,
): Promise<RestorePreview> {
  const form = new FormData();
  if (passphrase) form.append("passphrase", passphrase);
  form.append("file", file);
  return (
    await request("/restore/inspect/upload", {
      method: "POST",
      limitMs: longLimitMs,
      changesNothing: true,
      body: form,
    })
  ).json() as Promise<RestorePreview>;
}

// A Backup the Household's off-site storage holds. `passphrase` is the one an
// earlier key generation was written under: used once by the server, never
// stored, and left out to try the stored one.
export async function inspectOffsiteBackup(
  name: string,
  passphrase?: string,
): Promise<RestorePreview> {
  return (
    await request("/restore/inspect/offsite", {
      method: "POST",
      limitMs: longLimitMs,
      changesNothing: true,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(passphrase ? { name, passphrase } : { name }),
    })
  ).json() as Promise<RestorePreview>;
}

// The off-site storage settings, with only whether each secret is set.
export async function getOffsiteSettings(): Promise<OffsiteSettings> {
  return (await request("/offsite")).json() as Promise<OffsiteSettings>;
}

// The body carries secrets the person typed: it is built and sent here and kept
// nowhere. A secret left out keeps the stored one.
export async function saveOffsiteSettings(body: SaveOffsiteRequest): Promise<OffsiteSettings> {
  return (
    await request("/offsite", {
      method: "PUT",
      limitMs: longLimitMs,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<OffsiteSettings>;
}

// Whether the Household has a Backup passphrase, and its key generation: never
// the passphrase itself.
export async function getBackupPassphrase(): Promise<BackupPassphrase> {
  return (await request("/backups/passphrase")).json() as Promise<BackupPassphrase>;
}

// The passphrase the person typed rides in this body and is kept nowhere.
export async function setBackupPassphrase(
  passphrase: string,
  currentPassword: string,
): Promise<BackupPassphrase> {
  return (
    await request("/backups/passphrase", {
      method: "PUT",
      limitMs: longLimitMs,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ passphrase, current_password: currentPassword }),
    })
  ).json() as Promise<BackupPassphrase>;
}

// The caller's own mail settings and marks (GET /me/mail). A 409
// MAIL_NOT_ENABLED while the server's mail is off.
export async function getMyMailSettings(): Promise<MailSettings> {
  return (await request("/me/mail")).json() as Promise<MailSettings>;
}

// `current_password` rides only when Backups by mail goes from off to on, and
// is kept nowhere.
export async function setMyMailSettings(body: SetMailSettingsRequest): Promise<MailSettings> {
  return (
    await request("/me/mail", {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<MailSettings>;
}

// Waits for the send, which can take minutes.
export async function sendMyBackupNow(body: CurrentPasswordRequest): Promise<SendNowResult> {
  return (
    await request("/me/mail/send-now", {
      method: "POST",
      limitMs: sendLimitMs,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    })
  ).json() as Promise<SendNowResult>;
}

export async function clearBackupPassphrase(currentPassword: string): Promise<void> {
  await request("/backups/passphrase/clear", {
    method: "POST",
    limitMs: longLimitMs,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ current_password: currentPassword }),
  });
}

export async function removeOffsiteSettings(currentPassword: string): Promise<void> {
  await request("/offsite/remove", {
    method: "POST",
    limitMs: longLimitMs,
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ current_password: currentPassword }),
  });
}

// Put, get and list against the saved settings, each answered as a category.
export async function testOffsiteSettings(): Promise<OffsiteTestResult> {
  return (
    await request("/offsite/test", { method: "POST", limitMs: longLimitMs, changesNothing: true })
  ).json() as Promise<OffsiteTestResult>;
}

// The uploader's state, memory-only on the server (GET /offsite/status).
export async function getOffsiteStatus(): Promise<OffsiteStatus> {
  return (await request("/offsite/status")).json() as Promise<OffsiteStatus>;
}

export async function listOffsiteBackups(): Promise<OffsiteBackupList> {
  return (await request("/offsite/backups")).json() as Promise<OffsiteBackupList>;
}

export async function restoreBackup(
  handle: string,
  currentPassword: string,
): Promise<RestoreResult> {
  return (
    await request("/restore", {
      method: "POST",
      limitMs: longLimitMs,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ handle, current_password: currentPassword }),
    })
  ).json() as Promise<RestoreResult>;
}

// name is the offer the Member was shown, so that the request undoes that
// Restore and no other (a repeat would undo the undo).
export async function undoRestore(name: string, currentPassword: string): Promise<RestoreResult> {
  return (
    await request("/restore/undo", {
      method: "POST",
      limitMs: longLimitMs,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ name, current_password: currentPassword }),
    })
  ).json() as Promise<RestoreResult>;
}
