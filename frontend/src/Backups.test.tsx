import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { toast } from "sonner";
import type { components } from "@/api/schema.gen";
import { alice, defaultHandlers, envelope, server, type State } from "@/test/server";
import { renderApp } from "@/test/render";
import { lostRoute, press, unsureTake, type How } from "@/test/lost";
import { backupFileMaxBytes } from "@/lib/backups";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";
import { i18n } from "@/i18n";

vi.mock("sonner", async () => (await import("@/test/sonnerMock")).sonnerMock());

type Backup = components["schemas"]["Backup"];
type Preview = components["schemas"]["RestorePreview"];
type ErrorCode = components["schemas"]["ErrorCode"];

const toastMock = vi.mocked(toast);
const b = enGB.backups;
const hid = "0192f0a0-0000-7000-8000-000000000001";
const name = (stamp: string, kind: string) =>
  `afloat-${hid}-${stamp}-${kind}-fv1-3f2a9c01d4be.json.gz`;

const backup = (stamp: string, kind: Backup["kind"], iso: string): Backup => ({
  name: name(stamp, kind.replace("_", "-")),
  kind,
  taken_at: iso,
  format_version: 1,
  size_bytes: 2048,
  location: "server",
});

// Newest first, as the server lists them. Alice's zone is Asia/Jakarta, +7.
const scheduled = backup("20261217-010000", "scheduled", "2026-12-17T01:00:00Z");
const manual = backup("20261216-083000", "manual", "2026-12-16T08:30:00Z");
const preRestore = backup("20261215-100000", "pre_restore", "2026-12-15T10:00:00Z");

const count = (leave: number, come_back: number, changed = 0) => ({ leave, come_back, changed });
const preview: Preview = {
  handle: "handle-1",
  expires_at: "2026-12-17T01:15:00Z",
  taken_at: "2026-12-16T08:30:00.123Z",
  rows: {
    pockets: count(0, 1),
    categories: count(2, 0, 1),
    budgets: count(0, 0),
    expenses: count(14, 3, 2),
  },
};

// A fake Backups backend: what each route answers, and what it was sent.
type World = {
  items: Backup[];
  lastBackupAt?: string;
  takeAnswer: { status: 200 | 201; backup: Backup } | { code: ErrorCode; status: number };
  inspect?: { code: ErrorCode; status: number };
  restoreAnswer?: { code: ErrorCode; status: number; retryAfter?: string };
  downloadAnswer?: { code: ErrorCode; status: number; retryAfter?: string };
  password: string;
  downloads: { name: string; current_password: string }[];
  inspected: string[];
  uploads: number;
  restores: { handle: string; current_password: string }[];
  undo?: components["schemas"]["RestoreUndo"];
  undoAnswer?: { code: ErrorCode; status: number; retryAfter?: string };
  undos: { name: string; current_password: string }[];
  takes: number;
  reads: number;
};

const world = (over: Partial<World> = {}): World => ({
  items: [scheduled, manual, preRestore],
  lastBackupAt: scheduled.taken_at,
  takeAnswer: { status: 201, backup: scheduled },
  password: "correct-horse",
  downloads: [],
  inspected: [],
  uploads: 0,
  restores: [],
  undos: [],
  takes: 0,
  reads: 0,
  ...over,
});

function use(w: World, extra: Partial<State> = {}) {
  const fail = (a: { code: ErrorCode; status: number; retryAfter?: string }) =>
    HttpResponse.json(envelope(a.code), {
      status: a.status,
      headers: a.retryAfter ? { "Retry-After": a.retryAfter } : {},
    });
  server.use(
    http.get("/api/backups", () => {
      w.reads++;
      return HttpResponse.json({
        items: w.items,
        ...(w.lastBackupAt && { last_backup_at: w.lastBackupAt }),
        offsite_state: "not_set",
        ...(w.undo && { undo: w.undo }),
      });
    }),
    http.post("/api/backups", () => {
      w.takes++;
      const a = w.takeAnswer;
      if ("code" in a) return fail(a);
      return HttpResponse.json(a.backup, { status: a.status });
    }),
    http.post("/api/backups/download", async ({ request }) => {
      const body = (await request.json()) as { name: string; current_password: string };
      w.downloads.push(body);
      if (w.downloadAnswer) return fail(w.downloadAnswer);
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      return new HttpResponse(new Uint8Array([31, 139, 8]), {
        headers: { "Content-Type": "application/gzip" },
      });
    }),
    http.post("/api/restore/inspect/stored", async ({ request }) => {
      w.inspected.push(((await request.json()) as { name: string }).name);
      return w.inspect ? fail(w.inspect) : HttpResponse.json(preview);
    }),
    http.post("/api/restore/inspect/upload", () => {
      w.uploads++;
      return w.inspect ? fail(w.inspect) : HttpResponse.json(preview);
    }),
    http.post("/api/restore", async ({ request }) => {
      const body = (await request.json()) as { handle: string; current_password: string };
      w.restores.push(body);
      if (w.restoreAnswer) return fail(w.restoreAnswer);
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      return HttpResponse.json({ pre_restore_backup: preRestore });
    }),
    http.post("/api/restore/undo", async ({ request }) => {
      const body = (await request.json()) as { name: string; current_password: string };
      w.undos.push(body);
      if (w.undoAnswer) return fail(w.undoAnswer);
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      return HttpResponse.json({ pre_restore_backup: preRestore });
    }),
    ...defaultHandlers({ signedIn: true, me: alice, ...extra }),
  );
}

const main = () => within(screen.getByRole("main"));
const expectInOrder = (nodes: HTMLElement[]) =>
  nodes.slice(1).forEach((node, i) => {
    expect(nodes[i]!.compareDocumentPosition(node)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  });
const rowFor = (time: string) =>
  screen.findByRole("button", { name: new RegExp(`^Open Backup details ${time}`) });

beforeEach(() => {
  vi.clearAllMocks();
  void i18n.changeLanguage("en-GB");
  URL.createObjectURL = vi.fn(() => "blob:fake");
  URL.revokeObjectURL = vi.fn();
});

describe("the Backups page", () => {
  it("is a sub-page of the index, titled Backups, with a way back and a muted sentence", async () => {
    use(world());
    renderApp("/settings/backups");

    expect(await screen.findByRole("heading", { level: 1, name: b.title })).toBeVisible();
    expect(main().getByRole("link", { name: "Settings" })).toHaveAttribute("href", "/settings");
    expect(main().getByText(b.body)).toBeVisible();
  });

  it("says nothing yet, without a status line, for a Household with no Backup", async () => {
    use(world({ items: [], lastBackupAt: undefined }));
    renderApp("/settings/backups");

    expect(await screen.findByText(b.empty)).toBeVisible();
    expect(screen.queryByText(/Last Backup/)).toBeNull();
    expect(screen.getByRole("button", { name: b.take })).toBeEnabled();
  });

  it("lists the Backups newest first with date, kind and where each lives, in the Member's zone", async () => {
    use(world());
    renderApp("/settings/backups");

    const rows = await within(await screen.findByRole("list", { name: b.title })).findAllByRole(
      "button",
    );
    expect(rows.map((r) => r.textContent)).toEqual([
      // 01:00 UTC is 08:00 in Jakarta.
      "Open Backup details 17 December 2026, 08:00 Scheduled · On this server",
      "Open Backup details 16 December 2026, 15:30 Manual · On this server",
      // A pre-restore Backup says it stays here.
      "Open Backup details 15 December 2026, 17:00 Before a Restore · Stays on this server",
    ]);
    // No chevron: a row that opens a dialog does not carry one. Its one icon
    // is where the Backup lives, hidden from the accessible name.
    expect(rows[0]!.querySelectorAll("svg")).toHaveLength(1);
    expect(rows[0]!.querySelector("[data-where='server'] svg")).not.toBeNull();
  });

  it("shows the status line as one plain line, never an alert", async () => {
    use(world());
    renderApp("/settings/backups");

    expect(await screen.findByText("Last Backup: 17 December 2026, 08:00")).toBeVisible();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("names each row by the verb and its own text, with no aria-label", async () => {
    use(world());
    renderApp("/settings/backups");

    const list = await screen.findByRole("list", { name: b.title });
    for (const row of within(list).getAllByRole("button")) {
      expect(row).not.toHaveAttribute("aria-label");
    }
    expect(
      within(list).getByRole("button", {
        name: "Open Backup details 16 December 2026, 15:30 Manual · On this server",
      }),
    ).toBeVisible();
  });

  it.each([
    ["without an undo offer", undefined],
    ["with one", { name: preRestore.name, taken_at: preRestore.taken_at }],
  ])("lays its controls out top to bottom, %s", async (_, offer) => {
    use(world({ undo: offer && { ...offer, restored_at: "2026-12-15T10:00:05Z" } }));
    renderApp("/settings/backups");

    const list = await screen.findByRole("list", { name: b.title });
    expectInOrder([
      screen.getByRole("button", { name: b.take }),
      screen.getByText("Last Backup: 17 December 2026, 08:00"),
      ...(offer ? [screen.getByRole("button", { name: b.undo })] : []),
      list,
      screen.getByRole("button", { name: b.restoreFromFile }),
      screen.getByRole("heading", { name: enGB.backupPassphrase.title }),
    ]);
  });

  it("words the page in Indonesian", async () => {
    use(world(), { me: { ...alice, locale: "id-ID" } });
    renderApp("/settings/backups");

    expect(
      await screen.findByRole("heading", { level: 1, name: idID.backups.title }),
    ).toBeVisible();
    expect(await screen.findByText("Cadangan terakhir: 17 Desember 2026, 08:00")).toBeVisible();
    expect(screen.getByRole("button", { name: "Cadangkan sekarang" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Pulihkan dari berkas" })).toBeVisible();
  });
});

describe("the Settings index row", () => {
  it("adds a Backups group whose first row counts the Backups (off-site storage is the second, #329)", async () => {
    use(world());
    renderApp("/settings");

    const group = within(
      await screen.findByRole("region", { name: enGB.settings.index.backups.heading }),
    );
    expect(group.getByText(enGB.settings.index.backups.body)).toBeVisible();
    const row = group.getByRole("link", { name: /^Backups/ });
    await waitFor(() => expect(row).toHaveTextContent("Backups 3 Backups"));
    expect(row).toHaveAttribute("href", "/settings/backups");
  });

  it("leaves the count off when the list cannot be read, with no error on the index", async () => {
    use(world());
    server.use(
      http.get("/api/backups", () => HttpResponse.json(envelope("INTERNAL"), { status: 500 })),
    );
    renderApp("/settings");

    const link = await screen.findByRole("link", { name: /^Backups/ });
    await new Promise((r) => setTimeout(r, 50));
    expect(link).toHaveTextContent(/^Backups$/);
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("a list that cannot be read", () => {
  it("is the section's ErrorState with Retry, and the page's title and way back stay", async () => {
    use(world());
    server.use(
      http.get("/api/backups", () => HttpResponse.json(envelope("INTERNAL"), { status: 500 })),
    );
    renderApp("/settings/backups");

    expect(await screen.findByRole("alert")).toHaveTextContent(enGB.errors.INTERNAL);
    expect(screen.getByRole("heading", { level: 1, name: b.title })).toBeVisible();
    expect(main().getByRole("link", { name: "Settings" })).toBeVisible();
    expect(screen.queryByText(b.empty)).toBeNull();
  });

  it("says it cannot reach Afloat when offline, and never reads as no Backups", async () => {
    use(world());
    server.use(http.get("/api/backups", () => HttpResponse.error()));
    renderApp("/settings/backups");

    expect(await screen.findByRole("alert")).toHaveTextContent(enGB.errors.NETWORK);
    expect(screen.queryByText(b.empty)).toBeNull();
    expect(screen.queryByRole("button", { name: b.take })).toBeNull();
  });
});

describe("Take a Backup now", () => {
  it("writes a new one: one toast, and the list is read again", async () => {
    const w = world();
    use(w);
    const user = userEvent.setup();
    renderApp("/settings/backups");

    await user.click(await screen.findByRole("button", { name: b.take }));

    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(toastMock.mock.calls[0]![0]).toBe(b.taken);
    expect(w.takes).toBe(1);
    await waitFor(() => expect(w.reads).toBe(2));
  });

  it("says nothing is new when the Household is unchanged", async () => {
    const w = world({ takeAnswer: { status: 200, backup: scheduled } });
    use(w);
    const user = userEvent.setup();
    renderApp("/settings/backups");

    await user.click(await screen.findByRole("button", { name: b.take }));

    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(toastMock.mock.calls[0]![0]).toBe(b.nothingNew);
  });

  it.each([
    ["BACKUP_TOO_LARGE", 422],
    ["BACKUP_WRITE_FAILED", 500],
  ] as const)("answers %s with its own copy in an error toast", async (code, status) => {
    use(world({ takeAnswer: { code, status } }));
    const user = userEvent.setup();
    renderApp("/settings/backups");

    await user.click(await screen.findByRole("button", { name: b.take }));

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(enGB.errors[code]);
  });

  it("sits full width at the top, above the list", async () => {
    use(world());
    renderApp("/settings/backups");

    const list = await screen.findByRole("list", { name: b.title });
    const take = screen.getByRole("button", { name: b.take });
    expect(take).toHaveClass("w-full");
    expectInOrder([take, list]);
  });
});

describe("a Backup's dialog", () => {
  it("opens from its row with kind, time and where it lives, then Download and Restore", async () => {
    use(world());
    const user = userEvent.setup();
    renderApp("/settings/backups");

    await user.click(await rowFor("16 December 2026, 15:30"));

    const dialog = await screen.findByRole("dialog", { name: b.detail.title });
    expect(within(dialog).getByText("Manual")).toBeVisible();
    expect(within(dialog).getByText("16 December 2026, 15:30")).toBeVisible();
    expect(within(dialog).getByText("On this server")).toBeVisible();
    const buttons = within(dialog)
      .getAllByRole("button")
      .map((x) => x.textContent);
    expect(buttons).toEqual([b.download, b.restore, ""]);
  });

  it.each([
    ["en-GB", ["Taken16 December 2026, 15:30", "KindManual", "KeptOn this server"]],
    ["id-ID", ["Dibuat16 Desember 2026, 15:30", "JenisManual", "DisimpanDi server ini"]],
  ] as const)("lists date, kind and where, in that order, in %s", async (locale, rows) => {
    use(world(), { me: { ...alice, locale } });
    const user = userEvent.setup();
    renderApp("/settings/backups");

    const words = locale === "en-GB" ? enGB.backups : idID.backups;
    await user.click(
      await screen.findByRole("button", { name: /16 (December|Desember) 2026, 15:30/ }),
    );

    const dialog = await screen.findByRole("dialog", { name: words.detail.title });
    expect(
      within(dialog)
        .getAllByRole("listitem")
        .map((li) => li.textContent),
    ).toEqual(rows);
    expect(within(dialog).queryByText(/Lokasi/)).toBeNull();
  });

  it("puts a decorative icon on Restore and none on Download", async () => {
    use(world());
    const user = userEvent.setup();
    renderApp("/settings/backups");

    await user.click(await rowFor("16 December 2026, 15:30"));
    const dialog = await screen.findByRole("dialog", { name: b.detail.title });

    const restore = within(dialog).getByRole("button", { name: b.restore });
    const icon = restore.querySelector("svg")!;
    expect(icon).toHaveAttribute("aria-hidden", "true");
    expect(restore.firstElementChild).toBe(icon);
    expect(
      within(dialog).getByRole("button", { name: b.download }).querySelector("svg"),
    ).toBeNull();
  });

  it("says a pre-restore Backup stays on this server", async () => {
    use(world());
    const user = userEvent.setup();
    renderApp("/settings/backups");

    await user.click(await rowFor("15 December 2026, 17:00"));

    const dialog = await screen.findByRole("dialog", { name: b.detail.title });
    expect(within(dialog).getByText("Before a Restore")).toBeVisible();
    expect(within(dialog).getByText("Stays on this server")).toBeVisible();
  });

  it("drops a link to a Backup that is no longer there", async () => {
    use(world());
    const view = renderApp(`/settings/backups?backup=${name("20200101-000000", "manual")}`);

    await screen.findByRole("list", { name: b.title });
    await waitFor(() => expect(view.param("backup")).toBeNull());
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

describe("Download", () => {
  async function openDownload(user: ReturnType<typeof userEvent.setup>) {
    await user.click(await rowFor("16 December 2026, 15:30"));
    const dialog = await screen.findByRole("dialog", { name: b.detail.title });
    await user.click(within(dialog).getByRole("button", { name: b.download }));
    return screen.findByRole("dialog", { name: b.downloadTitle });
  }

  it("asks for the password, posts the name, saves the answer as a file and raises one toast", async () => {
    const w = world();
    use(w);
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    const user = userEvent.setup();
    renderApp("/settings/backups");

    const dialog = await openDownload(user);
    await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
    await user.click(within(dialog).getByRole("button", { name: b.download }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.downloads).toEqual([{ name: manual.name, current_password: "correct-horse" }]);
    expect(click).toHaveBeenCalledTimes(1);
    expect(toastMock).toHaveBeenCalledTimes(1);
    expect(toastMock.mock.calls[0]![0]).toBe(`Downloaded ${manual.name}.`);
    click.mockRestore();
  });

  it("shows a wrong password under the field and keeps the dialog", async () => {
    use(world());
    const user = userEvent.setup();
    renderApp("/settings/backups");

    const dialog = await openDownload(user);
    await user.type(within(dialog).getByLabelText(b.password), "nope");
    await user.click(within(dialog).getByRole("button", { name: b.download }));

    const field = within(dialog).getByLabelText(b.password);
    await waitFor(() =>
      expect(field).toHaveAccessibleDescription(enGB.errors.INVALID_CURRENT_PASSWORD),
    );
    expect(toastMock).not.toHaveBeenCalled();
  });

  it("shows the wait when the server is throttling, under the field", async () => {
    use(world({ downloadAnswer: { code: "TOO_MANY_ATTEMPTS", status: 429, retryAfter: "30" } }));
    const user = userEvent.setup();
    renderApp("/settings/backups");

    const dialog = await openDownload(user);
    await user.type(within(dialog).getByLabelText(b.password), "x");
    await user.click(within(dialog).getByRole("button", { name: b.download }));

    const field = within(dialog).getByLabelText(b.password);
    await waitFor(() =>
      expect(field).toHaveAccessibleDescription("Too many attempts. Try again in 30 seconds."),
    );
  });

  it("goes back to the row's dialog with back", async () => {
    use(world());
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");

    await openDownload(user);
    act(() => view.navigate(-1));

    expect(await screen.findByRole("dialog", { name: b.detail.title })).toBeVisible();
    expect(screen.queryByRole("dialog", { name: b.downloadTitle })).toBeNull();
  });
});

const refusals = [
  "BACKUP_UNREADABLE",
  "BACKUP_FORMAT_TOO_NEW",
  "BACKUP_WRONG_HOUSEHOLD",
  "BACKUP_TOTALS_MISMATCH",
  "BACKUP_TOO_LARGE",
  "BACKUP_UNKNOWN_MEMBER",
  "BACKUP_RESTORER_NOT_MEMBER",
  "BACKUP_ID_CLASH",
  "BACKUP_RETRY",
  "BACKUP_WRITE_FAILED",
  "BACKUP_HANDLE_GONE",
  "BACKUP_PASSPHRASE_REQUIRED",
  "BACKUP_WRONG_PASSPHRASE",
  "BACKUP_WORK_FACTOR_TOO_HIGH",
] as const satisfies ErrorCode[];

// What an inspect says: the one refusal worded apart is a write the server failed,
// since no Backup was being made (#418).
const inspectCopy = (code: (typeof refusals)[number]) =>
  code === "BACKUP_WRITE_FAILED" ? enGB.errors.BACKUP_WRITE_FAILED_inspect : enGB.errors[code];

async function openRestore(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await rowFor("16 December 2026, 15:30"));
  const dialog = await screen.findByRole("dialog", { name: b.detail.title });
  await user.click(within(dialog).getByRole("button", { name: b.restore }));
  return screen.findByRole("dialog", { name: b.restoreTitle });
}

describe("Restore from a row", () => {
  it("inspects it, shows what leaves and comes back for each kind, then asks for the password", async () => {
    const w = world();
    use(w);
    const user = userEvent.setup();
    renderApp("/settings/backups");

    const dialog = await openRestore(user);

    expect(w.inspected).toEqual([manual.name]);
    expect(
      within(dialog).getByText(
        b.restoreBody
          .replace("{{household}}", alice.household.household_display_name)
          .replace("{{time}}", "16 December 2026, 15:30"),
      ),
    ).toBeVisible();
    expect(b.restoreBody).toContain("{{household}}");
    expect(idID.backups.restoreBody).toContain("{{household}}");
    // It replaces the row's dialog, never stacks on it.
    expect(screen.getAllByRole("dialog", { hidden: true })).toEqual([dialog]);
    const table = within(dialog).getByRole("table", { name: b.restoreCounts });
    expect(
      within(table)
        .getAllByRole("columnheader")
        .map((th) => th.textContent),
    ).toEqual([b.countLeave, b.countComeBack, b.countChanged]);
    const rows = within(table)
      .getAllByRole("row")
      .slice(1)
      .map((tr) => [
        within(tr).getByRole("rowheader").textContent,
        ...within(tr)
          .getAllByRole("cell")
          .map((td) => td.textContent),
      ]);
    expect(rows).toEqual([
      ["Expenses", "14", "3", "2"],
      ["Pockets", "0", "1", "0"],
      ["Categories", "2", "0", "1"],
      ["Budget Periods", "0", "0", "0"],
    ]);
    expect(within(dialog).getByLabelText(b.password)).toBeVisible();
    // Informs, gates nothing: nothing is coloured or scored.
    expect(within(dialog).queryByRole("alert")).toBeNull();
    const buttons = within(dialog)
      .getAllByRole("button")
      .map((x) => x.textContent);
    expect(buttons).toEqual([b.restore, ""]);
  });

  it("restores on the password: one toast, still signed in, every cached answer dropped", async () => {
    const w = world();
    use(w, { pockets: [{ id: "a", pocket_display_name: "Cash", active: true }] });
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    // A cached answer from elsewhere in the app, which the Restore must drop.
    await view.client.prefetchQuery({
      queryKey: ["pockets"],
      queryFn: () => Promise.resolve({ items: [] }),
    });
    expect(view.client.getQueryData(["pockets"])).toBeDefined();

    const dialog = await openRestore(user);
    await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
    await user.click(within(dialog).getByRole("button", { name: b.restore }));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.restores).toEqual([{ handle: "handle-1", current_password: "correct-horse" }]);
    expect(toastMock).toHaveBeenCalledTimes(1);
    expect(toastMock.mock.calls[0]![0]).toBe("Restored the Backup of 16 December 2026, 15:30.");
    await waitFor(() => expect(view.client.getQueryData(["pockets"])).toBeUndefined());
    // The page is still the page, the Member still signed in, the list read again.
    expect(screen.getByRole("heading", { level: 1, name: b.title })).toBeVisible();
    await waitFor(() => expect(w.reads).toBeGreaterThanOrEqual(2));
    expect(view.getByTestId("location")).toHaveTextContent(/^\/settings\/backups$/);
  });

  it("shows a wrong password under the field and keeps the dialog open", async () => {
    use(world());
    const user = userEvent.setup();
    renderApp("/settings/backups");

    const dialog = await openRestore(user);
    await user.type(within(dialog).getByLabelText(b.password), "nope");
    await user.click(within(dialog).getByRole("button", { name: b.restore }));

    await waitFor(() =>
      expect(within(dialog).getByLabelText(b.password)).toHaveAccessibleDescription(
        enGB.errors.INVALID_CURRENT_PASSWORD,
      ),
    );
    expect(toastMock).not.toHaveBeenCalled();
  });

  it("shows the wait when throttled, under the field", async () => {
    use(world({ restoreAnswer: { code: "TOO_MANY_ATTEMPTS", status: 429, retryAfter: "12" } }));
    const user = userEvent.setup();
    renderApp("/settings/backups");

    const dialog = await openRestore(user);
    await user.type(within(dialog).getByLabelText(b.password), "x");
    await user.click(within(dialog).getByRole("button", { name: b.restore }));

    await waitFor(() =>
      expect(within(dialog).getByLabelText(b.password)).toHaveAccessibleDescription(
        "Too many attempts. Try again in 12 seconds.",
      ),
    );
  });

  it.each(refusals.filter((c) => c !== "BACKUP_HANDLE_GONE"))(
    "a Restore refused with %s says so in plain words and changes nothing",
    async (code) => {
      const w = world({ restoreAnswer: { code, status: 409 } });
      use(w);
      const user = userEvent.setup();
      renderApp("/settings/backups");

      const dialog = await openRestore(user);
      await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
      await user.click(within(dialog).getByRole("button", { name: b.restore }));

      expect(await within(dialog).findByRole("alert")).toHaveTextContent(enGB.errors[code]);
      expect(screen.getByRole("dialog", { name: b.restoreTitle })).toBeVisible();
      expect(toastMock).not.toHaveBeenCalled();
    },
  );

  it.each(refusals)(
    "an inspect refused with %s is said in the row's dialog, which stays open",
    async (code) => {
      use(world({ inspect: { code, status: 422 } }));
      const user = userEvent.setup();
      renderApp("/settings/backups");

      await user.click(await rowFor("16 December 2026, 15:30"));
      const dialog = await screen.findByRole("dialog", { name: b.detail.title });
      await user.click(within(dialog).getByRole("button", { name: b.restore }));

      expect(await within(dialog).findByRole("alert")).toHaveTextContent(inspectCopy(code));
      expect(screen.queryByRole("dialog", { name: b.restoreTitle })).toBeNull();
    },
  );

  it("tells a Backup with an unknown Member to use afloat restore", () => {
    expect(enGB.errors.BACKUP_UNKNOWN_MEMBER).toContain("afloat restore");
    expect(idID.errors.BACKUP_UNKNOWN_MEMBER).toContain("afloat restore");
  });

  it("closes on an outside tap before a password is typed, and not once one is", async () => {
    use(world());
    const user = userEvent.setup();
    renderApp("/settings/backups");

    await openRestore(user);
    await user.keyboard("{Escape}");
    // Back to the row's dialog it was opened from.
    const row = await screen.findByRole("dialog", { name: b.detail.title });
    await user.click(within(row).getByRole("button", { name: b.restore }));
    const dialog = await screen.findByRole("dialog", { name: b.restoreTitle });
    await user.type(within(dialog).getByLabelText(b.password), "abc");
    fireEvent.pointerDown(document.body);
    fireEvent.pointerUp(document.body);
    fireEvent.click(document.body);
    expect(screen.getByRole("dialog", { name: b.restoreTitle })).toBeVisible();
    // The X and Esc still close it.
    await user.click(within(dialog).getByRole("button", { name: enGB.dialog.close }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: b.restoreTitle })).toBeNull());
  });

  it("cannot be dismissed while the request runs", async () => {
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    const w = world();
    use(w);
    server.use(
      http.post("/api/restore", async () => {
        await gate;
        return HttpResponse.json({ pre_restore_backup: preRestore });
      }),
    );
    const user = userEvent.setup();
    renderApp("/settings/backups");

    const dialog = await openRestore(user);
    await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
    await user.click(within(dialog).getByRole("button", { name: b.restore }));

    expect(await within(dialog).findByRole("button", { name: b.restoring })).toBeDisabled();
    await user.keyboard("{Escape}");
    await user.click(within(dialog).getByRole("button", { name: enGB.dialog.close }));
    expect(screen.getByRole("dialog", { name: b.restoreTitle })).toBeVisible();

    release();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });
});

describe("Restore from a file", () => {
  const pick = (file: File) =>
    fireEvent.change(screen.getByTestId("backup-file"), { target: { files: [file] } });
  const gz = (size = 10) =>
    new File([new Uint8Array(size)], "mine.json.gz", { type: "application/gzip" });

  it("inspects the picked file, then restores from the same dialog", async () => {
    const w = world();
    use(w);
    const user = userEvent.setup();
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    pick(gz());
    const dialog = await screen.findByRole("dialog", { name: b.restoreTitle });
    expect(w.uploads).toBe(1);
    await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
    await user.click(within(dialog).getByRole("button", { name: b.restore }));

    await waitFor(() => expect(w.restores).toHaveLength(1));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(toastMock).toHaveBeenCalledTimes(1);
  });

  it("says too large without sending a file over the published cap", async () => {
    const w = world();
    use(w);
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    const big = gz();
    Object.defineProperty(big, "size", { value: backupFileMaxBytes + 1 });
    pick(big);

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(b.fileTooLarge);
    expect(w.uploads).toBe(0);
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("sends a file exactly at the cap", async () => {
    const w = world();
    use(w);
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    const edge = gz();
    Object.defineProperty(edge, "size", { value: backupFileMaxBytes });
    pick(edge);

    await screen.findByRole("dialog", { name: b.restoreTitle });
    expect(w.uploads).toBe(1);
  });

  // A refusal for want of a passphrase is not a toast: it opens the passphrase
  // form for the file (Offsite.test.tsx).
  // An upload sent with no passphrase is never told that one is wrong.
  it.each(
    refusals.filter((c) => c !== "BACKUP_PASSPHRASE_REQUIRED" && c !== "BACKUP_WRONG_PASSPHRASE"),
  )("an upload refused with %s is an error toast with its copy", async (code) => {
    use(world({ inspect: { code, status: 422 } }));
    renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });

    pick(gz());

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(inspectCopy(code));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("drops a link to a file Restore with nothing staged", async () => {
    use(world());
    const view = renderApp("/settings/backups?restore=file");

    await screen.findByRole("list", { name: b.title });
    await waitFor(() => expect(view.param("restore")).toBeNull());
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

const gated = () => {
  let release: () => void = () => {};
  const gate = new Promise<void>((r) => (release = r));
  return { gate, release: () => release() };
};

async function typeAndRestore(user: ReturnType<typeof userEvent.setup>) {
  const dialog = await screen.findByRole("dialog", { name: b.restoreTitle });
  await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
  await user.click(within(dialog).getByRole("button", { name: b.restore }));
  await within(dialog).findByRole("button", { name: b.restoring });
  return dialog;
}

describe("history back while a request runs", () => {
  it("keeps the Restore dialog and its pending state, and the restore completes once", async () => {
    const w = world();
    use(w);
    const g = gated();
    server.use(
      http.post("/api/restore", async ({ request }) => {
        w.restores.push((await request.json()) as never);
        await g.gate;
        return HttpResponse.json({ pre_restore_backup: preRestore });
      }),
    );
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    await openRestore(user);
    await typeAndRestore(user);

    act(() => view.navigate(-1));

    await waitFor(() => expect(view.param("restore")).toBeNull());
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    const dialog = screen.getByRole("dialog", { name: b.restoreTitle });
    expect(within(dialog).getByRole("button", { name: b.restoring })).toBeDisabled();

    g.release();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.restores).toHaveLength(1);
    expect(toastMock).toHaveBeenCalledTimes(1);
  });

  it("keeps the Download dialog while the download runs", async () => {
    const w = world();
    use(w);
    const g = gated();
    server.use(
      http.post("/api/backups/download", async ({ request }) => {
        w.downloads.push((await request.json()) as never);
        await g.gate;
        return new HttpResponse(new Uint8Array([1]));
      }),
    );
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    await user.click(await rowFor("16 December 2026, 15:30"));
    await user.click(
      within(await screen.findByRole("dialog", { name: b.detail.title })).getByRole("button", {
        name: b.download,
      }),
    );
    const dialog = await screen.findByRole("dialog", { name: b.downloadTitle });
    await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
    await user.click(within(dialog).getByRole("button", { name: b.download }));
    await within(dialog).findByRole("button", { name: b.downloading });

    act(() => view.navigate(-1));

    await waitFor(() => expect(view.param("download")).toBeNull());
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    expect(screen.getByRole("dialog", { name: b.downloadTitle })).toBeVisible();

    g.release();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.downloads).toHaveLength(1);
  });

  it("keeps the row's dialog while its inspect runs, then opens the Restore", async () => {
    const w = world();
    use(w);
    const g = gated();
    server.use(
      http.post("/api/restore/inspect/stored", async () => {
        await g.gate;
        return HttpResponse.json(preview);
      }),
    );
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    await user.click(await rowFor("16 December 2026, 15:30"));
    const row = await screen.findByRole("dialog", { name: b.detail.title });
    await user.click(within(row).getByRole("button", { name: b.restore }));
    await within(row).findByRole("button", { name: b.checking });

    act(() => view.navigate(-1));

    await waitFor(() => expect(view.param("backup")).toBeNull());
    expect(screen.getByRole("dialog", { name: b.detail.title })).toBeVisible();

    g.release();
    expect(await screen.findByRole("dialog", { name: b.restoreTitle })).toBeVisible();
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
  });
});

describe("leaving the page while a request runs", () => {
  it("does not pull the person back when an inspect answers", async () => {
    use(world());
    const g = gated();
    server.use(
      http.post("/api/restore/inspect/stored", async () => {
        await g.gate;
        return HttpResponse.json(preview);
      }),
    );
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    await user.click(await rowFor("16 December 2026, 15:30"));
    const row = await screen.findByRole("dialog", { name: b.detail.title });
    await user.click(within(row).getByRole("button", { name: b.restore }));
    await within(row).findByRole("button", { name: b.checking });

    act(() => view.navigate("/expenses"));
    await screen.findByRole("heading", { level: 1, name: "Expenses" });
    g.release();
    await new Promise((r) => setTimeout(r, 100));

    expect(view.getByTestId("location")).toHaveTextContent(/^\/expenses$/);
  });

  it("does not pull the person back when a download finishes", async () => {
    use(world());
    const g = gated();
    server.use(
      http.post("/api/backups/download", async () => {
        await g.gate;
        return new HttpResponse(new Uint8Array([1]));
      }),
    );
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    await user.click(await rowFor("16 December 2026, 15:30"));
    await user.click(
      within(await screen.findByRole("dialog", { name: b.detail.title })).getByRole("button", {
        name: b.download,
      }),
    );
    const dialog = await screen.findByRole("dialog", { name: b.downloadTitle });
    await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
    await user.click(within(dialog).getByRole("button", { name: b.download }));
    await within(dialog).findByRole("button", { name: b.downloading });

    act(() => view.navigate("/expenses"));
    await screen.findByRole("heading", { level: 1, name: "Expenses" });
    g.release();
    await new Promise((r) => setTimeout(r, 100));

    expect(view.getByTestId("location")).toHaveTextContent(/^\/expenses$/);
  });
});

describe("a file that cannot be saved", () => {
  it("raises an error toast and leaves the Download dialog usable", async () => {
    use(world());
    URL.createObjectURL = vi.fn(() => {
      throw new Error("no blobs");
    });
    const user = userEvent.setup();
    renderApp("/settings/backups");
    await user.click(await rowFor("16 December 2026, 15:30"));
    await user.click(
      within(await screen.findByRole("dialog", { name: b.detail.title })).getByRole("button", {
        name: b.download,
      }),
    );
    const dialog = await screen.findByRole("dialog", { name: b.downloadTitle });
    await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
    await user.click(within(dialog).getByRole("button", { name: b.download }));

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(enGB.errors.UNKNOWN);
    expect(toastMock).not.toHaveBeenCalled();
    expect(screen.getByRole("dialog", { name: b.downloadTitle })).toBeVisible();
    expect(within(dialog).getByRole("button", { name: b.download })).toBeEnabled();
  });
});

describe("a handle that is gone", () => {
  it("closes the Restore back to the row with the copy as the one toast, and a typed link does not reopen it", async () => {
    use(world({ restoreAnswer: { code: "BACKUP_HANDLE_GONE", status: 410 } }));
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    await openRestore(user);
    await typeAndRestoreNoWait(user);

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(enGB.errors.BACKUP_HANDLE_GONE);
    expect(await screen.findByRole("dialog", { name: b.detail.title })).toBeVisible();
    expect(screen.queryByRole("dialog", { name: b.restoreTitle })).toBeNull();
    await waitFor(() => expect(view.param("restore")).toBeNull());
    expect(toastMock).not.toHaveBeenCalled();

    const name = manual.name;
    act(() => view.navigate(`/settings/backups?restore=${name}`));
    await waitFor(() => expect(view.param("restore")).toBeNull());
    expect(screen.queryByRole("dialog", { name: b.restoreTitle })).toBeNull();
  });

  it("closes a file Restore back to the list", async () => {
    use(world({ restoreAnswer: { code: "BACKUP_HANDLE_GONE", status: 410 } }));
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    await screen.findByRole("button", { name: b.restoreFromFile });
    fireEvent.change(screen.getByTestId("backup-file"), {
      target: { files: [new File([new Uint8Array(4)], "m.json.gz")] },
    });
    await screen.findByRole("dialog", { name: b.restoreTitle });
    await typeAndRestoreNoWait(user);

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(toastMock.error).toHaveBeenCalledTimes(1);
    act(() => view.navigate("/settings/backups?restore=file"));
    await waitFor(() => expect(view.param("restore")).toBeNull());
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

async function typeAndRestoreNoWait(user: ReturnType<typeof userEvent.setup>) {
  const dialog = await screen.findByRole("dialog", { name: b.restoreTitle });
  await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
  await user.click(within(dialog).getByRole("button", { name: b.restore }));
}

describe("the Restore dialog's outside tap and password", () => {
  const outside = () => document.querySelector('[data-slot="dialog-overlay"]') as HTMLElement;
  const tap = (el: HTMLElement) => {
    fireEvent.pointerDown(el, { pointerType: "mouse", button: 0 });
    fireEvent.pointerUp(el, { pointerType: "mouse", button: 0 });
    fireEvent.click(el);
  };

  it("closes on a real outside tap while the password is blank", async () => {
    use(world());
    const user = userEvent.setup();
    await (async () => renderApp("/settings/backups"))();
    await openRestore(user);

    tap(outside());

    await waitFor(() => expect(screen.queryByRole("dialog", { name: b.restoreTitle })).toBeNull());
  });

  it("ignores an outside tap once a password is typed", async () => {
    use(world());
    const user = userEvent.setup();
    renderApp("/settings/backups");
    const dialog = await openRestore(user);
    await user.type(within(dialog).getByLabelText(b.password), "a");

    tap(outside());

    expect(screen.getByRole("dialog", { name: b.restoreTitle })).toBeVisible();
  });

  it("is empty again after a close and a reopen", async () => {
    use(world());
    const user = userEvent.setup();
    renderApp("/settings/backups");
    const dialog = await openRestore(user);
    await user.type(within(dialog).getByLabelText(b.password), "secret");
    await user.keyboard("{Escape}");
    const row = await screen.findByRole("dialog", { name: b.detail.title });
    await user.click(within(row).getByRole("button", { name: b.restore }));

    const again = await screen.findByRole("dialog", { name: b.restoreTitle });
    expect(within(again).getByLabelText(b.password)).toHaveValue("");
  });
});

describe("crafted links", () => {
  it("clears a ?download= and a ?restore= naming nothing", async () => {
    use(world());
    const view = renderApp(
      `/settings/backups?download=${name("20200101-000000", "manual")}&restore=nothing-staged`,
    );

    await screen.findByRole("list", { name: b.title });
    await waitFor(() => expect(view.param("download")).toBeNull());
    await waitFor(() => expect(view.param("restore")).toBeNull());
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

describe("the session across a Restore", () => {
  it("keeps /me cached and signed in", async () => {
    use(world());
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    await openRestore(user);
    await typeAndRestoreNoWait(user);

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    await waitFor(() => expect(view.client.getQueryData(["me"])).toMatchObject({ id: alice.id }));
    expect(screen.getByRole("heading", { level: 1, name: b.title })).toBeVisible();
    expect(screen.queryByRole("button", { name: /sign in/i })).toBeNull();
  });

  // A Restore ends the old session, so a request still sent with the old cookie
  // answers 401 while the new one is on its way (#406). `session.ended` makes
  // every read below answer that; `answer` holds the Restore's own answer back.
  const offer = {
    name: preRestore.name,
    taken_at: preRestore.taken_at,
    restored_at: "2026-12-15T10:00:05Z",
  };
  async function startRestore(op: "restore" | "undo") {
    const w = world({ undo: offer });
    // This file's fake backend, not React's `use`, which the lint rule takes it for.
    // eslint-disable-next-line react-hooks/rules-of-hooks
    use(w);
    const session = { ended: false, endsWithTheAnswer: false };
    const answer = gated();
    const unauthorized = () =>
      session.ended
        ? HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 })
        : (undefined as unknown as Response);
    server.use(
      http.get("/api/me", unauthorized),
      http.get("/api/backups", unauthorized),
      http.post(op === "restore" ? "/api/restore" : "/api/restore/undo", async () => {
        await answer.gate;
        session.ended = session.endsWithTheAnswer;
        return HttpResponse.json({ pre_restore_backup: preRestore });
      }),
    );
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    if (op === "restore") {
      await openRestore(user);
      await typeAndRestore(user);
    } else {
      await user.click(await screen.findByRole("button", { name: b.undo }));
      const dialog = await screen.findByRole("dialog", { name: b.undo });
      await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
      await user.click(within(dialog).getByRole("button", { name: b.undoSubmit }));
    }
    await screen.findByRole("button", { name: op === "restore" ? b.restoring : b.undoing });
    const refetch = (key: string) => act(() => view.client.refetchQueries({ queryKey: [key] }));
    return { view, w, session, answer, refetch };
  }
  const stillSignedIn = () => {
    expect(screen.getByRole("heading", { level: 1, name: b.title, hidden: true })).toBeVisible();
    expect(screen.queryByRole("button", { name: /sign in/i })).toBeNull();
  };
  const signedOut = () =>
    waitFor(() => expect(screen.getByTestId("location")).toHaveTextContent(/^\/login/));

  it.each([
    ["restore", "me"],
    ["restore", "backups"],
    ["undo", "me"],
    ["undo", "backups"],
  ] as const)(
    "does not sign out on a 401 to %s's neighbour, the %s read, while it is pending",
    async (op, key) => {
      const { view, w, session, answer, refetch } = await startRestore(op);
      const reads = w.reads;

      session.ended = true;
      await refetch(key);

      stillSignedIn();
      expect(view.client.getQueryData(["me"])).toMatchObject({ id: alice.id });
      expect(screen.getByRole("dialog")).toBeVisible();

      // The answer brings the new session, and everything is read again.
      answer.release();
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await waitFor(() => expect(w.reads).toBeGreaterThan(reads));
      stillSignedIn();
      expect(toastMock).toHaveBeenCalledTimes(1);
    },
  );

  it.each(["restore", "undo"] as const)(
    "signs out after a %s when the reload finds the session gone",
    async (op) => {
      const { session, answer } = await startRestore(op);

      session.endsWithTheAnswer = true;
      answer.release();

      await signedOut();
    },
  );

  it.each(["me", "backups"])("signs out on a later 401 to the %s read", async (key) => {
    const { session, answer, refetch } = await startRestore("restore");
    answer.release();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    session.ended = true;
    await refetch(key);

    await signedOut();
  });

  it.each(["restore", "undo"] as const)(
    "signs out when the %s's own answer is a 401",
    async (op) => {
      const unauthorized = { code: "UNAUTHORIZED" as const, status: 401 };
      use(world({ undo: offer, restoreAnswer: unauthorized, undoAnswer: unauthorized }));
      const user = userEvent.setup();
      renderApp("/settings/backups");
      if (op === "restore") {
        await openRestore(user);
        await typeAndRestore(user);
      } else {
        await user.click(await screen.findByRole("button", { name: b.undo }));
        const dialog = await screen.findByRole("dialog", { name: b.undo });
        await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
        await user.click(within(dialog).getByRole("button", { name: b.undoSubmit }));
      }

      await signedOut();
    },
  );

  // The Restore runs to its end without the app, so silence, a proxy's error page
  // and a cut-off answer all leave its outcome unknown (#416).
  const lostAnswers = {
    "no answer": () => HttpResponse.error(),
    "a proxy's error page": () => new HttpResponse("<html>504</html>", { status: 504 }),
    "an answer cut off": () => new HttpResponse('{"pre_restore', { status: 200 }),
  };
  const lostCases = (["restore", "undo"] as const).flatMap((op) =>
    (Object.keys(lostAnswers) as (keyof typeof lostAnswers)[]).map((how) => [op, how] as const),
  );

  it.each(lostCases)(
    "says the outcome of a %s is not known after %s, and closing loads everything afresh",
    async (op, how) => {
      const w = world({ undo: offer });
      use(w);
      server.use(
        http.post(op === "restore" ? "/api/restore" : "/api/restore/undo", lostAnswers[how]),
      );
      const user = userEvent.setup();
      const view = renderApp("/settings/backups");
      await view.client.prefetchQuery({
        queryKey: ["pockets"],
        queryFn: () => Promise.resolve({ items: [] }),
      });
      if (op === "restore") {
        await openRestore(user);
        await typeAndRestoreNoWait(user);
      } else {
        await user.click(await screen.findByRole("button", { name: b.undo }));
        const dialog = await screen.findByRole("dialog", { name: b.undo });
        await user.type(within(dialog).getByLabelText(b.password), "correct-horse");
        await user.click(within(dialog).getByRole("button", { name: b.undoSubmit }));
      }

      const words = op === "restore" ? b.restoreUnknown : b.undoUnknown;
      const dialog = await screen.findByRole("dialog");
      expect(await within(dialog).findByText(words)).toBeVisible();
      expect(within(dialog).queryByText(enGB.errors.NETWORK)).toBeNull();
      // Typing again does not take the warning away.
      await user.type(within(dialog).getByLabelText(b.password), "x");
      expect(within(dialog).getByText(words)).toBeVisible();
      expect(view.client.getQueryData(["pockets"])).toBeDefined();
      const reads = w.reads;

      await user.click(within(dialog).getByRole("button", { name: enGB.dialog.close }));

      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await waitFor(() => expect(view.client.getQueryData(["pockets"])).toBeUndefined());
      await waitFor(() => expect(w.reads).toBeGreaterThan(reads));
      expect(view.getByTestId("location")).toHaveTextContent(/^\/settings\/backups$/);
      expect(toastMock).not.toHaveBeenCalled();
      stillSignedIn();
    },
  );

  it("says so in a toast and loads everything afresh when the page was left first", async () => {
    use(world());
    const g = gated();
    server.use(
      http.post("/api/restore", async () => {
        await g.gate;
        return HttpResponse.error();
      }),
    );
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    // A key no page reads: the Settings index would read Pockets again by itself.
    await view.client.prefetchQuery({
      queryKey: ["unread"],
      queryFn: () => Promise.resolve({ items: [] }),
    });
    await openRestore(user);
    await typeAndRestore(user);
    act(() => view.navigate("/settings"));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    g.release();

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(b.restoreUnknownLeft);
    await waitFor(() => expect(view.client.getQueryData(["unread"])).toBeUndefined());
  });

  it("still loads everything afresh when a second try after a lost answer is refused", async () => {
    const w = world();
    use(w);
    server.use(http.post("/api/restore", () => HttpResponse.error(), { once: true }));
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    await view.client.prefetchQuery({
      queryKey: ["pockets"],
      queryFn: () => Promise.resolve({ items: [] }),
    });
    const dialog = await openRestore(user);
    await typeAndRestoreNoWait(user);
    await within(dialog).findByText(b.restoreUnknown);

    w.restoreAnswer = { code: "BACKUP_HANDLE_GONE", status: 410 };
    await user.click(within(dialog).getByRole("button", { name: b.restore }));

    await waitFor(() => expect(view.client.getQueryData(["pockets"])).toBeUndefined());
  });

  it("says on both confirms, last, that everyone else is signed out", () => {
    for (const [locale, sentence] of [
      [enGB, "Everyone else in the Household is signed out, and so are your other devices."],
      [idID, "Semua anggota lain dan perangkat Anda yang lain akan keluar otomatis."],
    ] as const) {
      for (const body of [locale.backups.restoreBody, locale.backups.undoBody]) {
        expect(body.endsWith(`. ${sentence}`), body).toBe(true);
      }
    }
  });
});

describe("Undo last Restore", () => {
  const offer = {
    name: preRestore.name,
    taken_at: preRestore.taken_at,
    restored_at: "2026-12-15T10:00:05Z",
  };
  // 10:00 UTC is 17:00 in Jakarta.
  const body = enGB.backups.undoBody
    .replace("{{household}}", alice.household.household_display_name)
    .replace("{{time}}", "15 December 2026, 17:00");
  const undoButton = () => screen.findByRole("button", { name: b.undo });
  const undoDialog = () => screen.findByRole("dialog", { name: b.undo });

  async function openUndo(user: ReturnType<typeof userEvent.setup>) {
    await user.click(await undoButton());
    return undoDialog();
  }
  async function submit(
    user: ReturnType<typeof userEvent.setup>,
    dialog: HTMLElement,
    password = "correct-horse",
  ) {
    await user.type(within(dialog).getByLabelText(b.password), password);
    await user.click(within(dialog).getByRole("button", { name: b.undoSubmit }));
  }

  it("has no button without an offer", async () => {
    use(world());
    renderApp("/settings/backups");

    await screen.findByRole("list", { name: b.title });
    expect(screen.queryByRole("button", { name: b.undo })).toBeNull();
  });

  it("is an outline button between the status line and the list", async () => {
    use(world({ undo: offer }));
    renderApp("/settings/backups");

    const button = await undoButton();
    const status = screen.getByText("Last Backup: 17 December 2026, 08:00");
    const list = screen.getByRole("list", { name: b.title });
    expect(status.compareDocumentPosition(button)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(button.compareDocumentPosition(list)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    // The same element as the page's other outline button.
    expect(button.className).toBe(
      screen.getByRole("button", { name: b.restoreFromFile }).className,
    );
  });

  it("opens from the URL with the Household and the time, a password and no counts", async () => {
    use(world({ undo: offer }));
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");

    const dialog = await openUndo(user);

    expect(view.param("undo")).toBe("restore");
    expect(within(dialog).getByText(body)).toBeVisible();
    expect(within(dialog).getByLabelText(b.password)).toHaveValue("");
    expect(within(dialog).queryByRole("table")).toBeNull();
    expect(within(dialog).getByRole("button", { name: b.undoSubmit })).toBeDisabled();
  });

  it("opens from a link while the offer holds", async () => {
    use(world({ undo: offer }));
    renderApp("/settings/backups?undo=restore");

    expect(await undoDialog()).toBeVisible();
  });

  it("undoes on the password: one toast, a clean page, every cached answer dropped", async () => {
    const w = world({ undo: offer });
    use(w);
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    await view.client.prefetchQuery({
      queryKey: ["pockets"],
      queryFn: () => Promise.resolve({ items: [] }),
    });

    await submit(user, await openUndo(user));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(w.undos).toEqual([{ name: offer.name, current_password: "correct-horse" }]);
    expect(toastMock).toHaveBeenCalledTimes(1);
    expect(toastMock.mock.calls[0]![0]).toBe(b.undone);
    await waitFor(() => expect(view.client.getQueryData(["pockets"])).toBeUndefined());
    await waitFor(() => expect(w.reads).toBeGreaterThanOrEqual(2));
    expect(view.getByTestId("location")).toHaveTextContent(/^\/settings\/backups$/);
  });

  // The offer a later Restore leaves: another Backup, taken at another time.
  const later = {
    name: name("20261216-100000", "pre-restore"),
    taken_at: "2026-12-16T10:00:00Z",
    restored_at: "2026-12-16T10:00:05Z",
  };
  const laterBody = enGB.backups.undoBody
    .replace("{{household}}", alice.household.household_display_name)
    .replace("{{time}}", "16 December 2026, 17:00");

  it("sends the name of the offer it is showing, a refetched one included", async () => {
    const w = world({ undo: offer });
    use(w);
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    const dialog = await openUndo(user);

    w.undo = later;
    await act(() => view.client.refetchQueries({ queryKey: ["backups"] }));
    expect(await within(dialog).findByText(laterBody)).toBeVisible();
    await submit(user, dialog);

    await waitFor(() => expect(w.undos).toHaveLength(1));
    expect(w.undos[0]!.name).toBe(later.name);
  });

  it("keeps the confirmed offer, text and name, after a wrong password and a refetch", async () => {
    const w = world({ undo: offer });
    use(w);
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    const dialog = await openUndo(user);
    await submit(user, dialog, "wrong-password");
    await waitFor(() =>
      expect(within(dialog).getByLabelText(b.password)).toHaveAccessibleDescription(
        enGB.errors.INVALID_CURRENT_PASSWORD,
      ),
    );

    w.undo = later;
    await act(() => view.client.refetchQueries({ queryKey: ["backups"] }));
    expect(within(dialog).getByText(body)).toBeVisible();
    expect(within(dialog).queryByText(laterBody)).toBeNull();

    await user.clear(within(dialog).getByLabelText(b.password));
    await submit(user, dialog);
    await waitFor(() => expect(w.undos).toHaveLength(2));
    expect(w.undos.map((u) => u.name)).toEqual([offer.name, offer.name]);
  });

  it("appears after a Restore, without a reload", async () => {
    const w = world();
    use(w);
    server.use(
      http.post("/api/restore", () => {
        w.undo = offer;
        return HttpResponse.json({ pre_restore_backup: preRestore });
      }),
    );
    const user = userEvent.setup();
    renderApp("/settings/backups");
    await openRestore(user);
    await typeAndRestoreNoWait(user);

    expect(await undoButton()).toBeVisible();
  });

  it.each([
    ["INVALID_CURRENT_PASSWORD", 403, undefined, enGB.errors.INVALID_CURRENT_PASSWORD],
    ["TOO_MANY_ATTEMPTS", 429, "12", "Too many attempts. Try again in 12 seconds."],
  ] as const)("says %s under the password field", async (code, status, retryAfter, copy) => {
    use(world({ undo: offer, undoAnswer: { code, status, retryAfter } }));
    const user = userEvent.setup();
    renderApp("/settings/backups");

    const dialog = await openUndo(user);
    await submit(user, dialog);

    await waitFor(() =>
      expect(within(dialog).getByLabelText(b.password)).toHaveAccessibleDescription(copy),
    );
    expect(toastMock).not.toHaveBeenCalled();
  });

  it.each([
    ["BACKUP_RETRY", 409],
    ["BACKUP_WRITE_FAILED", 500],
  ] as const)(
    "says any other refusal above the footer and keeps the dialog: %s",
    async (code, status) => {
      use(world({ undo: offer, undoAnswer: { code, status } }));
      const user = userEvent.setup();
      renderApp("/settings/backups");

      const dialog = await openUndo(user);
      await submit(user, dialog);

      expect(await within(dialog).findByRole("alert")).toHaveTextContent(enGB.errors[code]);
      expect(within(dialog).getByLabelText(b.password)).not.toHaveAttribute("aria-invalid");
      expect(toastMock).not.toHaveBeenCalled();
    },
  );

  it.each([
    ["RESTORE_UNDO_UNAVAILABLE", 410],
    ["BACKUP_RESTORER_NOT_MEMBER", 422],
  ] as const)("closes, reads the list again and toasts on %s", async (code, status) => {
    const w = world({ undo: offer });
    use(w);
    server.use(
      http.post("/api/restore/undo", () => {
        w.undo = undefined;
        return HttpResponse.json(envelope(code), { status });
      }),
    );
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");

    await submit(user, await openUndo(user));

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(toastMock.error).toHaveBeenCalledTimes(1);
    expect(toastMock.error.mock.calls[0]![0]).toBe(enGB.errors[code]);
    expect(toastMock).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByRole("button", { name: b.undo })).toBeNull());
    expect(w.reads).toBeGreaterThanOrEqual(2);
    // The list's answer can close the dialog before the param is gone (#189).
    await waitFor(() =>
      expect(view.getByTestId("location")).toHaveTextContent(/^\/settings\/backups$/),
    );
  });

  it.each(["/settings/backups?undo=restore", "/settings/backups?undo=other"])(
    "drops a stale %s",
    async (path) => {
      use(world(path.endsWith("other") ? { undo: offer } : {}));
      const view = renderApp(path);

      await screen.findByRole("list", { name: b.title });
      await waitFor(() => expect(view.param("undo")).toBeNull());
      expect(screen.queryByRole("dialog")).toBeNull();
    },
  );

  it("closes on Escape before a request, forgetting the password", async () => {
    use(world({ undo: offer }));
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    const dialog = await openUndo(user);
    await user.type(within(dialog).getByLabelText(b.password), "secret");

    fireEvent.pointerDown(document.body);
    expect(screen.getByRole("dialog", { name: b.undo })).toBeVisible();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(view.param("undo")).toBeNull());

    const again = await openUndo(user);
    expect(within(again).getByLabelText(b.password)).toHaveValue("");
  });

  it("stays up while the request runs, though history and the offer are both gone", async () => {
    const w = world({ undo: offer });
    use(w);
    const g = gated();
    server.use(
      http.post("/api/restore/undo", async () => {
        await g.gate;
        return HttpResponse.json({ pre_restore_backup: preRestore });
      }),
    );
    const user = userEvent.setup();
    const view = renderApp("/settings/backups");
    const dialog = await openUndo(user);
    await submit(user, dialog);
    await within(dialog).findByRole("button", { name: b.undoing });
    await user.keyboard("{Escape}");
    await user.click(within(dialog).getByRole("button", { name: enGB.dialog.close }));

    w.undo = undefined;
    await act(() => view.client.refetchQueries({ queryKey: ["backups"] }));
    expect(view.param("undo")).toBe("restore");
    expect(within(dialog).getByText(body)).toBeVisible();
    act(() => view.navigate(-1));
    await waitFor(() => expect(view.param("undo")).toBeNull());
    expect(screen.getByRole("dialog", { name: b.undo })).toBeVisible();

    g.release();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(toastMock).toHaveBeenCalledTimes(1);
  });

  it("is worded in both languages, and Restore no longer points at the list", () => {
    for (const key of ["undo", "undoBody", "undoSubmit", "undoing", "undone"] as const) {
      expect(enGB.backups[key]).toBeTruthy();
      expect(idID.backups[key]).toBeTruthy();
    }
    expect(enGB.backups.restoreBody).toContain("so you can undo this.");
    expect(idID.backups.restoreBody).toContain("jadi Anda dapat membatalkannya.");
  });
});

describe("a lost answer on Take a Backup now (#435)", () => {
  afterEach(() => vi.useRealTimers());

  const take = () => screen.findByRole("button", { name: b.take });

  it("says it may or may not have been taken at its limit, not before, and reads again", async () => {
    const w = world();
    use(w);
    server.use(lostRoute("post", "/api/backups", "limit"));
    renderApp("/settings/backups");

    await press(await take(), "limit", 100_000);
    expect(screen.getByRole("button", { name: b.taking })).toBeDisabled();
    expect(toastMock.error).not.toHaveBeenCalled();
    const reads = w.reads;
    await act(() => vi.advanceTimersByTimeAsync(20_000));

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(unsureTake["en-GB"]);
    expect(await take()).toBeEnabled();
    await waitFor(() => expect(w.reads).toBeGreaterThan(reads));
  });

  it.each([
    ["dropped", enGB.errors.NETWORK],
    ["proxy", enGB.errors.UNKNOWN],
  ] as [How, string][])("keeps today's words when %s", async (how, words) => {
    use(world());
    server.use(lostRoute("post", "/api/backups", how));
    renderApp("/settings/backups");

    await press(await take(), how, 0);

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(words);
  });
});

describe("a Restore or undo given up at its limit (#435)", () => {
  afterEach(() => vi.useRealTimers());

  it.each(["restore", "undo"] as const)("says the outcome of a %s is not known", async (op) => {
    use(
      world({
        undo: {
          name: preRestore.name,
          taken_at: preRestore.taken_at,
          restored_at: "2026-12-15T10:00:05Z",
        },
      }),
    );
    server.use(lostRoute("post", op === "restore" ? "/api/restore" : "/api/restore/undo", "limit"));
    const user = userEvent.setup();
    renderApp("/settings/backups");

    let submit: HTMLElement;
    if (op === "restore") {
      const restoreDialog = await openRestore(user);
      await user.type(within(restoreDialog).getByLabelText(b.password), "correct-horse");
      submit = within(restoreDialog).getByRole("button", { name: b.restore });
    } else {
      await user.click(await screen.findByRole("button", { name: b.undo }));
      const undoDialog = await screen.findByRole("dialog", { name: b.undo });
      await user.type(within(undoDialog).getByLabelText(b.password), "correct-horse");
      submit = within(undoDialog).getByRole("button", { name: b.undoSubmit });
    }
    await press(submit, "limit", 120_000);

    const words = op === "restore" ? b.restoreUnknown : b.undoUnknown;
    expect(await screen.findByText(words)).toBeVisible();
  });
});
