import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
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

type Backup = components["schemas"]["Backup"];
type OffsiteBackup = components["schemas"]["OffsiteBackup"];
type OffsiteSettings = components["schemas"]["OffsiteSettings"];
type OffsiteTestResult = components["schemas"]["OffsiteTestResult"];
type OffsiteState = components["schemas"]["OffsiteState"];
type OffsiteStatus = components["schemas"]["OffsiteStatus"];
type OffsiteCategory = components["schemas"]["OffsiteCategory"];
type SaveBody = components["schemas"]["SaveOffsiteRequest"];
type ErrorCode = components["schemas"]["ErrorCode"];
type Preview = components["schemas"]["RestorePreview"];
type BackupPassphrase = components["schemas"]["BackupPassphrase"];

const toastMock = vi.mocked(toast);
const o = enGB.offsite;
const f = enGB.offsite.form;
const b = enGB.backups;
const hid = "0192f0a0-0000-7000-8000-000000000001";
const name = (stamp: string, kind: string) =>
  `afloat-${hid}-${stamp}-${kind}-fv1-3f2a9c01d4be.json.gz`;

// What the person types. None of it may be found anywhere after a save.
const SECRETS = {
  accessKey: "AKIA-typed-access-key",
  secretKey: "typed-secret-key-value",
  passphrase: "typed passphrase one two",
  password: "correct-horse",
};

const local = (stamp: string, kind: Backup["kind"], iso: string, location: Backup["location"]) =>
  ({
    name: name(stamp, kind.replace("_", "-")),
    kind,
    taken_at: iso,
    format_version: 1,
    size_bytes: 2048,
    location,
  }) satisfies Backup;
const remote = (
  stamp: string,
  kind: OffsiteBackup["kind"],
  iso: string,
  currentPassphrase = true,
): OffsiteBackup => ({
  name: name(stamp, kind),
  kind,
  taken_at: iso,
  size_bytes: 900,
  current_passphrase: currentPassphrase,
});

const preview: Preview = {
  handle: "handle-1",
  expires_at: "2026-12-17T01:15:00Z",
  taken_at: "2026-12-16T08:30:00.123Z",
  rows: {
    pockets: { leave: 0, come_back: 1, changed: 0 },
    categories: { leave: 2, come_back: 0, changed: 1 },
    budgets: { leave: 0, come_back: 0, changed: 0 },
    expenses: { leave: 14, come_back: 3, changed: 2 },
  },
};

const notSet: OffsiteSettings = {
  configured: false,
  access_key_id_set: false,
  secret_access_key_set: false,
};
const configured: OffsiteSettings = {
  configured: true,
  endpoint: "https://s3.example.com",
  bucket_name: "my-backups",
  region: "us-east-1",
  path_style: true,
  access_key_id_set: true,
  secret_access_key_set: true,
};

type Fail = {
  code: ErrorCode;
  status: number;
  args?: Record<string, unknown>;
  retryAfter?: string;
};

type World = {
  settings: OffsiteSettings;
  state: OffsiteState;
  lastOffsiteAt?: string;
  undo?: components["schemas"]["RestoreUndo"];
  // What GET /offsite/status answers besides the instant; changed by a press.
  status?: Partial<OffsiteStatus>;
  statusReads: number;
  takes: number;
  items: Backup[];
  lastBackupAt?: string;
  remoteItems: OffsiteBackup[];
  password: string;
  // The Household's Backup passphrase, as GET /backups/passphrase answers it.
  passphrase: BackupPassphrase;
  passphraseWrites: { passphrase: string; current_password: string }[];
  passphraseClears: { current_password: string }[];
  passphraseAnswer?: Fail;
  saves: SaveBody[];
  saveAnswer?: Fail;
  removes: { current_password: string }[];
  removeAnswer?: Fail;
  tests: number;
  testAnswer?: OffsiteTestResult | Fail;
  listAnswer?: Fail;
  listReads: number;
  inspected: { name: string; passphrase?: string }[];
  inspectAnswer?: (n: number) => Fail | undefined;
  uploads: { keys: string[]; passphrase: string | null; fileName: string | null }[];
  uploadAnswer?: (n: number) => Fail | undefined;
  restores: { handle: string; current_password: string }[];
};

const world = (over: Partial<World> = {}): World => ({
  settings: notSet,
  state: "not_set",
  items: [],
  remoteItems: [],
  statusReads: 0,
  takes: 0,
  password: SECRETS.password,
  passphrase: { set: true, key_generation: 1 },
  passphraseWrites: [],
  passphraseClears: [],
  saves: [],
  removes: [],
  tests: 0,
  listReads: 0,
  inspected: [],
  uploads: [],
  restores: [],
  ...over,
});

const fail = (a: Fail) =>
  HttpResponse.json(envelope(a.code, a.args), {
    status: a.status,
    headers: a.retryAfter ? { "Retry-After": a.retryAfter } : {},
  });

// The parts the client put in a multipart body, in order.
const appended: [string, FormDataEntryValue][] = [];
const recordParts = () => {
  appended.length = 0;
  const append = FormData.prototype.append;
  vi.spyOn(FormData.prototype, "append").mockImplementation(function (
    this: FormData,
    ...args: Parameters<FormData["append"]>
  ) {
    appended.push([args[0], args[1] as FormDataEntryValue]);
    return append.apply(this, args);
  });
};

function use(w: World, me: typeof alice = alice) {
  server.use(
    http.get("/api/backups", () =>
      HttpResponse.json({
        items: w.items,
        ...(w.lastBackupAt && { last_backup_at: w.lastBackupAt }),
        offsite_state: w.state,
        ...(w.undo && { undo: w.undo }),
      }),
    ),
    http.get("/api/offsite/status", () => {
      w.statusReads++;
      return HttpResponse.json({
        running: false,
        pending: false,
        ...(w.lastOffsiteAt && { last_offsite_at: w.lastOffsiteAt }),
        ...w.status,
      });
    }),
    // Take a Backup now: a new manual Backup on this server, and, with off-site
    // set, a press waiting for its run.
    http.post("/api/backups", () => {
      w.takes++;
      const b = local(
        `20261218-0${w.takes}0000`,
        "manual",
        `2026-12-18T0${w.takes}:00:00Z`,
        "server",
      );
      w.items = [b, ...w.items];
      if (w.state !== "not_set") w.status = { ...w.status, pending: true, button: undefined };
      return HttpResponse.json(b, { status: 201 });
    }),
    http.get("/api/offsite", () => HttpResponse.json(w.settings)),
    http.put("/api/offsite", async ({ request }) => {
      const body = (await request.json()) as SaveBody;
      w.saves.push(body);
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      if (!w.passphrase.set) return fail({ code: "BACKUP_PASSPHRASE_NOT_SET", status: 409 });
      if (w.saveAnswer) return fail(w.saveAnswer);
      w.settings = {
        configured: true,
        endpoint: body.endpoint,
        bucket_name: body.bucket_name,
        region: body.region,
        path_style: body.path_style,
        access_key_id_set: w.settings.access_key_id_set || body.access_key_id !== undefined,
        secret_access_key_set:
          w.settings.secret_access_key_set || body.secret_access_key !== undefined,
      };
      w.state = "set";
      return HttpResponse.json(w.settings);
    }),
    http.post("/api/offsite/remove", async ({ request }) => {
      const body = (await request.json()) as { current_password: string };
      w.removes.push(body);
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      if (w.removeAnswer) return fail(w.removeAnswer);
      w.settings = notSet;
      w.state = "not_set";
      return new HttpResponse(null, { status: 204 });
    }),
    http.get("/api/backups/passphrase", () => HttpResponse.json(w.passphrase)),
    http.put("/api/backups/passphrase", async ({ request }) => {
      const body = (await request.json()) as { passphrase: string; current_password: string };
      w.passphraseWrites.push(body);
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      if (w.passphraseAnswer) return fail(w.passphraseAnswer);
      w.passphrase = { set: true, key_generation: w.passphrase.key_generation + 1 };
      return HttpResponse.json(w.passphrase);
    }),
    http.post("/api/backups/passphrase/clear", async ({ request }) => {
      const body = (await request.json()) as { current_password: string };
      w.passphraseClears.push(body);
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      if (w.passphraseAnswer) return fail(w.passphraseAnswer);
      w.passphrase = { set: false, key_generation: w.passphrase.key_generation };
      return new HttpResponse(null, { status: 204 });
    }),
    http.post("/api/offsite/test", () => {
      w.tests++;
      const a = w.testAnswer;
      if (a && "code" in a) return fail(a);
      return HttpResponse.json(a ?? { put: "passed", get: "passed", list: "passed" });
    }),
    http.get("/api/offsite/backups", () => {
      w.listReads++;
      if (w.listAnswer) return fail(w.listAnswer);
      return HttpResponse.json({ items: w.remoteItems });
    }),
    http.post("/api/restore/inspect/offsite", async ({ request }) => {
      const body = (await request.json()) as { name: string; passphrase?: string };
      w.inspected.push(body);
      const a = w.inspectAnswer?.(w.inspected.length);
      return a ? fail(a) : HttpResponse.json(preview);
    }),
    http.post("/api/restore/inspect/upload", () => {
      // The body is read from what the client appended (see `recordParts`): a
      // jsdom FormData cannot be parsed back here.
      const parts = appended.splice(0);
      const file = parts.find(([key]) => key === "file")?.[1];
      const passphrase = parts.find(([key]) => key === "passphrase")?.[1];
      w.uploads.push({
        keys: parts.map(([key]) => key),
        passphrase: typeof passphrase === "string" ? passphrase : null,
        fileName: file instanceof File ? file.name : null,
      });
      const a = w.uploadAnswer?.(w.uploads.length);
      return a ? fail(a) : HttpResponse.json(preview);
    }),
    http.post("/api/restore", async ({ request }) => {
      const body = (await request.json()) as { handle: string; current_password: string };
      w.restores.push(body);
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      return HttpResponse.json({
        pre_restore_backup: local(
          "20261215-100000",
          "pre_restore",
          "2026-12-15T10:00:00Z",
          "server",
        ),
      });
    }),
    ...defaultHandlers({ signedIn: true, me }),
  );
}

const user = () => userEvent.setup();
const main = () => within(screen.getByRole("main"));
const dialogs = () => screen.getAllByRole("dialog");

beforeEach(() => {
  vi.clearAllMocks();
  vi.restoreAllMocks();
  recordParts();
  void i18n.changeLanguage("en-GB");
});

// The whole of what a page can leak to: the query cache (every query's state,
// key and data), the mutation cache, the URL and the document.
function leaks(view: ReturnType<typeof renderApp>, secrets: string[]) {
  const cached = JSON.stringify(
    view.client
      .getQueryCache()
      .getAll()
      .map((q) => ({ key: q.queryKey, state: q.state })),
  );
  const mutations = JSON.stringify(
    view.client
      .getMutationCache()
      .getAll()
      .map((m) => ({ key: m.options.mutationKey, state: m.state })),
  );
  const url = view.getByTestId("location").textContent ?? "";
  const dom =
    document.documentElement.outerHTML +
    [...document.querySelectorAll("input")].map((i) => i.value).join("\n");
  return secrets.filter((s) =>
    [
      cached,
      mutations,
      url,
      dom,
      localStorage.length ? JSON.stringify({ ...localStorage }) : "",
    ].some((haystack) => haystack.includes(s)),
  );
}

async function fillSetup(u: ReturnType<typeof userEvent.setup>, dialog: HTMLElement) {
  const d = within(dialog);
  await u.type(d.getByLabelText(f.endpoint), "https://s3.example.com");
  await u.type(d.getByLabelText(f.bucket), "my-backups");
  await u.type(d.getByLabelText(f.region), "us-east-1");
  await u.click(d.getByRole("checkbox", { name: f.pathStyle }));
  await u.type(d.getByLabelText(f.accessKey), SECRETS.accessKey);
  await u.type(d.getByLabelText(f.secretKey), SECRETS.secretKey);
  await u.type(d.getByLabelText(b.password), SECRETS.password);
}

const openSetup = async (u: ReturnType<typeof userEvent.setup>, label = o.setUp) => {
  await u.click(await screen.findByRole("button", { name: label }));
  return screen.findByRole("dialog");
};

describe("the Settings index", () => {
  it.each([
    ["not_set", "Not set up"],
    ["set", "Set up"],
    ["failing", "Last upload failed"],
    ["needs_attention", "Needs attention"],
  ] as const)(
    "adds an off-site storage row to the Backups group, reading %s",
    async (state, text) => {
      use(world({ state }));
      renderApp("/settings");

      const group = within(
        await screen.findByRole("region", { name: enGB.settings.index.backups.heading }),
      );
      const row = await group.findByRole("link", { name: new RegExp(`^${o.title}`) });
      expect(row).toHaveAttribute("href", "/settings/offsite");
      await waitFor(() => expect(row).toHaveTextContent(`${o.title} ${text}`));
      expect(group.getAllByRole("link")).toHaveLength(2);
    },
  );

  it("leaves the state off when the list cannot be read, with no error", async () => {
    use(world());
    server.use(
      http.get("/api/backups", () => HttpResponse.json(envelope("INTERNAL"), { status: 500 })),
    );
    renderApp("/settings");

    const row = await screen.findByRole("link", { name: new RegExp(`^${o.title}`) });
    await new Promise((r) => setTimeout(r, 50));
    expect(row).toHaveTextContent(new RegExp(`^${o.title}$`));
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("the off-site storage page, not set up", () => {
  it("is a sub-page with a way back, a plain sentence and one way in", async () => {
    use(world());
    renderApp("/settings/offsite");

    expect(await screen.findByRole("heading", { level: 1, name: o.title })).toBeVisible();
    expect(main().getByRole("link", { name: "Settings" })).toHaveAttribute("href", "/settings");
    expect(await main().findByText(o.notSet)).toBeVisible();
    expect(main().getByRole("button", { name: o.setUp })).toHaveClass("w-full");
    expect(main().queryByRole("button", { name: o.test.button })).toBeNull();
    expect(main().queryByRole("button", { name: o.remove })).toBeNull();
  });

  it("says a Backup passphrase is needed first and points to where it is set, with no way in", async () => {
    use(world({ passphrase: { set: false, key_generation: 0 } }));
    renderApp("/settings/offsite");

    expect(await screen.findByText(o.notSet)).toBeVisible();
    expect(await main().findByText(o.needsPassphrase, { exact: false })).toBeVisible();
    expect(main().getByRole("link", { name: o.passphraseLink })).toHaveAttribute(
      "href",
      "/settings/backups",
    );
    expect(main().queryByRole("button", { name: o.setUp })).toBeNull();
  });

  it("uses the domain word everywhere but the one field that needs S3's", async () => {
    use(world());
    const u = user();
    renderApp("/settings/offsite");

    await screen.findByText(o.notSet);
    expect(main().queryByText(/bucket/i)).toBeNull();
    const dialog = await openSetup(u);
    const field = within(dialog).getByLabelText("Bucket name");
    expect(field).toBeVisible();
    // The one muted line saying S3 calls it that.
    expect(within(dialog).getByText(f.bucketHint)).toBeVisible();
    expect(field).toHaveAccessibleDescription(f.bucketHint);
    const copy = [...dialog.querySelectorAll("label, p, h2, button")]
      .map((e) => e.textContent ?? "")
      .filter((text) => /bucket/i.test(text));
    expect(copy).toEqual(["Bucket name", f.bucketHint]);
  });

  it("holds the two keys and the password in password-type inputs, marked as Uruni marks them", async () => {
    use(world());
    const u = user();
    renderApp("/settings/offsite");

    const dialog = within(await openSetup(u));
    // Uruni's marking: the keys are not to be filled; the password is the
    // Member's own. The passphrase is not asked here (it is the Backups page's).
    for (const [label, autocomplete] of [
      [f.accessKey, "off"],
      [f.secretKey, "off"],
    ] as const) {
      const input = dialog.getByLabelText(label, { exact: true });
      expect(input, label).toHaveAttribute("type", "password");
      expect(input, label).toHaveAttribute("autocomplete", autocomplete);
    }
    expect(dialog.getByLabelText(b.password)).toHaveAttribute("type", "password");
    expect(dialog.getByLabelText(b.password)).toHaveAttribute("autocomplete", "current-password");
    // Nothing is a secret that is not typed in this dialog: the address is plain.
    expect(dialog.getByLabelText(f.endpoint)).toHaveAttribute("type", "text");
  });

  it("asks for no passphrase, and points to the Backups page for it", async () => {
    use(world({ settings: configured, state: "set" }));
    const u = user();
    renderApp("/settings/offsite");

    expect(await screen.findByText(o.passphraseWarning)).toBeVisible();
    expect(main().getByRole("link", { name: o.passphraseChange })).toHaveAttribute(
      "href",
      "/settings/backups",
    );
    const dialog = within(await openSetup(u, o.change));
    expect(dialog.queryByLabelText(/passphrase/i)).toBeNull();
  });
});

describe("setting it up", () => {
  it("sends the form, with the password, and raises one toast", async () => {
    const w = world();
    use(w);
    const u = user();
    const view = renderApp("/settings/offsite");

    const dialog = await openSetup(u);
    expect(view.param("offsite")).toBe("setup");
    await fillSetup(u, dialog);
    await u.click(within(dialog).getByRole("button", { name: f.save }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.saves).toEqual([
      {
        endpoint: "https://s3.example.com",
        bucket_name: "my-backups",
        region: "us-east-1",
        path_style: true,
        access_key_id: SECRETS.accessKey,
        secret_access_key: SECRETS.secretKey,
        current_password: SECRETS.password,
      },
    ]);
    expect(toastMock).toHaveBeenCalledTimes(1);
    expect(toastMock.mock.calls[0]![0]).toBe(f.savedFirst);
    expect(view.param("offsite")).toBeNull();
  });

  it("leaves no secret in the query cache, the mutation cache, the URL, a toast, storage or the page after the save", async () => {
    use(world());
    const u = user();
    const view = renderApp("/settings/offsite");

    const dialog = await openSetup(u);
    await fillSetup(u, dialog);
    // While typing, the form holds them (that is what a form is), the URL does not.
    expect(
      Object.values(SECRETS).filter((x) => view.getByTestId("location").textContent!.includes(x)),
    ).toEqual([]);
    await u.click(within(dialog).getByRole("button", { name: f.save }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await screen.findByRole("list", { name: o.settingsList });
    await waitFor(() => expect(view.client.getMutationCache().getAll()).toHaveLength(0));
    expect(leaks(view, Object.values(SECRETS))).toEqual([]);
    expect(JSON.stringify(toastMock.mock.calls)).not.toContain(SECRETS.secretKey);
  });

  it("sends the save even while the browser says it is offline, so no paused request holds the secrets", async () => {
    const w = world();
    use(w);
    const u = user();
    const view = renderApp("/settings/offsite");
    const dialog = await openSetup(u);
    await fillSetup(u, dialog);
    onlineManager.setOnline(false);
    try {
      await u.click(within(dialog).getByRole("button", { name: f.save }));
      await waitFor(() => expect(w.saves).toHaveLength(1));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await waitFor(() => expect(view.client.getMutationCache().getAll()).toHaveLength(0));
    } finally {
      onlineManager.setOnline(true);
    }
  });

  it("keeps no secret in the cache even while the save is still in flight", async () => {
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    use(world());
    server.use(
      http.put("/api/offsite", async () => {
        await gate;
        return HttpResponse.json(configured);
      }),
    );
    const u = user();
    const view = renderApp("/settings/offsite");
    const dialog = await openSetup(u);
    await fillSetup(u, dialog);
    await u.click(within(dialog).getByRole("button", { name: f.save }));
    await within(dialog).findByRole("button", { name: f.saving });

    // Only the URL and the query cache: a mutation in flight holds its own variables.
    const url = view.getByTestId("location").textContent ?? "";
    expect(Object.values(SECRETS).filter((s) => url.includes(s))).toEqual([]);
    expect(
      JSON.stringify(
        view.client
          .getQueryCache()
          .getAll()
          .map((q) => q.state),
      ),
    ).not.toContain(SECRETS.secretKey);
    release();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() => expect(view.client.getMutationCache().getAll()).toHaveLength(0));
  });

  it("starts empty again after a close and a reopen", async () => {
    use(world());
    const u = user();
    renderApp("/settings/offsite");

    const dialog = await openSetup(u);
    await u.type(within(dialog).getByLabelText(f.secretKey), SECRETS.secretKey);
    await u.type(within(dialog).getByLabelText(b.password), SECRETS.password);
    await u.click(within(dialog).getByRole("button", { name: enGB.dialog.close }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    const again = within(await openSetup(u));
    expect(again.getByLabelText(f.secretKey)).toHaveValue("");
    expect(again.getByLabelText(b.password)).toHaveValue("");
  });

  it("checks the form before it sends anything, all at once on submit", async () => {
    const w = world();
    use(w);
    const u = user();
    renderApp("/settings/offsite");

    const dialog = await openSetup(u);
    await u.type(within(dialog).getByLabelText(b.password), SECRETS.password);
    await u.click(within(dialog).getByRole("button", { name: f.save }));

    for (const message of [
      o.errors.endpoint,
      o.errors.bucket,
      o.errors.region,
      o.errors.accessKey,
      o.errors.secretKey,
    ]) {
      expect(within(dialog).getByText(message)).toBeVisible();
    }
    expect(w.saves).toEqual([]);
    expect(within(dialog).getByLabelText(f.endpoint)).toBeInvalid();
  });

  it("shows a wrong password under the field and keeps the dialog and what was typed", async () => {
    const w = world({ password: "something-else" });
    use(w);
    const u = user();
    renderApp("/settings/offsite");

    const dialog = await openSetup(u);
    await fillSetup(u, dialog);
    await u.click(within(dialog).getByRole("button", { name: f.save }));

    const field = within(dialog).getByLabelText(b.password);
    await waitFor(() =>
      expect(field).toHaveAccessibleDescription(enGB.errors.INVALID_CURRENT_PASSWORD),
    );
    expect(within(dialog).getByLabelText(f.endpoint)).toHaveValue("https://s3.example.com");
    expect(toastMock).not.toHaveBeenCalled();
  });

  it("shows the wait when the server is throttling, under the password", async () => {
    use(world({ saveAnswer: { code: "TOO_MANY_ATTEMPTS", status: 429, retryAfter: "30" } }));
    const u = user();
    renderApp("/settings/offsite");

    const dialog = await openSetup(u);
    await fillSetup(u, dialog);
    await u.click(within(dialog).getByRole("button", { name: f.save }));

    await waitFor(() =>
      expect(within(dialog).getByLabelText(b.password)).toHaveAccessibleDescription(
        "Too many attempts. Try again in 30 seconds.",
      ),
    );
  });

  it.each([
    [
      "cannot_connect",
      "Afloat couldn't use your off-site storage: couldn't connect; check the address.",
    ],
    ["use_https", "Afloat couldn't use your off-site storage: the address must use https."],
    [
      "access_denied",
      "Afloat couldn't use your off-site storage: access was refused; check the access key and secret key.",
    ],
    ["other", enGB.errors.BACKUP_OFFSITE_UNREACHABLE],
  ] as const)(
    "answers an unreachable destination (%s) in its own words, above the footer, storing nothing",
    async (reason, words) => {
      const w = world({
        saveAnswer: { code: "BACKUP_OFFSITE_UNREACHABLE", status: 502, args: { reason } },
      });
      use(w);
      const u = user();
      renderApp("/settings/offsite");

      const dialog = await openSetup(u);
      await fillSetup(u, dialog);
      await u.click(within(dialog).getByRole("button", { name: f.save }));

      expect(await within(dialog).findByRole("alert")).toHaveTextContent(words);
      expect(w.settings.configured).toBe(false);
      expect(screen.getByRole("dialog")).toBeVisible();
    },
  );

  it.each([
    [
      "the operator must repair the file when it cannot be read",
      "BACKUP_OFFSITE_SETTINGS_UNREADABLE",
    ],
    ["the server has no room when the file is full", "BACKUP_OFFSITE_SETTINGS_FULL"],
  ] as const)("says %s", async (_, code) => {
    use(world({ saveAnswer: { code, status: 409 } }));
    const u = user();
    renderApp("/settings/offsite");

    const dialog = await openSetup(u);
    await fillSetup(u, dialog);
    await u.click(within(dialog).getByRole("button", { name: f.save }));

    expect(await within(dialog).findByRole("alert")).toHaveTextContent(enGB.errors[code]);
  });

  it("says the storage holds a key number too high when the server refuses for it", async () => {
    use(world({ saveAnswer: { code: "BACKUP_OFFSITE_GENERATION_TOO_HIGH", status: 409 } }));
    const u = user();
    renderApp("/settings/offsite");

    const dialog = await openSetup(u);
    await fillSetup(u, dialog);
    await u.click(within(dialog).getByRole("button", { name: f.save }));

    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      enGB.errors.BACKUP_OFFSITE_GENERATION_TOO_HIGH,
    );
    expect(within(dialog).getByLabelText(f.endpoint)).toHaveValue("https://s3.example.com");
  });

  it("says to set a Backup passphrase first when the server refuses for lack of one", async () => {
    // The page read one as set; the server says otherwise (another Member cleared it).
    const w = world({ passphrase: { set: true, key_generation: 1 } });
    use(w);
    const u = user();
    renderApp("/settings/offsite");

    const dialog = await openSetup(u);
    w.passphrase = { set: false, key_generation: 1 };
    await fillSetup(u, dialog);
    await u.click(within(dialog).getByRole("button", { name: f.save }));

    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      enGB.errors.BACKUP_PASSPHRASE_NOT_SET,
    );
    expect(within(dialog).getByLabelText(f.endpoint)).toHaveValue("https://s3.example.com");
  });

  it("cannot be dismissed while the save runs, and an outside tap is ignored once a password is typed", async () => {
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    use(world());
    server.use(
      http.put("/api/offsite", async () => {
        await gate;
        return HttpResponse.json(configured);
      }),
    );
    const u = user();
    renderApp("/settings/offsite");
    const dialog = await openSetup(u);
    await fillSetup(u, dialog);
    fireEvent.pointerDown(document.body);
    fireEvent.pointerUp(document.body);
    fireEvent.click(document.body);
    expect(screen.getByRole("dialog")).toBeVisible();
    await u.click(within(dialog).getByRole("button", { name: f.save }));
    await within(dialog).findByRole("button", { name: f.saving });

    await u.keyboard("{Escape}");
    await u.click(within(dialog).getByRole("button", { name: enGB.dialog.close }));
    expect(screen.getByRole("dialog")).toBeVisible();

    release();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });
});

describe("changing it", () => {
  const set = () => world({ settings: configured, state: "set", password: SECRETS.password });

  it("lists what is saved with only whether each secret is set", async () => {
    use(set());
    renderApp("/settings/offsite");

    const list = within(await screen.findByRole("list", { name: o.settingsList }));
    const rows = list.getAllByRole("listitem").map((li) => li.textContent);
    expect(rows).toEqual([
      "Storage addresshttps://s3.example.com",
      "Storage namemy-backups",
      "Regionus-east-1",
      "Path-style addressesOn",
      "Access keySet",
      "Secret keySet",
    ]);
  });

  it("starts from the saved settings, secrets blank with a set indicator, and Save off until something changes", async () => {
    use(set());
    const u = user();
    renderApp("/settings/offsite");

    const dialog = within(await openSetup(u, o.change));
    expect(dialog.getByRole("heading", { name: f.changeTitle })).toBeVisible();
    expect(dialog.getByLabelText(f.endpoint)).toHaveValue("https://s3.example.com");
    expect(dialog.getByLabelText(f.bucket)).toHaveValue("my-backups");
    expect(dialog.getByLabelText(f.region)).toHaveValue("us-east-1");
    expect(dialog.getByRole("checkbox", { name: f.pathStyle })).toBeChecked();
    for (const label of [f.accessKey, f.secretKey]) {
      const input = dialog.getByLabelText(label, { exact: true });
      expect(input).toHaveValue("");
      expect(input).toHaveAccessibleDescription(f.keySetHint);
      // As Uruni: a saved secret also says so inside its empty field.
      expect(input).toHaveAttribute("placeholder", f.keptPlaceholder);
    }
    await u.type(dialog.getByLabelText(b.password), SECRETS.password);
    expect(dialog.getByRole("button", { name: f.save })).toBeDisabled();
    await u.type(dialog.getByLabelText(f.region), "x");
    expect(dialog.getByRole("button", { name: f.save })).toBeEnabled();
  });

  it("keeps a blank secret: it is left out of the request, and the toast is the plain one", async () => {
    const w = set();
    use(w);
    const u = user();
    const view = renderApp("/settings/offsite");

    const dialog = within(await openSetup(u, o.change));
    await u.clear(dialog.getByLabelText(f.region));
    await u.type(dialog.getByLabelText(f.region), "ap-southeast-3");
    await u.type(dialog.getByLabelText(b.password), SECRETS.password);
    await u.click(dialog.getByRole("button", { name: f.save }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.saves).toHaveLength(1);
    const sent = w.saves[0]!;
    expect(sent).toEqual({
      endpoint: "https://s3.example.com",
      bucket_name: "my-backups",
      region: "ap-southeast-3",
      path_style: true,
      current_password: SECRETS.password,
    });
    expect(Object.keys(sent)).not.toContain("access_key_id");
    expect(Object.keys(sent)).not.toContain("secret_access_key");
    expect(Object.keys(sent)).not.toContain("passphrase");
    expect(toastMock.mock.calls[0]![0]).toBe(enGB.toast.saved);
    expect(await screen.findByText("ap-southeast-3")).toBeVisible();
    expect(leaks(view, [SECRETS.password])).toEqual([]);
  });
});

describe("removing it", () => {
  const set = () => world({ settings: configured, state: "set" });

  it("says nothing remote is deleted, asks the password, and goes back to not set up", async () => {
    const w = set();
    use(w);
    const u = user();
    const view = renderApp("/settings/offsite");

    await u.click(await screen.findByRole("button", { name: o.remove }));
    const dialog = within(await screen.findByRole("dialog", { name: o.removeForm.title }));
    expect(view.param("offsite")).toBe("remove");
    expect(dialog.getByText(o.removeForm.body)).toBeVisible();
    expect(o.removeForm.body).toContain("nothing already in your off-site storage is deleted");
    // R2: Remove forgets the destination and keys, never the Backup passphrase.
    expect(o.removeForm.body).toContain("Your Backup passphrase stays");
    // A warning: the attention colour (errors and warnings use --attention), as
    // Uruni's, and not an alert, since nothing has gone wrong.
    expect(dialog.getByText(o.removeForm.body)).toHaveClass("text-attention");
    expect(dialog.getByText(o.removeForm.body)).not.toHaveAttribute("role");
    // Not a Delete: no destructive tone.
    expect(dialog.getByRole("button", { name: o.removeForm.submit })).toBeDisabled();
    await u.type(dialog.getByLabelText(b.password), SECRETS.password);
    await u.click(dialog.getByRole("button", { name: o.removeForm.submit }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.removes).toEqual([{ current_password: SECRETS.password }]);
    expect(toastMock).toHaveBeenCalledTimes(1);
    expect(toastMock.mock.calls[0]![0]).toBe(o.removeForm.done);
    expect(await screen.findByText(o.notSet)).toBeVisible();
    expect(main().queryByRole("list", { name: o.settingsList })).toBeNull();
    expect(leaks(view, [SECRETS.password])).toEqual([]);
    // The passphrase is still set, so the way back in is open.
    expect(w.passphrase.set).toBe(true);
    expect(main().getByRole("button", { name: o.setUp })).toBeVisible();
  });

  it("sends the removal even while the browser says it is offline, so no paused request holds the password", async () => {
    const w = set();
    use(w);
    const u = user();
    const view = renderApp("/settings/offsite");
    await u.click(await screen.findByRole("button", { name: o.remove }));
    const dialog = within(await screen.findByRole("dialog", { name: o.removeForm.title }));
    await u.type(dialog.getByLabelText(b.password), SECRETS.password);
    onlineManager.setOnline(false);
    try {
      await u.click(dialog.getByRole("button", { name: o.removeForm.submit }));
      await waitFor(() => expect(w.removes).toHaveLength(1));
      await waitFor(() => expect(view.client.getMutationCache().getAll()).toHaveLength(0));
    } finally {
      onlineManager.setOnline(true);
    }
  });

  it("shows a wrong password under the field and removes nothing", async () => {
    const w = world({ settings: configured, state: "set", password: "other" });
    use(w);
    const u = user();
    renderApp("/settings/offsite");

    await u.click(await screen.findByRole("button", { name: o.remove }));
    const dialog = within(await screen.findByRole("dialog", { name: o.removeForm.title }));
    await u.type(dialog.getByLabelText(b.password), "nope");
    await u.click(dialog.getByRole("button", { name: o.removeForm.submit }));

    await waitFor(() =>
      expect(dialog.getByLabelText(b.password)).toHaveAccessibleDescription(
        enGB.errors.INVALID_CURRENT_PASSWORD,
      ),
    );
    expect(w.settings.configured).toBe(true);
    expect(toastMock).not.toHaveBeenCalled();
  });

  it("says the file must be repaired when it cannot be read", async () => {
    use(
      world({
        settings: configured,
        state: "set",
        removeAnswer: { code: "BACKUP_OFFSITE_SETTINGS_UNREADABLE", status: 409 },
      }),
    );
    const u = user();
    renderApp("/settings/offsite");

    await u.click(await screen.findByRole("button", { name: o.remove }));
    const dialog = within(await screen.findByRole("dialog", { name: o.removeForm.title }));
    await u.type(dialog.getByLabelText(b.password), SECRETS.password);
    await u.click(dialog.getByRole("button", { name: o.removeForm.submit }));

    expect(await dialog.findByRole("alert")).toHaveTextContent(
      enGB.errors.BACKUP_OFFSITE_SETTINGS_UNREADABLE,
    );
  });

  it("drops a link to a removal when nothing is set", async () => {
    use(world());
    const view = renderApp("/settings/offsite?offsite=remove");

    await screen.findByText(o.notSet);
    await waitFor(() => expect(view.param("offsite")).toBeNull());
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

describe("Test connection", () => {
  const set = (over: Partial<World> = {}) => world({ settings: configured, state: "set", ...over });

  it("answers in one sentence under the button when all three work, asking no password", async () => {
    const w = set();
    use(w);
    const u = user();
    renderApp("/settings/offsite");

    const button = await screen.findByRole("button", { name: o.test.button });
    await u.click(button);

    expect(await screen.findByText(o.test.allPassed)).toBeVisible();
    expect(w.tests).toBe(1);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(toastMock).not.toHaveBeenCalled();
    // Under the button, in a live region that was there before the answer.
    const region = screen.getByText(o.test.allPassed).closest('[role="status"]')!;
    expect(button.compareDocumentPosition(region) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it.each([
    [
      { put: "access_denied", get: "passed", list: "passed" },
      [
        "Writing: access was refused; check the access key and secret key.",
        "Reading: worked.",
        "Listing: worked.",
      ],
    ],
    [
      { put: "cannot_connect", get: "cannot_connect", list: "cannot_connect" },
      [
        "Writing: couldn't connect; check the address.",
        "Reading: couldn't connect; check the address.",
        "Listing: couldn't connect; check the address.",
      ],
    ],
    [
      { put: "bucket_missing", get: "wrong_region", list: "clock_skew" },
      [
        "Writing: no storage with that name was found.",
        "Reading: the region doesn't match this storage.",
        "Listing: this server's clock doesn't match the storage provider's; ask whoever runs the server to check it.",
      ],
    ],
    [
      { put: "use_https", get: "address_refused", list: "other" },
      [
        "Writing: the address must use https.",
        "Reading: that address isn't allowed.",
        "Listing: something unexpected went wrong.",
      ],
    ],
    [
      { put: "passed", get: "not_found", list: "passed" },
      ["Writing: worked.", "Reading: the file wasn't found after it was sent.", "Listing: worked."],
    ],
    [
      { put: "passed", get: "bad_passphrase", list: "passed" },
      [
        "Writing: worked.",
        "Reading: the file couldn't be opened with this passphrase.",
        "Listing: worked.",
      ],
    ],
  ] as [OffsiteTestResult, string[]][])(
    "says which check failed, in categories: %j",
    async (result, lines) => {
      use(set({ testAnswer: result }));
      const u = user();
      renderApp("/settings/offsite");

      await u.click(await screen.findByRole("button", { name: o.test.button }));

      await waitFor(() =>
        expect(
          within(screen.getByRole("status"))
            .getAllByText(/:/)
            .map((p) => p.textContent),
        ).toEqual(lines),
      );
      expect(screen.queryByText(o.test.allPassed)).toBeNull();
    },
  );

  it("disables the button while the test runs, so one click is one test", async () => {
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    const w = set();
    use(w);
    server.use(
      http.post("/api/offsite/test", async () => {
        w.tests++;
        await gate;
        return HttpResponse.json({ put: "passed", get: "passed", list: "passed" });
      }),
    );
    const u = user();
    renderApp("/settings/offsite");

    await u.click(await screen.findByRole("button", { name: o.test.button }));
    const busy = await screen.findByRole("button", { name: o.test.testing });
    expect(busy).toBeDisabled();
    fireEvent.click(busy);
    release();
    await screen.findByText(o.test.allPassed);
    expect(w.tests).toBe(1);
  });

  it.each(["BACKUP_OFFSITE_NOT_SET", "BACKUP_OFFSITE_TEST_RUNNING"] as const)(
    "answers a refused test (%s) with an error toast, not a category",
    async (code) => {
      use(set({ testAnswer: { code, status: 409 } }));
      const u = user();
      renderApp("/settings/offsite");

      await u.click(await screen.findByRole("button", { name: o.test.button }));

      await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
      expect(toastMock.error.mock.calls[0]![0]).toBe(enGB.errors[code]);
    },
  );

  it("forgets the last answer once the settings are changed", async () => {
    use(set());
    const u = user();
    renderApp("/settings/offsite");
    await u.click(await screen.findByRole("button", { name: o.test.button }));
    await screen.findByText(o.test.allPassed);

    const dialog = within(await openSetup(u, o.change));
    await u.type(dialog.getByLabelText(f.region), "x");
    await u.type(dialog.getByLabelText(b.password), SECRETS.password);
    await u.click(dialog.getByRole("button", { name: f.save }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByText(o.test.allPassed)).toBeNull();
  });
});

describe("the page's states", () => {
  it("says the settings need attention, and offers nothing that would fail", async () => {
    use(world({ state: "needs_attention" }));
    renderApp("/settings/offsite");

    expect(await screen.findByText(o.needsAttention)).toBeVisible();
    expect(main().queryByRole("button")).toBeNull();
  });

  it("says one plain line when the last upload failed, and the last upload time otherwise", async () => {
    use(
      world({
        settings: configured,
        state: "failing",
        lastOffsiteAt: "2026-12-17T01:30:00Z",
        status: {
          failure: {
            category: "access_denied",
            since: "2026-12-17T02:00:00Z",
            at: "2026-12-17T03:00:00Z",
          },
        },
      }),
    );
    renderApp("/settings/offsite");

    // What failed and when, from the status route: a plain time, never "for N days".
    expect(
      await screen.findByText(
        "The last upload to off-site storage, at 17 December 2026, 10:00, didn't go through: access was refused; check the access key and secret key. Afloat will try again.",
      ),
    ).toBeVisible();
    expect(screen.getByText("Last upload: 17 December 2026, 08:30")).toBeVisible();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("is an ErrorState with Retry when the settings cannot be read", async () => {
    use(world());
    server.use(
      http.get("/api/offsite", () =>
        HttpResponse.json(envelope("NOT_AVAILABLE_IN_DEMO"), { status: 403 }),
      ),
    );
    renderApp("/settings/offsite");

    expect(await screen.findByRole("alert")).toHaveTextContent(enGB.errors.NOT_AVAILABLE_IN_DEMO);
    expect(screen.getByRole("heading", { level: 1, name: o.title })).toBeVisible();
  });
});

const scheduled = local(
  "20261217-010000",
  "scheduled",
  "2026-12-17T01:00:00Z",
  "server_and_offsite",
);
const manual = local("20261216-083000", "manual", "2026-12-16T08:30:00Z", "server");
const preRestore = local("20261215-100000", "pre_restore", "2026-12-15T10:00:00Z", "server");

describe("the Backups list with off-site storage", () => {
  const rows = async () =>
    (await within(await screen.findByRole("list", { name: b.title })).findAllByRole("button")).map(
      (r) => r.textContent,
    );

  it.each([
    ["without an undo offer", false],
    ["with one", true],
  ])("lays its controls out top to bottom, %s", async (_, withUndo) => {
    use(
      world({
        state: "failing",
        items: [manual],
        lastBackupAt: manual.taken_at,
        lastOffsiteAt: "2026-12-17T01:30:00Z",
        ...(withUndo && {
          undo: {
            name: preRestore.name,
            taken_at: preRestore.taken_at,
            restored_at: "2026-12-15T10:00:05Z",
          },
        }),
      }),
    );
    renderApp("/settings/backups");

    const offsite = await screen.findByText("Off-site: 17 December 2026, 08:30");
    const nodes = [
      screen.getByRole("button", { name: b.take }),
      screen.getByRole("status"),
      screen.getByText("Last Backup: 16 December 2026, 15:30"),
      offsite,
      screen.getByText(o.failing),
      ...(withUndo ? [screen.getByRole("button", { name: b.undo })] : []),
      screen.getByRole("list", { name: b.title }),
      screen.getByRole("button", { name: b.restoreFromFile }),
      screen.getByRole("heading", { name: enGB.backupPassphrase.title }),
    ];
    nodes.slice(1).forEach((node, i) => {
      expect(nodes[i]!.compareDocumentPosition(node)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    });
  });

  it("says nothing about off-site while it is not set up", async () => {
    use(world({ items: [manual], lastBackupAt: manual.taken_at }));
    renderApp("/settings/backups");

    expect(await rows()).toEqual([
      "Open Backup details 16 December 2026, 15:30 Manual · On this server",
    ]);
    expect(screen.getByText("Last Backup: 16 December 2026, 15:30")).toBeVisible();
    expect(screen.queryByText(/Off-site/)).toBeNull();
  });

  it("drops the off-site instant once off-site is no longer set up, though it was read before", async () => {
    const w = world({
      items: [manual],
      lastBackupAt: manual.taken_at,
      state: "set",
      settings: configured,
      lastOffsiteAt: "2026-12-17T01:30:00Z",
    });
    use(w);
    renderApp("/settings/backups");
    expect(await screen.findByText("Off-site: 17 December 2026, 08:30")).toBeVisible();

    // Another Member removes it; this page learns so when it reads the list again.
    w.state = "not_set";
    await userEvent.click(screen.getByRole("button", { name: b.take }));
    await waitFor(() => expect(screen.queryByText(/Off-site: /)).toBeNull());
    expect(screen.getByText(/Last Backup: /)).toBeVisible();
  });

  it("labels each Backup where it lives, and adds the off-site instant on a status line of its own", async () => {
    use(
      world({
        state: "set",
        items: [scheduled, manual, preRestore],
        lastBackupAt: scheduled.taken_at,
        lastOffsiteAt: "2026-12-17T01:30:00Z",
        remoteItems: [remote("20261217-010000", "scheduled", scheduled.taken_at)],
      }),
    );
    renderApp("/settings/backups");

    expect(await rows()).toEqual([
      "Open Backup details 17 December 2026, 08:00 Scheduled · On this server and off-site",
      "Open Backup details 16 December 2026, 15:30 Manual · On this server",
      "Open Backup details 15 December 2026, 17:00 Before a Restore · Stays on this server",
    ]);
    // One hidden icon per row says where it lives; the words stay the label.
    const buttons = within(screen.getByRole("list", { name: b.title })).getAllByRole("button");
    expect(buttons.map((r) => r.querySelector("[data-where]")?.getAttribute("data-where"))).toEqual(
      ["server_and_offsite", "server", "server"],
    );
    for (const r of buttons) {
      expect(r.querySelectorAll("svg")).toHaveLength(1);
      expect(r.querySelector("[data-where]")).toHaveAttribute("aria-hidden", "true");
    }
    const last = screen.getByText("Last Backup: 17 December 2026, 08:00");
    const offsite = await screen.findByText("Off-site: 17 December 2026, 08:30");
    expect(offsite).not.toBe(last);
    for (const r of buttons) expect(r).not.toHaveAttribute("aria-label");
  });

  it("claims no off-site copy it has not seen: after a restart the instant is omitted and the rows say only that they are on this server", async () => {
    use(
      world({
        state: "set",
        items: [{ ...scheduled, location: "server" }, manual],
        lastBackupAt: scheduled.taken_at,
        remoteItems: [],
      }),
    );
    renderApp("/settings/backups");

    expect(await rows()).toEqual([
      "Open Backup details 17 December 2026, 08:00 Scheduled · On this server",
      "Open Backup details 16 December 2026, 15:30 Manual · On this server",
    ]);
    expect(screen.getByText("Last Backup: 17 December 2026, 08:00")).toBeVisible();
    expect(screen.queryByText(/Off-site:/)).toBeNull();
    expect(screen.queryByText(/only on this server|not off-site/i)).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("lists the destination's own Backups beside the local ones, once each", async () => {
    use(
      world({
        state: "set",
        items: [scheduled, preRestore],
        lastBackupAt: scheduled.taken_at,
        remoteItems: [
          remote("20261217-010000", "scheduled", scheduled.taken_at),
          remote("20261214-020000", "manual", "2026-12-14T02:00:00Z"),
        ],
      }),
    );
    renderApp("/settings/backups");

    await waitFor(async () =>
      expect(await rows()).toEqual([
        "Open Backup details 17 December 2026, 08:00 Scheduled · On this server and off-site",
        "Open Backup details 15 December 2026, 17:00 Before a Restore · Stays on this server",
        "Open Backup details 14 December 2026, 09:00 Manual · In off-site storage",
      ]),
    );
    const buttons = within(screen.getByRole("list", { name: b.title })).getAllByRole("button");
    expect(buttons[2]!.querySelector("[data-where]")).toHaveAttribute("data-where", "offsite");
  });

  it("asks the destination only while off-site storage is set", async () => {
    const w = world({ state: "not_set", items: [manual] });
    use(w);
    renderApp("/settings/backups");
    await rows();
    expect(w.listReads).toBe(0);
  });

  it("says one plain line when the last upload failed, as the same status", async () => {
    use(
      world({
        state: "failing",
        items: [manual],
        lastBackupAt: manual.taken_at,
        status: {
          failure: {
            category: "access_denied",
            since: "2026-12-17T02:00:00Z",
            at: "2026-12-17T03:00:00Z",
          },
        },
      }),
    );
    renderApp("/settings/backups");

    expect(
      await screen.findByText(
        "The last upload to off-site storage, at 17 December 2026, 10:00, didn't go through: access was refused; check the access key and secret key. Afloat will try again.",
      ),
    ).toBeVisible();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("says a failed press once, in the failure line, and nothing under the button", async () => {
    use(
      world({
        state: "failing",
        items: [manual],
        status: {
          button: { result: "failed", category: "cannot_connect", at: "2026-12-17T03:00:00Z" },
          failure: {
            category: "cannot_connect",
            since: "2026-12-17T03:00:00Z",
            at: "2026-12-17T03:00:00Z",
          },
        },
      }),
    );
    renderApp("/settings/backups");

    expect(await screen.findByText(/^The last upload to off-site storage, at /)).toBeVisible();
    expect(screen.queryByText(/^The Backup didn't reach off-site storage/)).toBeNull();
    expect(screen.getByRole("status")).toBeEmptyDOMElement();
  });

  it("says the general failing line while the status has no failure to name", async () => {
    use(world({ state: "failing", items: [manual], lastBackupAt: manual.taken_at }));
    renderApp("/settings/backups");

    expect(await screen.findByText(o.failing)).toBeVisible();
  });

  it("asks the status route only while off-site storage is set", async () => {
    const w = world({ state: "not_set", items: [manual] });
    use(w);
    renderApp("/settings/backups");

    await screen.findByText(/Manual/);
    expect(w.statusReads).toBe(0);
  });

  it("says Take a Backup now is sending, then what the run found, and relabels the row, reading the status only while it waits", async () => {
    const w = world({ state: "set", items: [manual], lastBackupAt: manual.taken_at });
    use(w);
    const u = user();
    renderApp("/settings/backups");

    await u.click(await screen.findByRole("button", { name: b.take }));
    expect(await screen.findByText(o.press.pending)).toBeVisible();

    // The uploader's run ends: the new Backup is off-site.
    w.items = w.items.map((i) =>
      i.kind === "manual" && i.taken_at.startsWith("2026-12-18")
        ? { ...i, location: "server_and_offsite" }
        : i,
    );
    w.status = { pending: false, button: { result: "uploaded_fresh", at: "2026-12-18T01:00:05Z" } };
    w.lastOffsiteAt = "2026-12-18T01:00:00Z";

    expect(await screen.findByText(o.press.uploaded_fresh, {}, { timeout: 4000 })).toBeVisible();
    await waitFor(() =>
      expect(screen.getByText("18 December 2026, 08:00").closest("button")).toHaveTextContent(
        "Manual · On this server and off-site",
      ),
    );
    expect(screen.queryByText(o.press.pending)).toBeNull();
    expect(screen.getByText(/Off-site: 18 December 2026, 08:00/)).toBeVisible();
    // Polling stops once nothing is pending.
    const reads = w.statusReads;
    await new Promise((resolve) => setTimeout(resolve, 2500));
    expect(w.statusReads).toBe(reads);
  }, 15000);

  it.each([
    ["nothing_new", undefined],
    ["uploaded_existing", undefined],
    ["failed", "wrong_region"],
  ] as const)("words a press answered %s", async (result, category) => {
    use(
      world({
        state: "set",
        items: [manual],
        status: { button: { result, at: "2026-12-18T01:00:05Z", ...(category && { category }) } },
      }),
    );
    renderApp("/settings/backups");

    const words =
      result === "failed"
        ? "The Backup didn't reach off-site storage: the region doesn't match this storage. Afloat will try again."
        : o.press[result];
    expect(await screen.findByText(words)).toBeVisible();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("says the settings need attention, and does not ask the destination", async () => {
    const w = world({ state: "needs_attention", items: [manual] });
    use(w);
    renderApp("/settings/backups");

    expect(await screen.findByText(o.needsAttention)).toBeVisible();
    expect(w.listReads).toBe(0);
  });

  it("keeps the local list and says so, when the destination cannot be read", async () => {
    use(
      world({
        state: "set",
        items: [manual],
        listAnswer: { code: "BACKUP_OFFSITE_UNREACHABLE", status: 502, args: { reason: "failed" } },
      }),
    );
    renderApp("/settings/backups");

    expect(await screen.findByText(b.offsiteListFailed)).toBeVisible();
    expect(await rows()).toEqual([
      "Open Backup details 16 December 2026, 15:30 Manual · On this server",
    ]);
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("words the off-site labels in Indonesian", async () => {
    use(
      world({
        state: "set",
        items: [scheduled],
        lastBackupAt: scheduled.taken_at,
        lastOffsiteAt: "2026-12-17T01:30:00Z",
        remoteItems: [remote("20261214-020000", "manual", "2026-12-14T02:00:00Z")],
      }),
      { ...alice, locale: "id-ID" },
    );
    renderApp("/settings/backups");

    expect(await screen.findByText("Cadangan terakhir: 17 Desember 2026, 08:00")).toBeVisible();
    expect(await screen.findByText("Di luar server: 17 Desember 2026, 08:30")).toBeVisible();
    expect(
      await screen.findByRole("button", {
        name: /^Lihat rincian cadangan 14 Desember 2026, 09:00 .*Di luar server$/,
      }),
    ).toBeVisible();
  });
});

describe("Restore from off-site storage", () => {
  const offsiteWorld = (items: OffsiteBackup[], over: Partial<World> = {}) =>
    world({
      state: "set",
      items: [scheduled],
      lastBackupAt: scheduled.taken_at,
      remoteItems: [remote("20261217-010000", "scheduled", scheduled.taken_at), ...items],
      ...over,
    });
  const openRow = async (u: ReturnType<typeof userEvent.setup>, time: string) => {
    await u.click(
      await screen.findByRole("button", { name: new RegExp(`^Open Backup details ${time}`) }),
    );
    return screen.findByRole("dialog", { name: b.detail.title });
  };
  const old = remote("20261214-020000", "manual", "2026-12-14T02:00:00Z");

  it("offers Restore alone for a Backup only the destination holds, with no passphrase field when the stored one is current", async () => {
    use(offsiteWorld([old]));
    const u = user();
    renderApp("/settings/backups");

    const dialog = within(await openRow(u, "14 December 2026, 09:00"));
    expect(dialog.getByText("In off-site storage")).toBeVisible();
    expect(dialog.queryByRole("button", { name: b.download })).toBeNull();
    expect(dialog.getByRole("button", { name: b.restore })).toBeVisible();
    expect(dialog.queryByLabelText(b.passphrase)).toBeNull();
  });

  it("reads it with the stored passphrase, then previews and restores it on the password", async () => {
    const w = offsiteWorld([old]);
    use(w);
    const u = user();
    const view = renderApp("/settings/backups");

    const row = within(await openRow(u, "14 December 2026, 09:00"));
    await u.click(row.getByRole("button", { name: b.restore }));

    const dialog = within(await screen.findByRole("dialog", { name: b.restoreTitle }));
    // No passphrase was sent: the server tries the stored one.
    expect(w.inspected).toEqual([{ name: old.name }]);
    expect(dialog.getByRole("table", { name: b.restoreCounts })).toBeVisible();
    await u.type(dialog.getByLabelText(b.password), SECRETS.password);
    await u.click(dialog.getByRole("button", { name: b.restore }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.restores).toEqual([{ handle: "handle-1", current_password: SECRETS.password }]);
    expect(toastMock).toHaveBeenCalledTimes(1);
    expect(view.getByTestId("location")).toHaveTextContent(/^\/settings\/backups$/);
  });

  it("tries the stored passphrase first for an earlier generation, with no field until it is refused", async () => {
    const earlier = remote("20261213-020000", "manual", "2026-12-13T02:00:00Z", false);
    const w = offsiteWorld([earlier]);
    use(w);
    const u = user();
    renderApp("/settings/backups");

    const row = within(await openRow(u, "13 December 2026, 09:00"));
    expect(row.queryByLabelText(b.passphrase)).toBeNull();
    await u.click(row.getByRole("button", { name: b.restore }));

    await screen.findByRole("dialog", { name: b.restoreTitle });
    expect(w.inspected).toEqual([{ name: earlier.name }]);
  });

  it("asks once for the passphrase the stored one could not replace, sends it, and keeps it nowhere", async () => {
    const earlier = remote("20261213-020000", "manual", "2026-12-13T02:00:00Z", false);
    const w = offsiteWorld([earlier], {
      inspectAnswer: (n) =>
        n <= 2 ? { code: "BACKUP_PASSPHRASE_REQUIRED", status: 422 } : undefined,
    });
    use(w);
    const u = user();
    const view = renderApp("/settings/backups");

    const row = within(await openRow(u, "13 December 2026, 09:00"));
    await u.click(row.getByRole("button", { name: b.restore }));

    const field = await row.findByLabelText(b.passphrase);
    expect(field).toHaveAttribute("type", "password");
    expect(field).toHaveAttribute("autocomplete", "off");
    // Nothing was typed, so the hint explains and no "that passphrase" error is claimed.
    expect(field).toHaveAccessibleDescription(b.passphraseOlder);
    // Pressed again with the field still empty: the same, and nothing is added.
    await u.click(row.getByRole("button", { name: b.restore }));
    await waitFor(() => expect(w.inspected).toHaveLength(2));
    await waitFor(() => expect(row.getByRole("button", { name: b.restore })).toBeEnabled());
    expect(row.getByLabelText(b.passphrase)).toHaveAccessibleDescription(b.passphraseOlder);
    expect(row.queryByRole("alert")).toBeNull();
    await u.type(field, "the old passphrase one");
    await u.click(row.getByRole("button", { name: b.restore }));

    await screen.findByRole("dialog", { name: b.restoreTitle });
    expect(w.inspected).toEqual([
      { name: earlier.name },
      { name: earlier.name },
      { name: earlier.name, passphrase: "the old passphrase one" },
    ]);
    await waitFor(() => expect(view.client.getMutationCache().getAll()).toHaveLength(0));
    expect(leaks(view, ["the old passphrase one"])).toEqual([]);
  });

  it("says a passphrase that does not open it under the field, and lets it be retyped", async () => {
    const earlier = remote("20261213-020000", "manual", "2026-12-13T02:00:00Z", false);
    const w = offsiteWorld([earlier], {
      inspectAnswer: (n) => {
        if (n === 1) return { code: "BACKUP_PASSPHRASE_REQUIRED", status: 422 };
        return n === 2 ? { code: "BACKUP_WRONG_PASSPHRASE", status: 422 } : undefined;
      },
    });
    use(w);
    const u = user();
    renderApp("/settings/backups");

    const row = within(await openRow(u, "13 December 2026, 09:00"));
    await u.click(row.getByRole("button", { name: b.restore }));
    await u.type(await row.findByLabelText(b.passphrase), "not the right one");
    await u.click(row.getByRole("button", { name: b.restore }));

    await waitFor(() =>
      expect(row.getByLabelText(b.passphrase)).toHaveAccessibleDescription(
        new RegExp(enGB.errors.BACKUP_WRONG_PASSPHRASE),
      ),
    );
    await u.clear(row.getByLabelText(b.passphrase));
    await u.type(row.getByLabelText(b.passphrase), "the right one now");
    await u.click(row.getByRole("button", { name: b.restore }));
    await screen.findByRole("dialog", { name: b.restoreTitle });
    expect(w.inspected.map((i) => i.passphrase)).toEqual([
      undefined,
      "not the right one",
      "the right one now",
    ]);
  });

  it("asks for a passphrase after a refusal even where the stored one looked current", async () => {
    const w = offsiteWorld([old], {
      inspectAnswer: (n) =>
        n === 1 ? { code: "BACKUP_PASSPHRASE_REQUIRED", status: 422 } : undefined,
    });
    use(w);
    const u = user();
    renderApp("/settings/backups");

    const row = within(await openRow(u, "14 December 2026, 09:00"));
    await u.click(row.getByRole("button", { name: b.restore }));

    expect(await row.findByLabelText(b.passphrase)).toBeVisible();
    await u.type(row.getByLabelText(b.passphrase), "an earlier one");
    expect(row.getByLabelText(b.passphrase)).toBeVisible();
    await u.click(row.getByRole("button", { name: b.restore }));
    await screen.findByRole("dialog", { name: b.restoreTitle });
    expect(w.inspected.map((i) => i.passphrase)).toEqual([undefined, "an earlier one"]);
  });

  it.each([
    [
      "BACKUP_OFFSITE_UNREACHABLE",
      502,
      { reason: "bucket_missing" },
      "Afloat couldn't use your off-site storage: no storage with that name was found.",
    ],
    ["BACKUP_OFFSITE_NOT_SET", 409, undefined, enGB.errors.BACKUP_OFFSITE_NOT_SET],
    ["BACKUP_WORK_FACTOR_TOO_HIGH", 422, undefined, enGB.errors.BACKUP_WORK_FACTOR_TOO_HIGH],
  ] as const)("says %s in the row's dialog, which stays open", async (code, status, args, copy) => {
    use(offsiteWorld([old], { inspectAnswer: () => ({ code, status, args }) }));
    const u = user();
    renderApp("/settings/backups");

    const row = within(await openRow(u, "14 December 2026, 09:00"));
    await u.click(row.getByRole("button", { name: b.restore }));

    expect(await row.findByRole("alert")).toHaveTextContent(copy);
    expect(screen.queryByRole("dialog", { name: b.restoreTitle })).toBeNull();
  });

  it("does not drop a link to an off-site row while the destination is still being read", async () => {
    const w = offsiteWorld([old]);
    use(w);
    const g = (() => {
      let release: () => void = () => {};
      const gate = new Promise<void>((r) => (release = r));
      return { gate, release: () => release() };
    })();
    server.use(
      http.get("/api/offsite/backups", async () => {
        await g.gate;
        return HttpResponse.json({ items: w.remoteItems });
      }),
    );
    const view = renderApp(`/settings/backups?backup=${old.name}`);

    await screen.findByRole("list", { name: b.title });
    expect(view.param("backup")).toBe(old.name);
    g.release();
    expect(await screen.findByRole("dialog", { name: b.detail.title })).toBeVisible();
  });
});

describe("Restore from an encrypted file", () => {
  const pick = (file: File) =>
    fireEvent.change(screen.getByTestId("backup-file"), { target: { files: [file] } });
  const age = (fileName = "mine.json.gz.age") => new File([new Uint8Array(10)], fileName);
  const gz = () => new File([new Uint8Array(10)], "mine.json.gz", { type: "application/gzip" });

  it("accepts a .age file as well as a .gz", async () => {
    use(world());
    renderApp("/settings/backups");

    expect((await screen.findByTestId("backup-file")).getAttribute("accept")).toContain(".age");
    expect(screen.getByTestId("backup-file").getAttribute("accept")).toContain(".gz");
  });

  it("asks for the passphrase of a .age file in a form of its own and sends it in the same upload, before the file", async () => {
    const w = world();
    use(w);
    const u = user();
    const view = renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    pick(age());
    const dialog = within(await screen.findByRole("dialog", { name: b.unlockTitle }));
    expect(w.uploads).toEqual([]);
    expect(dialog.getByText(/mine\.json\.gz\.age is encrypted/)).toBeVisible();
    const field = dialog.getByLabelText(b.passphrase);
    expect(field).toHaveAttribute("type", "password");
    expect(field).toHaveAttribute("autocomplete", "off");
    expect(dialog.getByRole("button", { name: b.unlockSubmit })).toBeDisabled();
    await u.type(field, "the file passphrase");
    await u.click(dialog.getByRole("button", { name: b.unlockSubmit }));

    const restore = within(await screen.findByRole("dialog", { name: b.restoreTitle }));
    expect(w.uploads).toEqual([
      {
        keys: ["passphrase", "file"],
        passphrase: "the file passphrase",
        fileName: "mine.json.gz.age",
      },
    ]);
    await u.type(restore.getByLabelText(b.password), SECRETS.password);
    await u.click(restore.getByRole("button", { name: b.restore }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.restores).toHaveLength(1);
    await waitFor(() => expect(view.client.getMutationCache().getAll()).toHaveLength(0));
    expect(leaks(view, ["the file passphrase"])).toEqual([]);
  });

  it("sends a plain file with no passphrase part and asks for none", async () => {
    const w = world();
    use(w);
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    pick(gz());

    await screen.findByRole("dialog", { name: b.restoreTitle });
    expect(w.uploads).toEqual([{ keys: ["file"], passphrase: null, fileName: "mine.json.gz" }]);
    expect(screen.queryByRole("dialog", { name: b.unlockTitle })).toBeNull();
  });

  it("sends the passphrase even while the browser says it is offline, so no paused request holds it", async () => {
    const w = world();
    use(w);
    const u = user();
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });
    pick(age());
    const dialog = within(await screen.findByRole("dialog", { name: b.unlockTitle }));
    await u.type(dialog.getByLabelText(b.passphrase), "typed while offline");
    onlineManager.setOnline(false);
    try {
      await u.click(dialog.getByRole("button", { name: b.unlockSubmit }));
      await waitFor(() => expect(w.uploads).toHaveLength(1));
    } finally {
      onlineManager.setOnline(true);
    }
  });

  it("says that the server could not store the file, in the form", async () => {
    use(world({ uploadAnswer: () => ({ code: "BACKUP_WRITE_FAILED", status: 500 }) }));
    const u = user();
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    pick(age());
    const dialog = within(await screen.findByRole("dialog", { name: b.unlockTitle }));
    await u.type(dialog.getByLabelText(b.passphrase), "right one here");
    await u.click(dialog.getByRole("button", { name: b.unlockSubmit }));

    expect(await dialog.findByRole("alert")).toHaveTextContent(
      enGB.errors.BACKUP_WRITE_FAILED_inspect,
    );
  });

  it("says a wrong passphrase under the field and lets it be retyped", async () => {
    const w = world({
      uploadAnswer: (n) => (n === 1 ? { code: "BACKUP_WRONG_PASSPHRASE", status: 422 } : undefined),
    });
    use(w);
    const u = user();
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    pick(age());
    const dialog = within(await screen.findByRole("dialog", { name: b.unlockTitle }));
    await u.type(dialog.getByLabelText(b.passphrase), "wrong one here");
    await u.click(dialog.getByRole("button", { name: b.unlockSubmit }));

    await waitFor(() =>
      expect(dialog.getByLabelText(b.passphrase)).toHaveAccessibleDescription(
        enGB.errors.BACKUP_WRONG_PASSPHRASE,
      ),
    );
    await u.clear(dialog.getByLabelText(b.passphrase));
    await u.type(dialog.getByLabelText(b.passphrase), "right one here");
    await u.click(dialog.getByRole("button", { name: b.unlockSubmit }));
    await screen.findByRole("dialog", { name: b.restoreTitle });
    expect(w.uploads.map((x) => x.passphrase)).toEqual(["wrong one here", "right one here"]);
  });

  // The form sends no empty passphrase, so the server has no reason to answer
  // this here; if it does, the person is still told.
  it("says in the form that a passphrase is needed, not that the typed one is wrong", async () => {
    use(world({ uploadAnswer: () => ({ code: "BACKUP_PASSPHRASE_REQUIRED", status: 422 }) }));
    const u = user();
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    pick(age());
    const dialog = within(await screen.findByRole("dialog", { name: b.unlockTitle }));
    await u.type(dialog.getByLabelText(b.passphrase), "whatever passphrase");
    await u.click(dialog.getByRole("button", { name: b.unlockSubmit }));

    expect(await dialog.findByRole("alert")).toHaveTextContent(
      "This Backup is encrypted. Enter its passphrase.",
    );
    expect(dialog.getByLabelText(b.passphrase)).not.toHaveAttribute("aria-invalid");
  });

  it("says a file asking too much of the passphrase's protection in the form, above the footer", async () => {
    use(world({ uploadAnswer: () => ({ code: "BACKUP_WORK_FACTOR_TOO_HIGH", status: 422 }) }));
    const u = user();
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    pick(age());
    const dialog = within(await screen.findByRole("dialog", { name: b.unlockTitle }));
    await u.type(dialog.getByLabelText(b.passphrase), "whatever passphrase");
    await u.click(dialog.getByRole("button", { name: b.unlockSubmit }));

    expect(await dialog.findByRole("alert")).toHaveTextContent(
      enGB.errors.BACKUP_WORK_FACTOR_TOO_HIGH,
    );
    expect(enGB.errors.BACKUP_WORK_FACTOR_TOO_HIGH).not.toMatch(/age -d|age\b.*-d/);
    expect(idID.errors.BACKUP_WORK_FACTOR_TOO_HIGH).not.toMatch(/age -d/);
  });

  it("opens the same form when a file under another name turns out to be encrypted", async () => {
    const w = world({
      uploadAnswer: (n) =>
        n === 1 ? { code: "BACKUP_PASSPHRASE_REQUIRED", status: 422 } : undefined,
    });
    use(w);
    const u = user();
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    pick(gz());

    const dialog = within(await screen.findByRole("dialog", { name: b.unlockTitle }));
    expect(toastMock.error).not.toHaveBeenCalled();
    await u.type(dialog.getByLabelText(b.passphrase), "typed after the fact");
    await u.click(dialog.getByRole("button", { name: b.unlockSubmit }));
    await screen.findByRole("dialog", { name: b.restoreTitle });
    expect(w.uploads.map((x) => x.keys)).toEqual([["file"], ["passphrase", "file"]]);
  });

  it("drops a link to the form when there is no file waiting", async () => {
    use(world());
    const view = renderApp("/settings/backups?unlock=file");

    await screen.findByRole("list", { name: b.title }).catch(() => undefined);
    await waitFor(() => expect(view.param("unlock")).toBeNull());
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("goes back to the passphrase form with back from the Restore, empty", async () => {
    use(world());
    const u = user();
    const view = renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    pick(age());
    const dialog = within(await screen.findByRole("dialog", { name: b.unlockTitle }));
    await u.type(dialog.getByLabelText(b.passphrase), "first passphrase");
    await u.click(dialog.getByRole("button", { name: b.unlockSubmit }));
    await screen.findByRole("dialog", { name: b.restoreTitle });
    act(() => view.navigate(-1));

    const again = within(await screen.findByRole("dialog", { name: b.unlockTitle }));
    expect(again.getByLabelText(b.passphrase)).toHaveValue("");
    expect(dialogs()).toHaveLength(1);
  });
});

describe("every code these routes answer has copy", () => {
  // The codes the contract lists for /offsite, /offsite/remove, /offsite/test,
  // /offsite/backups, /restore/inspect/offsite and the .age upload, and the
  // three /backups/passphrase routes.
  const codes: ErrorCode[] = [
    "VALIDATION",
    "INVALID_JSON_BODY",
    "INVALID_CURRENT_PASSWORD",
    "TOO_MANY_ATTEMPTS",
    "UNAUTHORIZED",
    "NOT_FOUND",
    "NOT_AVAILABLE_IN_DEMO",
    "BACKUP_TOO_LARGE",
    "BACKUP_UNREADABLE",
    "BACKUP_FORMAT_TOO_NEW",
    "BACKUP_WRONG_HOUSEHOLD",
    "BACKUP_TOTALS_MISMATCH",
    "BACKUP_UNKNOWN_MEMBER",
    "BACKUP_RESTORER_NOT_MEMBER",
    "BACKUP_PASSPHRASE_REQUIRED",
    "BACKUP_WRONG_PASSPHRASE",
    "BACKUP_WORK_FACTOR_TOO_HIGH",
    "BACKUP_OFFSITE_UNREACHABLE",
    "BACKUP_OFFSITE_NOT_SET",
    "BACKUP_OFFSITE_SETTINGS_UNREADABLE",
    "BACKUP_OFFSITE_SETTINGS_FULL",
    "BACKUP_OFFSITE_TEST_RUNNING",
    "BACKUP_OFFSITE_GENERATION_TOO_HIGH",
    "BACKUP_PASSPHRASE_NOT_SET",
    "BACKUP_PASSPHRASE_USED_BY_OFFSITE",
    "BACKUP_PASSPHRASE_USED_BY_MAIL",
    "INTERNAL",
  ];
  // Uruni's ten, each worded once in offsite.category and used by the error,
  // the test lines, the failure line and the press line.
  const categories: OffsiteCategory[] = [
    "cannot_connect",
    "address_refused",
    "use_https",
    "access_denied",
    "bucket_missing",
    "wrong_region",
    "clock_skew",
    "not_found",
    "bad_passphrase",
    "other",
  ];

  it.each([
    ["en-GB", enGB],
    ["id-ID", idID],
  ])("%s words each code and each unreachable category", (_locale, catalogue) => {
    const errors = catalogue.errors as Record<string, unknown>;
    for (const code of codes) {
      const worded = Object.keys(errors).some((k) => k.replace(/_(one|other|soon)$/, "") === code);
      expect(worded, code).toBe(true);
    }
    expect(typeof errors.BACKUP_OFFSITE_UNREACHABLE_reason).toBe("string");
    const words = catalogue.offsite.category as Record<string, unknown>;
    expect(Object.keys(words).sort()).toEqual([...categories].sort());
    for (const c of categories) expect(typeof words[c], c).toBe("string");
  });

  it("names no provider in any copy, and no engineer's command", () => {
    for (const catalogue of [enGB, idID]) {
      const text = JSON.stringify([catalogue.offsite, catalogue.errors]);
      expect(text).not.toMatch(/age -d|AWS|Amazon/);
    }
  });

  it("keeps the bucket word to the one field's label and its muted line, and one id-ID refusal", () => {
    for (const [catalogue, word, also] of [
      [enGB, /bucket/i, []],
      // Ruled with this word on 28 Dec 2026 (#432).
      [idID, /bucket/i, ["errors.BACKUP_OFFSITE_GENERATION_TOO_HIGH"]],
    ] as const) {
      const offending: string[] = [];
      const walk = (value: unknown, path: string) => {
        if (typeof value === "string") {
          if (word.test(value)) offending.push(path);
        } else if (value && typeof value === "object") {
          for (const [k, v] of Object.entries(value)) walk(v, `${path}.${k}`);
        }
      };
      walk(catalogue.offsite, "offsite");
      walk(catalogue.errors, "errors");
      walk(catalogue.backups, "backups");
      walk(catalogue.fieldNames, "fieldNames");
      expect(offending.sort()).toEqual(
        [
          "offsite.errors.bucket",
          "offsite.form.bucket",
          "offsite.form.bucketHint",
          "fieldNames.bucket_name",
          ...also,
        ].sort(),
      );
    }
  });

  it("carries the same off-site keys in both locales", () => {
    const keys = (obj: object, prefix = ""): string[] =>
      Object.entries(obj).flatMap(([k, v]) =>
        v !== null && typeof v === "object" ? keys(v, `${prefix}${k}.`) : [`${prefix}${k}`],
      );
    expect(keys(idID.offsite).sort()).toEqual(keys(enGB.offsite).sort());
    expect(keys(idID.backupPassphrase).sort()).toEqual(keys(enGB.backupPassphrase).sort());
    expect(keys(idID.settings.index.offsite).sort()).toEqual(
      keys(enGB.settings.index.offsite).sort(),
    );
  });
});

describe("a lost answer on the off-site settings (#425, #435)", () => {
  afterEach(() => vi.useRealTimers());

  const hows: How[] = ["dropped", "proxy", "limit"];

  it.each(hows)("says a save is not known after %s, and reads the settings again", async (how) => {
    const w = world();
    use(w);
    server.use(lostRoute("put", "/api/offsite", how));
    const u = user();
    renderApp("/settings/offsite");

    const dialog = await openSetup(u);
    await fillSetup(u, dialog);
    w.settings = configured;
    w.state = "set";
    await press(within(dialog).getByRole("button", { name: f.save }), how, 120_000);

    expect(await within(dialog).findByText(unsure["en-GB"])).toBeVisible();
    expect(screen.queryByText(enGB.errors.NETWORK)).toBeNull();
    expect(await screen.findByText(configured.bucket_name!)).toBeInTheDocument();
    expect(within(dialog).getByText(unsure["en-GB"])).toBeVisible();
    expect(toastMock).not.toHaveBeenCalled();
  });

  it.each(hows)(
    "says a removal is not known after %s, and reads the settings again",
    async (how) => {
      const w = world({ settings: configured, state: "set" });
      use(w);
      server.use(lostRoute("post", "/api/offsite/remove", how));
      const u = user();
      renderApp("/settings/offsite");

      await u.click(await screen.findByRole("button", { name: o.remove }));
      const dialog = within(await screen.findByRole("dialog", { name: o.removeForm.title }));
      await u.type(dialog.getByLabelText(b.password), SECRETS.password);
      w.settings = notSet;
      w.state = "not_set";
      await press(dialog.getByRole("button", { name: o.removeForm.submit }), how, 120_000);

      expect(await dialog.findByText(unsure["en-GB"])).toBeVisible();
      expect(await screen.findByText(o.notSet)).toBeInTheDocument();
      expect(dialog.getByText(unsure["en-GB"])).toBeVisible();
      expect(toastMock).not.toHaveBeenCalled();
    },
  );

  it("leaves a connection test with the plain connection message at its limit", async () => {
    use(world({ settings: configured, state: "set" }));
    server.use(lostRoute("post", "/api/offsite/test", "limit"));
    renderApp("/settings/offsite");

    await press(await screen.findByRole("button", { name: o.test.button }), "limit", 120_000);

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(enGB.errors.NETWORK);
  });
});
