import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient,
  type QueryFunctionContext,
} from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import {
  ApiError,
  changeEmail,
  changePassword,
  downloadBackup,
  clearBackupPassphrase,
  getBackupPassphrase,
  getOffsiteSettings,
  inspectOffsiteBackup,
  inspectStoredBackup,
  inspectUploadedBackup,
  listBackups,
  listOffsiteBackups,
  getOffsiteStatus,
  removeOffsiteSettings,
  saveOffsiteSettings,
  setBackupPassphrase,
  setMyMailSettings,
  sendMyBackupNow,
  testOffsiteSettings,
  restoreBackup,
  undoRestore,
  takeBackup,
  commitOnboardingChoice,
  createCategory,
  createExpense,
  deleteExpense,
  putBackExpense,
  updateExpense,
  createPocket,
  deleteCategory,
  deletePocket,
  getAuthMethods,
  getBudget,
  getDashboard,
  getExpense,
  getMe,
  getMyMailSettings,
  getOnboardingOptions,
  listExpenses,
  listInvitations,
  createInvitation,
  revokeInvitation,
  listCategories,
  listPockets,
  listUsers,
  localJoin,
  localLogin,
  lookupInvitation,
  localRegister,
  logout,
  updateBudget,
  updateCategory,
  updatePocket,
  updateHousehold,
  updateMe,
  type AuthMethods,
  type Backup,
  type BackupList,
  type MailSettings,
  type SetMailSettingsRequest,
  type CurrentPasswordRequest,
  type SendNowResult,
  type RestorePreview,
  type BackupPassphrase,
  type OffsiteBackupList,
  type OffsiteSettings,
  type OffsiteStatus,
  type OffsiteTestResult,
  type RestoreResult,
  type SaveOffsiteRequest,
  type Budget,
  type Category,
  type Dashboard,
  type CategoryList,
  type CreateCategoryRequest,
  type ChangeEmailRequest,
  type ChangePasswordRequest,
  type CreateExpenseRequest,
  type UpdateExpenseRequest,
  type CreatePocketRequest,
  type Expense,
  type ExpenseList,
  type Household,
  type CreateInvitationRequest,
  type InvitationCreated,
  type InvitationList,
  type InvitationPreview,
  type LocalJoinRequest,
  type LocalRegisterRequest,
  type ExpenseFilter,
  type Me,
  type OnboardingChoiceRequest,
  type OnboardingOptions,
  type Pocket,
  type PocketList,
  type UpdateBudgetRequest,
  type UpdateCategoryRequest,
  type UpdateHouseholdRequest,
  type UpdateMeRequest,
  type UserList,
  type UpdatePocketRequest,
} from "./client";
import { changes, clearSession, meKey, replacesSession, sessionBeingReplaced } from "./queryClient";

export { meKey };

export const dashboardKey = ["dashboard"] as const;

// One query for each Period on screen, all under dashboardKey, so every write's
// prefix invalidation reaches the Period being read and the ones already seen
// (R5). `null` is the current Period, which the request names by leaving the
// parameter out.
export const dashboardPeriodKey = (period: string | null) =>
  [...dashboardKey, period ?? "current"] as const;

// Home's figures, one read (#155). Never patched by hand: every write that can
// move a figure invalidates dashboardKey (R5), and a refetch keeps the previous
// answer in place, so returning from Capture never flashes a spinner. The
// default staleTime of zero is what refetches it when the app regains focus
// (`Me.today`'s rule): the day rolls over while the app is open, and nothing
// else would tell a stale Home. `period` is a past Period's label (#172), the
// URL's `?period=`; null is the current Period.
export const dashboardQueryOptions = (period: string | null = null) => ({
  queryKey: dashboardPeriodKey(period),
  queryFn: () => getDashboard(period ?? undefined),
});

export function useDashboard(period: string | null = null) {
  return useQuery<Dashboard, ApiError>(dashboardQueryOptions(period));
}

// The dashboard is made of the Budget, the Categories' allocations, the
// Expenses and the Household's and the User's settings (the Period's window,
// Today), and it carries the names and the Inactive flags of the Categories and
// Pockets its breakdown rows stand for, so a write to any of them can move a
// figure or a row and invalidates it.
const invalidateDashboard = (qc: QueryClient) => qc.invalidateQueries({ queryKey: dashboardKey });

// The session probe (contract: "A 401 means show the login screen"). A 401 is
// an answer, not a failure, so it resolves to null instead of throwing.
// Shared with the boot prefetch (main.tsx), so the two cannot drift.
export const meQueryOptions = {
  queryKey: meKey,
  queryFn: async ({ client }: QueryFunctionContext): Promise<Me | null> => {
    try {
      return await getMe();
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        // Mid-Restore this may be the old cookie's answer (queryClient):
        // keep who is on screen until the reload asks again.
        if (sessionBeingReplaced(client)) return client.getQueryData<Me | null>(meKey) ?? null;
        return null;
      }
      throw err;
    }
  },
  retry: false,
  staleTime: 60_000,
};

export function useMe() {
  return useQuery<Me | null, ApiError>(meQueryOptions);
}

export function useAuthMethods() {
  return useQuery<AuthMethods, ApiError>({
    queryKey: ["auth", "methods"],
    queryFn: getAuthMethods,
    staleTime: Infinity,
  });
}

export function useLogin() {
  const qc = useQueryClient();
  return useMutation<void, ApiError, { email: string; password: string }>({
    mutationFn: localLogin,
    // Login answers 204 with no body; /me is the follow-up (contract).
    onSuccess: () => qc.invalidateQueries({ queryKey: meKey }),
  });
}

export function useRegister() {
  return useMutation<void, ApiError, LocalRegisterRequest>({ mutationFn: localRegister });
}

// What the Invitation behind a link is for. `retry: false` because a 409 is an
// answer, not a failure (the default retry would hold the page on Loading for
// about 7 s). Never cached: a link's state changes under it, and the token is
// a secret that should not outlive the page. No `handshake` meta: this is no
// session, and a 401 is not part of its contract.
export function useInvitationLookup(token: string | null, enabled: boolean) {
  return useQuery<InvitationPreview, ApiError>({
    queryKey: ["invitation", "lookup", token],
    queryFn: () => lookupInvitation({ token: token! }),
    enabled: enabled && token !== null,
    retry: false,
    staleTime: 0,
    gcTime: 0,
    // A refetch that lands mid-fill would replace the form (a link that died
    // meanwhile) under the person's hands; the submit says so anyway.
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
}

// Joining answers 204 with a session cookie, so /me is the follow-up (as
// useLogin). The refetch is awaited, so the caller navigates to a Home that
// already knows who is signed in.
export function useJoin() {
  const qc = useQueryClient();
  return useMutation<void, ApiError, LocalJoinRequest>({
    meta: changes(meKey),
    mutationFn: localJoin,
    // The variables hold the token and the password: nothing keeps them past
    // the page.
    gcTime: 0,
    onSuccess: () => qc.invalidateQueries({ queryKey: meKey }),
  });
}

export const onboardingKey = ["onboarding", "options"] as const;

// The gate's own probe, as /me is the session's: a 401 means the handshake is
// gone (expired, spent or never opened) and the person starts again at sign-in.
// Not cached across visits: a handshake lives fifteen minutes, so a stale
// answer is worse than a second request.
export function useOnboardingOptions() {
  return useQuery<OnboardingOptions, ApiError>({
    queryKey: onboardingKey,
    queryFn: getOnboardingOptions,
    meta: { handshake: true },
    retry: false,
    staleTime: 0,
    gcTime: 0,
  });
}

export function useCommitChoice() {
  const qc = useQueryClient();
  return useMutation<void, ApiError, OnboardingChoiceRequest>({
    mutationFn: commitOnboardingChoice,
    meta: { handshake: true, ...changes(meKey) },
    // The commit answers 204 with a session cookie and no body; /me is the
    // follow-up, as after a login. Invalidated, not just refetched: the probe
    // on /onboarding has long since cached "signed out".
    onSuccess: () => qc.invalidateQueries({ queryKey: meKey }),
  });
}

export function useUpdateHousehold() {
  const qc = useQueryClient();
  return useMutation<Household, ApiError, UpdateHouseholdRequest>({
    meta: changes(meKey, dashboardKey),
    mutationFn: updateHousehold,
    // /me carries the Household and is the one read path: invalidate, don't
    // patch the cache by hand. Its period_start_day and allowance_mode move the
    // dashboard's figures.
    onSuccess: () =>
      Promise.all([qc.invalidateQueries({ queryKey: meKey }), invalidateDashboard(qc)]),
  });
}

// The answer is a Me, but /me is the one read path: invalidate rather than
// patch the cache. A locale change flips the language when RequireSession
// sees the refetched locale. A time_zone change moves Today, and with it every
// figure of the dashboard (R5).
export function useUpdateMe() {
  const qc = useQueryClient();
  return useMutation<Me, ApiError, UpdateMeRequest>({
    meta: changes(meKey, dashboardKey),
    mutationFn: updateMe,
    onSuccess: () =>
      Promise.all([qc.invalidateQueries({ queryKey: meKey }), invalidateDashboard(qc)]),
  });
}

export function useChangeEmail() {
  const qc = useQueryClient();
  return useMutation<Me, ApiError, ChangeEmailRequest>({
    meta: changes(meKey, myMailKey),
    mutationFn: changeEmail,
    // A changed address clears the caller's last-mailed and last-failure marks
    // (ADR 0009, L5), so the mail settings are read again.
    onSuccess: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: meKey }),
        qc.invalidateQueries({ queryKey: myMailKey }),
      ]),
  });
}

// The server rotates this session's cookie in the same transaction that
// commits the change, so a request still in flight with the old cookie answers
// 401 UNAUTHORIZED and would end the UI's session (#119 D6). Cancel everything
// first. Nothing in Me changes, so /me is not refetched.
export function useChangePassword() {
  const qc = useQueryClient();
  return useMutation<void, ApiError, ChangePasswordRequest>({
    mutationFn: changePassword,
    onMutate: () => qc.cancelQueries(),
  });
}

export function useLogout() {
  const qc = useQueryClient();
  return useMutation<void, ApiError>({
    meta: changes(meKey),
    mutationFn: logout,
    onSuccess: () => clearSession(qc),
  });
}

export const usersKey = ["users"] as const;

// The Household's Users (GET /users): Settings > Members lists them, and the
// Ownership select offers them. The signed-in shell warms it.
export function useUsers() {
  return useQuery<UserList, ApiError>({ queryKey: usersKey, queryFn: listUsers });
}

export const invitationsKey = ["invitations"] as const;

// The Household's pending Invitations. They refetch on window focus (the
// default), which is how an inviter sees that a link was used.
export function useInvitations() {
  return useQuery<InvitationList, ApiError>({
    queryKey: invitationsKey,
    queryFn: listInvitations,
  });
}

// The answer carries the one-time token, so nothing keeps it past the caller
// (`gcTime: 0`); only the list is invalidated, never the answer cached.
export function useCreateInvitation() {
  const qc = useQueryClient();
  return useMutation<InvitationCreated, ApiError, CreateInvitationRequest>({
    meta: changes(invitationsKey),
    mutationFn: createInvitation,
    gcTime: 0,
    onSuccess: () => qc.invalidateQueries({ queryKey: invitationsKey }),
  });
}

// A 404 means it is already gone: the list is refetched either way.
export function useRevokeInvitation() {
  const qc = useQueryClient();
  return useMutation<void, ApiError, string>({
    mutationFn: revokeInvitation,
    onSettled: () => qc.invalidateQueries({ queryKey: invitationsKey }),
  });
}

export const pocketsKey = ["pockets"] as const;

export function usePockets() {
  return useQuery<PocketList, ApiError>({ queryKey: pocketsKey, queryFn: listPockets });
}

// A Pocket's name and Inactive flag are on the dashboard's Pockets rows (D7),
// so every Pocket write also invalidates the dashboard: a rename or a
// deactivation must not leave a stale row on Home (a create or a delete has no
// row to move, and costs one refetch it never needs).
//
// The list is the one read path, as /me is: invalidate, never patch the cache.
export function useCreatePocket() {
  const qc = useQueryClient();
  return useMutation<Pocket, ApiError, CreatePocketRequest>({
    meta: changes(pocketsKey, dashboardKey),
    mutationFn: createPocket,
    onSuccess: () =>
      Promise.all([qc.invalidateQueries({ queryKey: pocketsKey }), invalidateDashboard(qc)]),
  });
}

// A NOT_FOUND means the list is stale (another member deleted the Pocket), so
// it is refetched whichever way the write went.
export function useUpdatePocket() {
  const qc = useQueryClient();
  const refetch = () =>
    Promise.all([qc.invalidateQueries({ queryKey: pocketsKey }), invalidateDashboard(qc)]);
  return useMutation<Pocket, ApiError, { id: string; body: UpdatePocketRequest }>({
    meta: changes(pocketsKey, dashboardKey),
    mutationFn: ({ id, body }) => updatePocket(id, body),
    onSuccess: refetch,
    onError: (err) => {
      if (err.code === "NOT_FOUND") void refetch();
    },
  });
}

// Deleting is a soft delete the server can reverse (putBackPocket, the Undo).
// A NOT_FOUND means the list is stale, so it is refetched.
export function useDeletePocket() {
  const qc = useQueryClient();
  const refetch = () =>
    Promise.all([qc.invalidateQueries({ queryKey: pocketsKey }), invalidateDashboard(qc)]);
  return useMutation<void, ApiError, string>({
    mutationFn: deletePocket,
    onSuccess: refetch,
    onError: (err) => {
      if (err.code === "NOT_FOUND") void refetch();
    },
  });
}

export const budgetKey = ["budget"] as const;

// One query for each Period on screen, all under budgetKey, so every write's
// invalidation of budgetKey reaches them all.
export const budgetPeriodKey = (period: string | null) =>
  [...budgetKey, period ?? "current"] as const;

// `period` is a past Period's `YYYY-MM` label, null for the current Period.
export function useBudget(period: string | null = null) {
  return useQuery<Budget, ApiError>({
    queryKey: budgetPeriodKey(period),
    queryFn: () => getBudget(period ?? undefined),
  });
}

// The answer is the whole Budget, but the query is the one read path:
// invalidate, never patch the cache. The promise is returned so the write
// settles after the figures have been refetched.
export function useUpdateBudget(period: string | null = null) {
  const qc = useQueryClient();
  return useMutation<Budget, ApiError, UpdateBudgetRequest>({
    meta: changes(budgetKey, dashboardKey),
    mutationFn: (body) => updateBudget(body, period ?? undefined),
    onSuccess: () =>
      Promise.all([qc.invalidateQueries({ queryKey: budgetKey }), invalidateDashboard(qc)]),
  });
}

export const categoriesKey = ["categories"] as const;

export function useCategories() {
  return useQuery<CategoryList, ApiError>({ queryKey: categoriesKey, queryFn: listCategories });
}

// A new Category may carry an allocation, which moves the Budget's figures, so
// both reads are invalidated and the write settles after they have refetched.
export function useCreateCategory() {
  const qc = useQueryClient();
  return useMutation<Category, ApiError, CreateCategoryRequest>({
    meta: changes(categoriesKey, budgetKey, dashboardKey),
    mutationFn: createCategory,
    onSuccess: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: categoriesKey }),
        qc.invalidateQueries({ queryKey: budgetKey }),
        invalidateDashboard(qc),
      ]),
  });
}

// A deactivated Category may hold an allocation, so both reads are refetched and
// the write settles after them. A NOT_FOUND means the list is stale.
export function useUpdateCategory() {
  const qc = useQueryClient();
  const refetch = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: categoriesKey }),
      qc.invalidateQueries({ queryKey: budgetKey }),
      invalidateDashboard(qc),
    ]);
  return useMutation<Category, ApiError, { id: string; body: UpdateCategoryRequest }>({
    meta: changes(categoriesKey, budgetKey, dashboardKey),
    mutationFn: ({ id, body }) => updateCategory(id, body),
    onSuccess: refetch,
    onError: (err) => {
      if (err.code === "NOT_FOUND") void refetch();
    },
  });
}

// A deleted Category drops out of every figure at once, so both reads are
// refetched and the write settles after them. A NOT_FOUND means the lists are stale.
export function useDeleteCategory() {
  const qc = useQueryClient();
  const refetch = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: categoriesKey }),
      qc.invalidateQueries({ queryKey: budgetKey }),
      invalidateDashboard(qc),
    ]);
  return useMutation<void, ApiError, string>({
    mutationFn: deleteCategory,
    // Not awaited: the caller closes the dialog on the 204, before the refetched
    // list drops the Category and unmounts the dialog under a stale ?edit=.
    onSuccess: () => void refetch(),
    onError: (err) => {
      if (err.code === "NOT_FOUND") void refetch();
    },
  });
}

export const expensesKey = ["expenses"] as const;

// Keyset paging: each page's `next` is the following request's `after`, and a
// page without one is the last. Pages are only ever appended on demand, never
// fetched ahead.
export function useExpenses(uncategorised = false, deleted = false, filter: ExpenseFilter = {}) {
  return useInfiniteQuery<
    ExpenseList,
    ApiError,
    { pages: ExpenseList[] },
    readonly unknown[],
    string | undefined
  >({
    // Under expensesKey, so one invalidation moves every filtered view too.
    queryKey: [...expensesKey, { uncategorised, deleted, ...filter }],
    queryFn: ({ pageParam }) => listExpenses(pageParam, uncategorised, deleted, filter),
    initialPageParam: undefined,
    getNextPageParam: (last) => last.next,
  });
}

export const expenseKey = (id: string) => ["expense", id] as const;

// A gone Expense answers NOT_FOUND at once; retrying it only holds the screen
// on Loading before the gone-record redirect. Anything else gets the default 3.
export const retryUnlessGone = (failures: number, err: ApiError) =>
  err.status !== 404 && failures < 3;

// One Expense, for the edit route. The form is filled from it once, and Save
// diffs against that same read, so it never refetches while the screen is open
// (a refetch would make an untouched field look changed and overwrite another
// member's edit). A visit never starts from a cached copy: it is dropped when
// the screen is left.
export function useExpense(id: string) {
  return useQuery<Expense, ApiError>({
    queryKey: expenseKey(id),
    queryFn: () => getExpense(id),
    gcTime: 0,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: retryUnlessGone,
  });
}

// A change to an Expense moves the list and, through the Pocket, the default.
export function useUpdateExpense() {
  const qc = useQueryClient();
  return useMutation<Expense, ApiError, { id: string; body: UpdateExpenseRequest }>({
    meta: changes(expensesKey, pocketsKey, dashboardKey),
    mutationFn: ({ id, body }) => updateExpense(id, body),
    onSuccess: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: expensesKey }),
        qc.invalidateQueries({ queryKey: pocketsKey }),
        invalidateDashboard(qc),
      ]),
  });
}

// A new Expense moves the list and the default Pocket (the Pockets read carries
// it), so both are invalidated and the write settles after they have refetched.
export function useCreateExpense() {
  const qc = useQueryClient();
  return useMutation<Expense, ApiError, CreateExpenseRequest>({
    meta: changes(expensesKey, pocketsKey, dashboardKey),
    mutationFn: createExpense,
    onSuccess: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: expensesKey }),
        qc.invalidateQueries({ queryKey: pocketsKey }),
        invalidateDashboard(qc),
      ]),
  });
}

// Deleting and putting back an Expense move the live list, its uncategorised count,
// the Recycle Bin and the default Pocket, so all are invalidated (expensesKey
// covers the lists and the bin). A NOT_FOUND means the lists are stale.
function useExpenseMove<V>(fn: (v: V) => Promise<unknown>, meta?: ReturnType<typeof changes>) {
  const qc = useQueryClient();
  const refetch = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: expensesKey }),
      qc.invalidateQueries({ queryKey: pocketsKey }),
      invalidateDashboard(qc),
    ]);
  return useMutation<unknown, ApiError, V>({
    mutationFn: fn,
    meta,
    // Not awaited: the caller closes its dialog or leaves its screen on the
    // answer, before the refetched list drops the row under it.
    onSuccess: () => void refetch(),
    onError: (err) => {
      if (err.code === "NOT_FOUND") void refetch();
    },
  });
}

export function useDeleteExpense() {
  return useExpenseMove<string>(deleteExpense, changes(expensesKey, pocketsKey, dashboardKey));
}

export function usePutBackExpense() {
  return useExpenseMove<string>(putBackExpense);
}

export const backupsKey = ["backups"] as const;

// The Household's Backups and the status line's instant (GET /backups).
export function useBackups() {
  return useQuery<BackupList, ApiError>({ queryKey: backupsKey, queryFn: listBackups });
}

// A new Backup (201) or "nothing is new" (200): the list is read again either
// way, since a 200 can also have prompted an upload and a retention sweep.
export function useTakeBackup() {
  const qc = useQueryClient();
  return useMutation<{ backup: Backup; created: boolean }, ApiError>({
    meta: changes(backupsKey, offsiteKey),
    mutationFn: takeBackup,
    // The press is now pending off-site: the status is read again to show it.
    onSuccess: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: backupsKey }),
        qc.invalidateQueries({ queryKey: offsiteStatusKey }),
      ]),
  });
}

// The answer is the file itself, so nothing is cached past the caller.
export function useDownloadBackup() {
  return useMutation<Blob, ApiError, { name: string; password: string }>({
    mutationFn: ({ name, password }) => downloadBackup(name, password),
    gcTime: 0,
  });
}

// A staging handle is a secret in effect (it names a staged file): kept by the
// caller only, never cached.
export function useInspectStoredBackup() {
  return useMutation<RestorePreview, ApiError, string>({
    mutationFn: inspectStoredBackup,
    gcTime: 0,
  });
}

// A passphrase typed for an `.age` file rides in the variables: gcTime 0 so
// nothing keeps them once the caller lets go.
export function useInspectUploadedBackup() {
  return useMutation<RestorePreview, ApiError, { file: File; passphrase?: string }>({
    mutationFn: ({ file, passphrase }) => inspectUploadedBackup(file, passphrase),
    gcTime: 0,
    networkMode: "always",
  });
}

export function useInspectOffsiteBackup() {
  return useMutation<RestorePreview, ApiError, { name: string; passphrase?: string }>({
    mutationFn: ({ name, passphrase }) => inspectOffsiteBackup(name, passphrase),
    gcTime: 0,
    networkMode: "always",
  });
}

export const offsiteKey = ["offsite"] as const;
export const offsiteSettingsKey = [...offsiteKey, "settings"] as const;
export const offsiteBackupsKey = [...offsiteKey, "backups"] as const;
export const offsiteStatusKey = [...offsiteKey, "status"] as const;

// How often the status is asked while a press waits for its run, as Uruni.
const pressPollMs = 1000;

// The uploader's status: the off-site instant, the failure and the press.
// Asked only while off-site storage is set, and read again every second while
// a press is pending. When the press is answered the lists are read again, so
// a row the run uploaded says where it now lives.
export function useOffsiteStatus(enabled: boolean) {
  const qc = useQueryClient();
  const query = useQuery<OffsiteStatus, ApiError>({
    queryKey: offsiteStatusKey,
    queryFn: getOffsiteStatus,
    enabled,
    refetchInterval: (q) => (q.state.data?.pending ? pressPollMs : false),
  });
  const pending = query.data?.pending ?? false;
  const wasPending = useRef(false);
  useEffect(() => {
    if (wasPending.current && !pending) {
      void qc.invalidateQueries({ queryKey: backupsKey });
      void qc.invalidateQueries({ queryKey: offsiteBackupsKey });
    }
    wasPending.current = pending;
  }, [pending, qc]);
  return query;
}

// The Household's off-site storage settings (GET /offsite): never a secret, only
// whether each is set, so the cache holds nothing to leak.
export function useOffsiteSettings() {
  return useQuery<OffsiteSettings, ApiError>({
    queryKey: offsiteSettingsKey,
    queryFn: getOffsiteSettings,
  });
}

// The destination's own Backups, listed beside the local ones. Asked only while
// off-site storage is set (`enabled`), since the answer is a 409 otherwise.
export function useOffsiteBackups(enabled: boolean) {
  return useQuery<OffsiteBackupList, ApiError>({
    queryKey: offsiteBackupsKey,
    queryFn: listOffsiteBackups,
    enabled,
    retry: false,
  });
}

// What a change to the settings makes stale: the status line, the destination's
// list, and the settings themselves.
function invalidateOffsite(qc: QueryClient) {
  return Promise.all([
    qc.invalidateQueries({ queryKey: offsiteKey }),
    qc.invalidateQueries({ queryKey: backupsKey }),
  ]);
}

// The request holds the secrets the person typed. gcTime 0 so the mutation,
// variables and all, leaves the cache the moment its observer lets go; the
// answer (no secret in it) goes into the settings query. networkMode "always"
// on every request that carries a secret: offline, the default pauses the
// mutation and keeps its variables until the connection returns.
export function useSaveOffsiteSettings() {
  const qc = useQueryClient();
  return useMutation<OffsiteSettings, ApiError, SaveOffsiteRequest>({
    meta: changes(offsiteKey, backupsKey),
    mutationFn: saveOffsiteSettings,
    gcTime: 0,
    networkMode: "always",
    onSuccess: (settings) => {
      qc.setQueryData(offsiteSettingsKey, settings);
      return invalidateOffsite(qc);
    },
  });
}

export const myMailKey = ["my-mail"] as const;

// The caller's own mail settings (GET /me/mail), read only while the server's
// mail is on: with it off the route answers 409 MAIL_NOT_ENABLED.
export function useMyMailSettings(enabled: boolean) {
  return useQuery<MailSettings, ApiError>({
    queryKey: myMailKey,
    queryFn: getMyMailSettings,
    enabled,
  });
}

// networkMode "always" and gcTime 0: a turn-on carries the password, which an
// offline click must not pause and keep.
export function useSetMyMailSettings() {
  const qc = useQueryClient();
  return useMutation<MailSettings, ApiError, SetMailSettingsRequest>({
    meta: changes(myMailKey),
    mutationFn: setMyMailSettings,
    gcTime: 0,
    networkMode: "always",
    onSuccess: (settings) => {
      qc.setQueryData(myMailKey, settings);
    },
  });
}

// Carries the password, so as useSetMyMailSettings. Never retried: a second
// request would be a second mail.
export function useSendMyBackupNow() {
  const qc = useQueryClient();
  return useMutation<SendNowResult, ApiError, CurrentPasswordRequest>({
    meta: changes(myMailKey),
    mutationFn: sendMyBackupNow,
    gcTime: 0,
    networkMode: "always",
    retry: false,
    onSuccess: (result) => {
      // `attached` is this send's answer, not one of the settings.
      const settings: MailSettings & { attached?: boolean } = { ...result };
      delete settings.attached;
      qc.setQueryData<MailSettings>(myMailKey, settings);
    },
    // A failed send is recorded as the last failure; a refusal is not. Not
    // returned: the dialog's message must not wait for this read.
    onError: (err) => {
      if (err.code === "SEND_NOW_FAILED") void qc.invalidateQueries({ queryKey: myMailKey });
    },
  });
}

export const backupPassphraseKey = ["backup-passphrase"] as const;

// Whether the Household has a Backup passphrase (GET /backups/passphrase): a
// boolean and a generation, never the passphrase, so the cache holds nothing to
// leak.
export function useBackupPassphrase() {
  return useQuery<BackupPassphrase, ApiError>({
    queryKey: backupPassphraseKey,
    queryFn: getBackupPassphrase,
  });
}

// The passphrase the person typed rides in the variables: gcTime 0 so the
// mutation leaves the cache the moment its observer lets go, and networkMode
// "always" so an offline click does not pause it with the secret held.
export function useSetBackupPassphrase() {
  const qc = useQueryClient();
  return useMutation<BackupPassphrase, ApiError, { passphrase: string; password: string }>({
    meta: changes(backupPassphraseKey, offsiteKey, backupsKey, myMailKey),
    mutationFn: ({ passphrase, password }) => setBackupPassphrase(passphrase, password),
    gcTime: 0,
    networkMode: "always",
    onSuccess: (answer) => {
      qc.setQueryData(backupPassphraseKey, answer);
      // A change stops the uploader's run and drops what it remembered, and
      // clears every Member's last-mailed mark (M16), so the Mail page refetches.
      return Promise.all([invalidateOffsite(qc), qc.invalidateQueries({ queryKey: myMailKey })]);
    },
  });
}

export function useClearBackupPassphrase() {
  const qc = useQueryClient();
  return useMutation<void, ApiError, string>({
    meta: changes(backupPassphraseKey),
    mutationFn: clearBackupPassphrase,
    gcTime: 0,
    networkMode: "always",
    onSuccess: () => qc.invalidateQueries({ queryKey: backupPassphraseKey }),
  });
}

export function useRemoveOffsiteSettings() {
  const qc = useQueryClient();
  return useMutation<void, ApiError, string>({
    meta: changes(offsiteKey, backupsKey),
    mutationFn: removeOffsiteSettings,
    gcTime: 0,
    networkMode: "always",
    onSuccess: () => invalidateOffsite(qc),
  });
}

// The answer is for the screen that asked and is kept nowhere else.
export function useTestOffsiteSettings() {
  return useMutation<OffsiteTestResult, ApiError>({
    mutationFn: testOffsiteSettings,
    gcTime: 0,
  });
}

export function useRestoreBackup() {
  return useMutation<RestoreResult, ApiError, { handle: string; password: string }>({
    mutationFn: ({ handle, password }) => restoreBackup(handle, password),
    meta: replacesSession,
    gcTime: 0,
  });
}

export function useUndoRestore() {
  return useMutation<RestoreResult, ApiError, { name: string; currentPassword: string }>({
    mutationFn: ({ name, currentPassword }) => undoRestore(name, currentPassword),
    meta: replacesSession,
    gcTime: 0,
  });
}
