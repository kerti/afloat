import {
  MutationCache,
  QueryCache,
  QueryClient,
  type QueryClientConfig,
  type QueryKey,
} from "@tanstack/react-query";
import { ApiError, getMe, isLostAnswer } from "./client";
import { browserLocale, changeLocale } from "@/i18n";

export const meKey = ["me"] as const;

// Everything the last User left behind. Sign-out and a session that ended on
// its own (expiry, revocation) both run this, so they cannot drift apart.
export async function clearSession(qc: QueryClient): Promise<void> {
  // A fetch still in flight would land after the clear below and put the
  // last User's answer back in the cache.
  await qc.cancelQueries();
  // The next person at this device is not the last User: back to the
  // browser's language until someone signs in.
  void changeLocale(browserLocale());
  qc.setQueryData(meKey, null);
  qc.removeQueries({ predicate: (q) => q.queryKey[0] !== meKey[0] });
}

// After a Restore the whole Household changed under the SPA: every cached
// answer but the session's own is dropped, and what is on screen is read
// again. /me stays (this Member is still signed in, on a new session) but is
// read again too, since the Household's own settings came back with the file.
export async function dropHouseholdCache(qc: QueryClient): Promise<void> {
  await qc.cancelQueries();
  await qc.resetQueries({ predicate: (q) => q.queryKey[0] !== meKey[0] });
  await qc.invalidateQueries({ queryKey: meKey });
}

// A write whose answer was lost may have gone through, so what it could have
// changed is read again (#425, #435). A read that fails puts a screen's error
// state over the form that is saying so, so Afloat is asked for first; while it
// cannot be reached the reads are only marked stale.
export async function rereadAfterLost(qc: QueryClient, keys: readonly QueryKey[]): Promise<void> {
  const reachable = await getMe().then(
    () => true,
    (err: unknown) => !isLostAnswer(err),
  );
  const refetchType = reachable ? "active" : "none";
  await Promise.all(keys.map((queryKey) => qc.invalidateQueries({ queryKey, refetchType })));
}

// A mutation names in `meta.changes` what it could have changed.
export const changes = (...keys: QueryKey[]) => ({ changes: keys });

// A Restore and its undo end the old session and set a new one (#406), so while
// one is pending another request, sent with the old cookie, can answer 401. That
// says nothing about the session the browser is about to hold. Afterwards
// dropHouseholdCache asks everything again, /me included, and a session that is
// really gone ends there.
export const replacesSession = { replacesSession: true };

export const sessionBeingReplaced = (qc: QueryClient) =>
  qc.isMutating({ predicate: (m) => !!m.options.meta?.replacesSession }) > 0;

// Only UNAUTHORIZED means "no valid session". Login's wrong password is also
// a 401 but carries INVALID_CREDENTIALS: nobody was signed in, nothing to clear.
// The onboarding gate's 401 is about its handshake, not a session: calls
// carrying meta.handshake never end one.
const sessionEnded = (err: unknown, meta?: Record<string, unknown>) =>
  !meta?.handshake && err instanceof ApiError && err.status === 401 && err.code === "UNAUTHORIZED";

// A 400 is the request's own fault and asking again cannot change it; retrying
// one only holds a screen on Loading for the default backoff (about 7 s), as a
// refused `?period=` on Home did before its fallback (#172). Anything else gets
// the default 3. A config's own `retry` (the tests' `false`) wins.
export const retryUnlessRefused = (failures: number, err: unknown) =>
  !(err instanceof ApiError && err.status === 400) && failures < 3;

export function createQueryClient(config: QueryClientConfig = {}): QueryClient {
  let hadUser = false;
  const end = () => {
    // A 401 with nobody signed in ended no session and has nothing of anyone's
    // to clear. Clearing anyway removes the failing query from under its
    // still-mounted screen, which refetches it, 401s again, and loops.
    if (!hadUser) return;
    hadUser = false;
    void clearSession(client);
  };
  const client: QueryClient = new QueryClient({
    ...config,
    defaultOptions: {
      ...config.defaultOptions,
      queries: { retry: retryUnlessRefused, ...config.defaultOptions?.queries },
    },
    queryCache: new QueryCache({
      onError: (err, query) => {
        if (sessionEnded(err, query.meta) && !sessionBeingReplaced(client)) end();
      },
      // useMe turns a 401 into null, so /me never reaches onError: a User
      // becoming null is how its session ending shows up here. setQueryData
      // (sign-out) does not fire this, and the clear leaves /me alone, so
      // there is no refetch to loop on.
      onSuccess: (data, query) => {
        if (query.queryKey[0] !== meKey[0]) return;
        if (data) hadUser = true;
        else if (hadUser) end();
      },
    }),
    mutationCache: new MutationCache({
      onError: (err, _vars, _ctx, mutation) => {
        const keys = mutation.meta?.changes as QueryKey[] | undefined;
        // Not awaited: the form must not stay pending for these reads.
        if (keys && isLostAnswer(err)) void rereadAfterLost(client, keys);
        if (!sessionEnded(err, mutation.meta)) return;
        // A Restore's own 401 is the answer to it (it is still pending here),
        // not a neighbour's.
        if (mutation.meta?.replacesSession || !sessionBeingReplaced(client)) end();
      },
    }),
  });
  return client;
}
