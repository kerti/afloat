import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as client from "./client";

// The time limits (#435), on a fake clock. `fetch` is stubbed here, not faked
// by msw, so that it does what a browser's does when the signal aborts, midway
// through a body included.

const WRITE = 20_000;
const LONG = 120_000;
const SEND = 15 * 60_000;

const id = "0192f0a0-0000-7000-8000-000000000001";
const file = () => new File(["x"], "backup.json.gz");

// Every request that is not a plain read: the call, its limit, and the code a
// person is told once it is reached. NETWORK is for what changes nothing.
const writes: [string, () => Promise<unknown>, number, "TIMEOUT" | "NETWORK"][] = [
  ["localLogin", () => client.localLogin({ email: "a@b.co", password: "p" }), WRITE, "NETWORK"],
  ["localRegister", () => client.localRegister({} as never), WRITE, "TIMEOUT"],
  ["lookupInvitation", () => client.lookupInvitation({ token: "t" }), WRITE, "NETWORK"],
  ["localJoin", () => client.localJoin({} as never), WRITE, "TIMEOUT"],
  ["commitOnboardingChoice", () => client.commitOnboardingChoice({} as never), WRITE, "TIMEOUT"],
  ["updateHousehold", () => client.updateHousehold({}), WRITE, "TIMEOUT"],
  ["updateMe", () => client.updateMe({}), WRITE, "TIMEOUT"],
  ["changeEmail", () => client.changeEmail({} as never), WRITE, "TIMEOUT"],
  ["changePassword", () => client.changePassword({} as never), WRITE, "TIMEOUT"],
  ["logout", () => client.logout(), WRITE, "TIMEOUT"],
  ["createInvitation", () => client.createInvitation({} as never), WRITE, "TIMEOUT"],
  ["revokeInvitation", () => client.revokeInvitation(id), WRITE, "TIMEOUT"],
  ["createPocket", () => client.createPocket({} as never), WRITE, "TIMEOUT"],
  ["updatePocket", () => client.updatePocket(id, {}), WRITE, "TIMEOUT"],
  ["deletePocket", () => client.deletePocket(id), WRITE, "TIMEOUT"],
  ["putBackPocket", () => client.putBackPocket(id), WRITE, "TIMEOUT"],
  ["updateBudget", () => client.updateBudget({}), WRITE, "TIMEOUT"],
  ["createCategory", () => client.createCategory({} as never), WRITE, "TIMEOUT"],
  ["updateCategory", () => client.updateCategory(id, {}), WRITE, "TIMEOUT"],
  ["deleteCategory", () => client.deleteCategory(id), WRITE, "TIMEOUT"],
  ["putBackCategory", () => client.putBackCategory(id), WRITE, "TIMEOUT"],
  ["createExpense", () => client.createExpense({} as never), WRITE, "TIMEOUT"],
  ["updateExpense", () => client.updateExpense(id, {}), WRITE, "TIMEOUT"],
  ["deleteExpense", () => client.deleteExpense(id), WRITE, "TIMEOUT"],
  ["putBackExpense", () => client.putBackExpense(id), WRITE, "TIMEOUT"],
  ["setMyMailSettings", () => client.setMyMailSettings({} as never), WRITE, "TIMEOUT"],
  ["takeBackup", () => client.takeBackup(), LONG, "TIMEOUT"],
  ["downloadBackup", () => client.downloadBackup("n", "p"), LONG, "NETWORK"],
  ["inspectStoredBackup", () => client.inspectStoredBackup("n"), LONG, "NETWORK"],
  ["inspectUploadedBackup", () => client.inspectUploadedBackup(file()), LONG, "NETWORK"],
  ["inspectOffsiteBackup", () => client.inspectOffsiteBackup("n"), LONG, "NETWORK"],
  ["restoreBackup", () => client.restoreBackup("h", "p"), LONG, "TIMEOUT"],
  ["undoRestore", () => client.undoRestore("n", "p"), LONG, "TIMEOUT"],
  ["setBackupPassphrase", () => client.setBackupPassphrase("x", "p"), LONG, "TIMEOUT"],
  ["clearBackupPassphrase", () => client.clearBackupPassphrase("p"), LONG, "TIMEOUT"],
  ["saveOffsiteSettings", () => client.saveOffsiteSettings({} as never), LONG, "TIMEOUT"],
  ["removeOffsiteSettings", () => client.removeOffsiteSettings("p"), LONG, "TIMEOUT"],
  ["testOffsiteSettings", () => client.testOffsiteSettings(), LONG, "NETWORK"],
  ["sendMyBackupNow", () => client.sendMyBackupNow({ current_password: "p" }), SEND, "TIMEOUT"],
];

// What a promise has come to so far, without waiting for it.
function watch(p: Promise<unknown>) {
  const seen: { ok?: unknown; code?: string } = {};
  p.then(
    (v) => (seen.ok = v ?? true),
    (e: { code?: string }) => (seen.code = e.code ?? String(e)),
  );
  return seen;
}

// Lets the fake network and the promises behind it run; no clock moves.
async function flush() {
  for (let i = 0; i < 10; i++) await new Promise((r) => setImmediate(r));
}

async function after(ms: number) {
  await vi.advanceTimersByTimeAsync(ms);
  await flush();
}

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });

const aborted = () => new DOMException("aborted", "AbortError");

// Stubs fetch with `answer`; an abort rejects it, as in a browser.
function network(answer: (signal: AbortSignal | null | undefined) => Promise<Response>) {
  const fetch = vi.fn((_url: string, init: RequestInit) => {
    const { signal } = init;
    return new Promise<Response>((resolve, reject) => {
      signal?.addEventListener("abort", () => reject(aborted()));
      void answer(signal).then(resolve);
    });
  });
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

const silent = () => network(() => new Promise(() => {}));

function held(response: () => Response) {
  let release = () => {};
  const gate = new Promise<void>((r) => (release = () => r()));
  network(() => gate.then(response));
  return () => release();
}

// The headers are in, the rest of the body is not.
function stalled() {
  let finish = () => {};
  network((signal) => {
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(new TextEncoder().encode('{"id"'));
        signal?.addEventListener("abort", () => c.error(aborted()));
        finish = () => {
          c.enqueue(new TextEncoder().encode(':"1"}'));
          c.close();
        };
      },
    });
    return Promise.resolve(new Response(body, { status: 200 }));
  });
  return () => finish();
}

beforeEach(() => vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] }));
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("a write gives up at its limit and not before", () => {
  it.each(writes)("%s", async (_name, call, limit, code) => {
    silent();
    const seen = watch(call());
    await after(limit - 1);
    expect(seen).toEqual({});
    await after(1);
    expect(seen).toEqual({ code });
    expect(client.isLostAnswer(new client.ApiError(0, code))).toBe(true);
  });

  it("has a row for every request the client makes that is not a read", () => {
    const exported = Object.entries(client)
      .filter(([, v]) => typeof v === "function")
      .map(([k]) => k)
      .filter((k) => !/^(get|list)/.test(k))
      .filter((k) => !["ApiError", "isLostAnswer", "request"].includes(k));
    expect(exported.sort()).toEqual(writes.map(([name]) => name).sort());
  });
});

describe("what a limit leaves alone", () => {
  it("uses an answer that comes just in time, and clears its timer", async () => {
    const release = held(() => json(201, { id }));
    const seen = watch(client.createPocket({} as never));
    await after(WRITE - 1);
    release();
    await flush();
    expect(seen).toEqual({ ok: { id } });
    expect(vi.getTimerCount()).toBe(0);
  });

  it("never cuts a read", async () => {
    const release = held(() => json(200, { items: [] }));
    const seen = watch(client.listPockets());
    await after(60 * 60_000);
    expect(seen).toEqual({});
    release();
    await flush();
    expect(seen).toEqual({ ok: { items: [] } });
  });

  it("counts a write's answer as in only once its body is", async () => {
    stalled();
    const seen = watch(client.createPocket({} as never));
    await after(WRITE);
    expect(seen).toEqual({ code: "TIMEOUT" });
  });

  it("never cuts a Backup that is still arriving", async () => {
    const finish = stalled();
    const seen = watch(client.downloadBackup("n", "p"));
    await after(60 * 60_000);
    expect(seen).toEqual({});
    finish();
    await flush();
    expect(seen.ok).toBeDefined();
  });

  it("keeps a caller's own abort working, and apart from the limit", async () => {
    silent();
    const caller = new AbortController();
    const seen = watch(client.request("/pockets", { method: "POST", signal: caller.signal }));
    await flush();
    caller.abort();
    await flush();
    expect(seen).toEqual({ code: "NETWORK" });
    expect(vi.getTimerCount()).toBe(0);
  });
});
