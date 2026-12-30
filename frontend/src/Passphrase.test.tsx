import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { toast } from "sonner";
import { onlineManager } from "@tanstack/react-query";
import type { components } from "@/api/schema.gen";
import { alice, defaultHandlers, envelope, server } from "@/test/server";
import { renderApp } from "@/test/render";
import { lostRoute, press, unsure, type How } from "@/test/lost";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";
import { i18n } from "@/i18n";

vi.mock("sonner", async () => (await import("@/test/sonnerMock")).sonnerMock());

type OffsiteState = components["schemas"]["OffsiteState"];
type ErrorCode = components["schemas"]["ErrorCode"];
type BackupPassphrase = components["schemas"]["BackupPassphrase"];

const toastMock = vi.mocked(toast);
const bp = enGB.backupPassphrase;
const f = bp.form;
const PASSWORD = "correct-horse";
const PASSPHRASE = "a long typed passphrase";

type Fail = { code: ErrorCode; status: number; args?: Record<string, unknown> };
type World = {
  passphrase: BackupPassphrase;
  state: OffsiteState;
  password: string;
  writes: { passphrase: string; current_password: string }[];
  clears: { current_password: string }[];
  answer?: Fail;
  readFails?: boolean;
};
const world = (over: Partial<World> = {}): World => ({
  passphrase: { set: false, key_generation: 0 },
  state: "not_set",
  password: PASSWORD,
  writes: [],
  clears: [],
  ...over,
});

const fail = (a: Fail) => HttpResponse.json(envelope(a.code, a.args), { status: a.status });

function use(w: World, me: typeof alice = alice) {
  server.use(
    http.get("/api/backups", () => HttpResponse.json({ items: [], offsite_state: w.state })),
    http.get("/api/offsite/backups", () => HttpResponse.json({ items: [] })),
    http.get("/api/offsite/status", () => HttpResponse.json({ running: false, pending: false })),
    http.get("/api/backups/passphrase", () =>
      w.readFails ? fail({ code: "INTERNAL", status: 500 }) : HttpResponse.json(w.passphrase),
    ),
    http.put("/api/backups/passphrase", async ({ request }) => {
      const body = (await request.json()) as { passphrase: string; current_password: string };
      w.writes.push(body);
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      if (w.answer) return fail(w.answer);
      w.passphrase = { set: true, key_generation: w.passphrase.key_generation + 1 };
      return HttpResponse.json(w.passphrase);
    }),
    http.post("/api/backups/passphrase/clear", async ({ request }) => {
      const body = (await request.json()) as { current_password: string };
      w.clears.push(body);
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      if (w.answer) return fail(w.answer);
      w.passphrase = { set: false, key_generation: w.passphrase.key_generation };
      return new HttpResponse(null, { status: 204 });
    }),
    ...defaultHandlers({ signedIn: true, me }),
  );
}

const user = () => userEvent.setup();
// Not `main` of the document at call time: the first one is the sign-in
// loader, gone once the page renders.
const main = () => screen;

beforeEach(() => {
  vi.clearAllMocks();
  void i18n.changeLanguage("en-GB");
});

const open = async (u: ReturnType<typeof userEvent.setup>, name: string) => {
  await u.click(await main().findByRole("button", { name }));
  return within(await screen.findByRole("dialog"));
};

describe("the Backup passphrase part of the Backups page", () => {
  it("says none is set, says it cannot be recovered, and offers only Set", async () => {
    use(world());
    renderApp("/settings/backups");

    expect(await main().findByRole("heading", { level: 3, name: bp.title })).toBeVisible();
    expect(await main().findByText(bp.notSet)).toBeVisible();
    expect(main().getByRole("button", { name: bp.set })).toHaveClass("w-full");
    expect(main().queryByRole("button", { name: bp.change })).toBeNull();
    expect(main().queryByRole("button", { name: bp.clear })).toBeNull();
  });

  it("offers Change and Clear once one is set, and never shows the passphrase", async () => {
    use(world({ passphrase: { set: true, key_generation: 1 } }));
    renderApp("/settings/backups");

    expect(await main().findByText(bp.isSet)).toBeVisible();
    expect(main().getByRole("button", { name: bp.change })).toBeVisible();
    expect(main().getByRole("button", { name: bp.clear })).toBeVisible();
    expect(main().queryByRole("button", { name: bp.set })).toBeNull();
  });

  it("sets one: typed twice, with the password, one toast, and nothing left behind", async () => {
    const w = world();
    use(w);
    const u = user();
    const view = renderApp("/settings/backups");

    const d = await open(u, bp.set);
    expect(view.param("passphrase")).toBe("set");
    expect(d.getByRole("heading", { name: f.setTitle })).toBeVisible();
    expect(d.getByText(bp.warning)).toBeVisible();
    // The repeat appears once a passphrase is typed; both are new secrets.
    expect(d.queryByLabelText(f.passphraseAgain)).toBeNull();
    await u.type(d.getByLabelText(f.passphrase, { exact: true }), PASSPHRASE);
    await u.type(d.getByLabelText(f.passphraseAgain), PASSPHRASE);
    for (const label of [f.passphrase, f.passphraseAgain]) {
      const input = d.getByLabelText(label, { exact: true });
      expect(input).toHaveAttribute("type", "password");
      expect(input).toHaveAttribute("autocomplete", "new-password");
    }
    await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);
    await u.click(d.getByRole("button", { name: f.save }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.writes).toEqual([{ passphrase: PASSPHRASE, current_password: PASSWORD }]);
    expect(toastMock).toHaveBeenCalledTimes(1);
    expect(toastMock.mock.calls[0]![0]).toBe(f.savedFirst);
    expect(view.param("passphrase")).toBeNull();
    expect(await main().findByText(bp.isSet)).toBeVisible();
    await waitFor(() => expect(view.client.getMutationCache().getAll()).toHaveLength(0));
    const everywhere =
      JSON.stringify(
        view.client
          .getQueryCache()
          .getAll()
          .map((q) => ({ key: q.queryKey, state: q.state })),
      ) +
      JSON.stringify(toastMock.mock.calls) +
      (view.getByTestId("location").textContent ?? "") +
      document.documentElement.outerHTML;
    expect(everywhere).not.toContain(PASSPHRASE);
    expect(everywhere).not.toContain(PASSWORD);
  });

  it("changes it, with its own title and toast, asking the password again", async () => {
    const w = world({ passphrase: { set: true, key_generation: 1 } });
    use(w);
    const u = user();
    renderApp("/settings/backups");

    const d = await open(u, bp.change);
    expect(d.getByRole("heading", { name: f.changeTitle })).toBeVisible();
    await u.type(d.getByLabelText(f.passphrase, { exact: true }), PASSPHRASE);
    await u.type(d.getByLabelText(f.passphraseAgain), PASSPHRASE);
    await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);
    await u.click(d.getByRole("button", { name: f.save }));

    await waitFor(() => expect(w.writes).toHaveLength(1));
    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(toastMock.mock.calls[0]![0]).toBe(f.changed);
  });

  it.each([
    ["no passphrase", "", "", bp.errors.required],
    ["a short passphrase", "short one", "short one", bp.errors.short],
    ["a trailing space", "twelve chars ok ", "twelve chars ok ", bp.errors.space],
    ["two that differ", "twelve chars ok", "twelve chars oh", bp.errors.mismatch],
  ])("refuses %s without sending", async (_label, first, again, message) => {
    const w = world();
    use(w);
    const u = user();
    renderApp("/settings/backups");

    const d = await open(u, bp.set);
    if (first !== "") {
      await u.type(d.getByLabelText(f.passphrase, { exact: true }), first);
      await u.type(d.getByLabelText(f.passphraseAgain), again);
    }
    await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);
    // Save stays off until a passphrase is typed; the required message shows on
    // a submit with a password alone (Enter).
    if (first === "") {
      expect(d.getByRole("button", { name: f.save })).toBeDisabled();
      return;
    }
    await u.click(d.getByRole("button", { name: f.save }));
    expect(await d.findByText(message)).toBeVisible();
    expect(w.writes).toEqual([]);
  });

  it("shows a wrong password under the field and keeps the dialog and what was typed", async () => {
    const w = world({ password: "something-else" });
    use(w);
    const u = user();
    renderApp("/settings/backups");

    const d = await open(u, bp.set);
    await u.type(d.getByLabelText(f.passphrase, { exact: true }), PASSPHRASE);
    await u.type(d.getByLabelText(f.passphraseAgain), PASSPHRASE);
    await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);
    await u.click(d.getByRole("button", { name: f.save }));

    expect(await d.findByText(enGB.errors.INVALID_CURRENT_PASSWORD)).toBeVisible();
    expect(d.getByLabelText(f.passphrase, { exact: true })).toHaveValue(PASSPHRASE);
    expect(toastMock).not.toHaveBeenCalled();
  });

  it("puts a refused passphrase under its field, in this form's words", async () => {
    use(
      world({
        answer: { code: "VALIDATION", status: 400, args: { field: "passphrase", rule: "pattern" } },
      }),
    );
    const u = user();
    renderApp("/settings/backups");

    const d = await open(u, bp.set);
    await u.type(d.getByLabelText(f.passphrase, { exact: true }), PASSPHRASE);
    await u.type(d.getByLabelText(f.passphraseAgain), PASSPHRASE);
    await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);
    await u.click(d.getByRole("button", { name: f.save }));

    await waitFor(() =>
      expect(d.getByLabelText(f.passphrase, { exact: true })).toHaveAccessibleDescription(
        new RegExp(bp.errors.space),
      ),
    );
  });

  it("sends the save even while the browser says it is offline, so no paused request holds the secrets", async () => {
    const w = world();
    use(w);
    const u = user();
    const view = renderApp("/settings/backups");

    const d = await open(u, bp.set);
    await u.type(d.getByLabelText(f.passphrase, { exact: true }), PASSPHRASE);
    await u.type(d.getByLabelText(f.passphraseAgain), PASSPHRASE);
    await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);
    onlineManager.setOnline(false);
    try {
      await u.click(d.getByRole("button", { name: f.save }));
      await waitFor(() => expect(w.writes).toHaveLength(1));
      await waitFor(() => expect(view.client.getMutationCache().getAll()).toHaveLength(0));
    } finally {
      onlineManager.setOnline(true);
    }
  });

  it("clears it on the password, saying Backups already sent stay under it", async () => {
    const w = world({ passphrase: { set: true, key_generation: 2 } });
    use(w);
    const u = user();
    const view = renderApp("/settings/backups");

    const d = await open(u, bp.clear);
    expect(view.param("passphrase")).toBe("clear");
    expect(d.getByText(bp.clearForm.body)).toHaveClass("text-attention");
    expect(d.getByRole("button", { name: bp.clearForm.submit })).toBeDisabled();
    await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);
    await u.click(d.getByRole("button", { name: bp.clearForm.submit }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.clears).toEqual([{ current_password: PASSWORD }]);
    expect(toastMock.mock.calls[0]![0]).toBe(bp.clearForm.done);
    expect(await main().findByText(bp.notSet)).toBeVisible();
  });

  it("shows a wrong password on a clear and clears nothing", async () => {
    const w = world({ passphrase: { set: true, key_generation: 1 }, password: "other" });
    use(w);
    const u = user();
    renderApp("/settings/backups");

    const d = await open(u, bp.clear);
    await u.type(d.getByLabelText(enGB.backups.password), "nope");
    await u.click(d.getByRole("button", { name: bp.clearForm.submit }));

    expect(await d.findByText(enGB.errors.INVALID_CURRENT_PASSWORD)).toBeVisible();
    expect(w.passphrase.set).toBe(true);
  });

  it.each([
    ["BACKUP_PASSPHRASE_USED_BY_OFFSITE" as const],
    ["BACKUP_PASSPHRASE_USED_BY_MAIL" as const],
  ])("words a refused clear with %s above the footer", async (code) => {
    use(world({ passphrase: { set: true, key_generation: 1 }, answer: { code, status: 409 } }));
    const u = user();
    renderApp("/settings/backups");

    const d = await open(u, bp.clear);
    await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);
    await u.click(d.getByRole("button", { name: bp.clearForm.submit }));

    expect(await d.findByRole("alert")).toHaveTextContent(enGB.errors[code]);
  });

  it("does not offer Clear while off-site storage is set, and says why with a link", async () => {
    use(world({ passphrase: { set: true, key_generation: 1 }, state: "set" }));
    renderApp("/settings/backups");

    expect(await main().findByText(bp.usedByOffsite, { exact: false })).toBeVisible();
    expect(main().getByRole("link", { name: bp.offsiteLink })).toHaveAttribute(
      "href",
      "/settings/offsite",
    );
    expect(main().queryByRole("button", { name: bp.clear })).toBeNull();
    expect(main().getByRole("button", { name: bp.change })).toBeVisible();
  });

  it("drops a clear link that has nothing to clear instead of showing an empty dialog", async () => {
    use(world());
    const view = renderApp("/settings/backups?passphrase=clear");

    await main().findByText(bp.notSet);
    await waitFor(() => expect(view.param("passphrase")).toBeNull());
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("says plainly when it cannot read whether one is set, and offers nothing", async () => {
    use(world({ readFails: true }));
    renderApp("/settings/backups");

    expect(await main().findByText(bp.readFailed)).toBeVisible();
    expect(main().queryByRole("button", { name: bp.set })).toBeNull();
  });

  it("carries the section in id-ID too", async () => {
    use(world(), { ...alice, locale: "id-ID" });
    renderApp("/settings/backups");

    expect(await main().findByText(idID.backupPassphrase.notSet)).toBeVisible();
    expect(main().getByRole("button", { name: idID.backupPassphrase.set })).toBeVisible();
  });
});

describe("a lost answer on the Backup passphrase (#425, #435)", () => {
  afterEach(() => vi.useRealTimers());

  const ops = {
    set: { method: "put", path: "/api/backups/passphrase", was: false },
    change: { method: "put", path: "/api/backups/passphrase", was: true },
    clear: { method: "post", path: "/api/backups/passphrase/clear", was: true },
  } as const;
  const cases = (Object.keys(ops) as (keyof typeof ops)[]).flatMap((op) =>
    (["dropped", "proxy", "limit"] as How[]).map((how) => [op, how] as const),
  );

  // Fills the dialog of `op` and hands back its submit button.
  async function ready(u: ReturnType<typeof userEvent.setup>, op: keyof typeof ops) {
    const d = await open(u, { set: bp.set, change: bp.change, clear: bp.clear }[op]);
    if (op !== "clear") {
      await u.type(d.getByLabelText(f.passphrase, { exact: true }), PASSPHRASE);
      await u.type(d.getByLabelText(f.passphraseAgain), PASSPHRASE);
    }
    await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);
    return d.getByRole("button", { name: op === "clear" ? bp.clearForm.submit : f.save });
  }

  it.each(cases)("says a %s is not known after %s, and reads it again", async (op, how) => {
    const { method, path, was } = ops[op];
    const w = world({ passphrase: { set: was, key_generation: was ? 1 : 0 } });
    use(w);
    server.use(lostRoute(method, path, how));
    const u = user();
    renderApp("/settings/backups");

    const submit = await ready(u, op);
    // What Afloat holds once the lost write has gone through.
    w.passphrase = { set: op !== "clear", key_generation: 2 };
    await press(submit, how, 120_000);

    const dialog = within(await screen.findByRole("dialog"));
    expect(await dialog.findByText(unsure["en-GB"])).toBeVisible();
    expect(screen.queryByText(enGB.errors.NETWORK)).toBeNull();
    expect(await screen.findByText(op === "clear" ? bp.notSet : bp.isSet)).toBeInTheDocument();
    expect(dialog.getByText(unsure["en-GB"])).toBeVisible();
    expect(toastMock).not.toHaveBeenCalled();
  });

  it("says it in id-ID", async () => {
    use(world(), { ...alice, locale: "id-ID" });
    server.use(lostRoute("put", "/api/backups/passphrase", "dropped"));
    const u = user();
    renderApp("/settings/backups");

    const id = idID.backupPassphrase;
    const d = await open(u, id.set);
    await u.type(d.getByLabelText(id.form.passphrase, { exact: true }), PASSPHRASE);
    await u.type(d.getByLabelText(id.form.passphraseAgain), PASSPHRASE);
    await u.type(d.getByLabelText(idID.backups.password), PASSWORD);
    await u.click(d.getByRole("button", { name: id.form.save }));

    expect(await d.findByText(unsure["id-ID"])).toBeVisible();
  });
});
