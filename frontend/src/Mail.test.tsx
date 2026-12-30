import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { delay, http, HttpResponse } from "msw";
import { onlineManager } from "@tanstack/react-query";
import { toast } from "sonner";
import type { components } from "@/api/schema.gen";
import { alice, defaultHandlers, envelope, server } from "@/test/server";
import { renderApp } from "@/test/render";
import { lostRoute, press, unsure, unsureSend, type How } from "@/test/lost";
import { createQueryClient } from "@/api/queryClient";
import { selectPick } from "@/test/pickers";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";
import { i18n } from "@/i18n";

vi.mock("sonner", async () => (await import("@/test/sonnerMock")).sonnerMock());

type MailSettings = components["schemas"]["MailSettings"];
type SetBody = components["schemas"]["SetMailSettingsRequest"];
type ErrorCode = components["schemas"]["ErrorCode"];
type BackupPassphrase = components["schemas"]["BackupPassphrase"];

const toastMock = vi.mocked(toast);
const m = enGB.mail;
const PASSWORD = "correct-horse";
const mailAlice = { ...alice, mail_enabled: true };

type Fail = {
  code: ErrorCode;
  status: number;
  args?: Record<string, unknown>;
  retryAfter?: number;
};
type World = {
  mail: MailSettings;
  passphrase: BackupPassphrase;
  password: string;
  puts: SetBody[];
  gets: number;
  sends: { current_password: string }[];
  // What Send a Backup now answers instead of succeeding.
  sendAnswer?: Fail;
  attached: boolean;
  // A send waits on this before answering.
  held?: Promise<void>;
  // The next write answers this instead of applying.
  answer?: Fail;
  readAnswer?: Fail;
};
const world = (over: Partial<World> = {}): World => ({
  mail: { backup_alerts: true, backups_by_mail: "off" },
  passphrase: { set: true, key_generation: 1 },
  password: PASSWORD,
  puts: [],
  gets: 0,
  sends: [],
  attached: true,
  ...over,
});

const fail = (a: Fail) =>
  HttpResponse.json(envelope(a.code, a.args), {
    status: a.status,
    headers: a.retryAfter === undefined ? undefined : { "Retry-After": String(a.retryAfter) },
  });

function use(w: World, me: typeof alice = mailAlice) {
  server.use(
    http.get("/api/me/mail", () => {
      w.gets++;
      return w.readAnswer ? fail(w.readAnswer) : HttpResponse.json(w.mail);
    }),
    http.put("/api/me/mail", async ({ request }) => {
      const body = (await request.json()) as SetBody;
      w.puts.push(body);
      if (w.answer) {
        const a = w.answer;
        w.answer = undefined;
        return fail(a);
      }
      const turningOn = w.mail.backups_by_mail === "off" && body.backups_by_mail !== "off";
      if (turningOn && body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      w.mail = {
        ...w.mail,
        backup_alerts: body.backup_alerts,
        backups_by_mail: body.backups_by_mail,
      };
      return HttpResponse.json(w.mail);
    }),
    http.post("/api/me/mail/send-now", async ({ request }) => {
      const body = (await request.json()) as { current_password: string };
      w.sends.push(body);
      await w.held;
      if (body.current_password !== w.password) {
        return fail({ code: "INVALID_CURRENT_PASSWORD", status: 403 });
      }
      if (w.sendAnswer) {
        const a = w.sendAnswer;
        if (a.code === "SEND_NOW_FAILED") {
          w.mail = {
            ...w.mail,
            last_failure: { code: String(a.args?.reason), at: "2026-12-26T01:00:00.000Z" },
          };
        }
        return fail(a);
      }
      w.mail = { ...w.mail, last_mailed_at: "2026-12-26T02:00:00.000Z" };
      return HttpResponse.json({ ...w.mail, attached: w.attached });
    }),
    http.get("/api/backups/passphrase", () => HttpResponse.json(w.passphrase)),
    http.get("/api/backups", () => HttpResponse.json({ items: [], offsite_state: "not_set" })),
    ...defaultHandlers({ signedIn: true, me }),
  );
}

const user = () => userEvent.setup();

beforeEach(() => {
  vi.clearAllMocks();
  void i18n.changeLanguage("en-GB");
});

const alerts = () => screen.findByRole("checkbox", { name: m.alerts.label });
const mode = () => screen.findByRole("combobox", { name: m.mode.label });

describe("the Mail page", () => {
  it("is a row of the You group, shown only where the server's mail is on", async () => {
    use(world());
    const on = renderApp("/settings");
    expect(await screen.findByRole("link", { name: new RegExp(`^${m.title}`) })).toHaveAttribute(
      "href",
      "/settings/mail",
    );
    on.unmount();

    use(world(), alice);
    renderApp("/settings");
    await screen.findByRole("link", { name: new RegExp(`^${enGB.settings.user.profile.heading}`) });
    expect(screen.queryByRole("link", { name: new RegExp(`^${m.title}`) })).toBeNull();
  });

  it("says mail is off, and asks for nothing, when the server's mail is off", async () => {
    const w = world();
    use(w, alice);
    renderApp("/settings/mail");

    expect(await screen.findByText(m.off)).toBeVisible();
    expect(screen.queryByRole("checkbox")).toBeNull();
    expect(w.gets).toBe(0);
  });

  it("says so when the route answers MAIL_NOT_ENABLED", async () => {
    use(world({ readAnswer: { code: "MAIL_NOT_ENABLED", status: 409 } }));
    renderApp("/settings/mail");

    expect(await screen.findByText(enGB.errors.MAIL_NOT_ENABLED)).toBeVisible();
    expect(screen.queryByRole("checkbox")).toBeNull();
  });

  it("shows an error with Retry, and no choice, when the settings cannot be read (#431)", async () => {
    const w = world({
      mail: { backup_alerts: true, backups_by_mail: "daily" },
      readAnswer: { code: "INTERNAL", status: 500 },
    });
    use(w);
    renderApp("/settings/mail");

    expect(await screen.findByText(enGB.errors.INTERNAL)).toBeVisible();
    expect(screen.queryByRole("checkbox")).toBeNull();
    expect(screen.queryByRole("combobox")).toBeNull();
    expect(screen.queryByText(m.off)).toBeNull();

    w.readAnswer = undefined;
    await user().click(screen.getByRole("button", { name: enGB.app.retry }));
    expect(await mode()).toHaveTextContent(m.mode.daily);
  });

  it("shows an error, never that mail is off, when /me cannot be read (#431)", async () => {
    use(world());
    server.use(http.get("/api/me", () => fail({ code: "INTERNAL", status: 500 })));
    renderApp("/settings/mail");

    expect(await screen.findByText(enGB.errors.INTERNAL)).toBeVisible();
    expect(screen.queryByText(m.off)).toBeNull();
  });

  it("shows the stored choices, and the address mail goes to", async () => {
    use(world({ mail: { backup_alerts: false, backups_by_mail: "weekly" } }));
    renderApp("/settings/mail");

    expect(await alerts()).not.toBeChecked();
    expect(await mode()).toHaveTextContent(m.mode.weekly);
    expect(screen.getByText(`${alice.email}`, { exact: false })).toBeVisible();
    expect(screen.queryByText(m.lastMailed, { exact: false })).toBeNull();
  });

  it("saves the alerts on change: one toast, no password, the mode as stored", async () => {
    const w = world({ mail: { backup_alerts: true, backups_by_mail: "daily" } });
    use(w);
    const u = user();
    renderApp("/settings/mail");

    await u.click(await alerts());

    await waitFor(() => expect(w.puts).toHaveLength(1));
    expect(w.puts[0]).toEqual({ backup_alerts: false, backups_by_mail: "daily" });
    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(toastMock.mock.calls[0]![0]).toBe(enGB.toast.saved);
    expect(await alerts()).not.toBeChecked();
  });

  it("rolls the alerts back with an error toast when the write fails", async () => {
    const w = world({ answer: { code: "INTERNAL", status: 500 } });
    use(w);
    const u = user();
    renderApp("/settings/mail");

    await u.click(await alerts());

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(enGB.errors.INTERNAL);
    await waitFor(() =>
      expect(screen.getByRole("checkbox", { name: m.alerts.label })).toBeChecked(),
    );
  });

  it("says what the alerts cover, what goes to every Member and what only to the one it was for", async () => {
    use(world());
    renderApp("/settings/mail");
    const hint = await screen.findByText(m.alerts.hint);
    expect(hint).toHaveTextContent("An alert about a Restore always goes to every Member.");
    expect(hint).toHaveTextContent("too large to mail goes only to the Member it was for.");
  });

  describe("Backups by mail", () => {
    it("asks for the password when turning on, sends it once, and keeps it nowhere", async () => {
      const w = world();
      use(w);
      const u = user();
      const view = renderApp("/settings/mail");

      await selectPick(u, await mode(), m.mode.daily);

      const d = within(await screen.findByRole("dialog"));
      expect(view.param("mail")).toBe("daily");
      expect(w.puts).toHaveLength(0);
      expect(d.getByRole("heading", { name: m.turnOn.title })).toBeVisible();
      expect(d.getByText(m.turnOn.body.daily.replace("{{email}}", alice.email))).toBeVisible();
      const field = d.getByLabelText(enGB.backups.password);
      expect(field).toHaveAttribute("type", "password");
      await u.type(field, PASSWORD);
      await u.click(d.getByRole("button", { name: m.turnOn.submit }));

      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(w.puts).toEqual([
        { backup_alerts: true, backups_by_mail: "daily", current_password: PASSWORD },
      ]);
      expect(toastMock).toHaveBeenCalledTimes(1);
      expect(toastMock.mock.calls[0]![0]).toBe(m.turnOn.done);
      // The router drops the param a tick after the dialog unmounts.
      await waitFor(() => expect(view.param("mail")).toBeNull());
      expect(await mode()).toHaveTextContent(m.mode.daily);
      await waitFor(() => expect(view.client.getMutationCache().getAll()).toHaveLength(0));
      const everywhere =
        JSON.stringify(
          view.client
            .getQueryCache()
            .getAll()
            .map((q) => q.state),
        ) +
        JSON.stringify(toastMock.mock.calls) +
        (view.getByTestId("location").textContent ?? "") +
        document.documentElement.outerHTML;
      expect(everywhere).not.toContain(PASSWORD);
    });

    it("shows a wrong password under its field and leaves it off", async () => {
      const w = world();
      use(w);
      const u = user();
      renderApp("/settings/mail");

      await selectPick(u, await mode(), m.mode.weekly);
      const d = within(await screen.findByRole("dialog"));
      await u.type(d.getByLabelText(enGB.backups.password), "nope");
      await u.click(d.getByRole("button", { name: m.turnOn.submit }));

      expect(await d.findByText(enGB.errors.INVALID_CURRENT_PASSWORD)).toBeVisible();
      expect(w.mail.backups_by_mail).toBe("off");
      expect(toastMock).not.toHaveBeenCalled();
    });

    it.each([
      ["BACKUPS_BY_MAIL_NEEDS_PASSPHRASE" as const, 409],
      ["MAIL_NOT_ENABLED" as const, 409],
      ["BACKUP_OFFSITE_SETTINGS_UNREADABLE" as const, 409],
    ])("words a refused turn-on with %s above the footer", async (code, status) => {
      use(world({ answer: { code, status } }));
      const u = user();
      renderApp("/settings/mail");

      await selectPick(u, await mode(), m.mode.daily);
      const d = within(await screen.findByRole("dialog"));
      await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);
      await u.click(d.getByRole("button", { name: m.turnOn.submit }));

      expect(await d.findByRole("alert")).toHaveTextContent(enGB.errors[code]);
    });

    it("closes the dialog with the mode still off", async () => {
      const w = world();
      use(w);
      const u = user();
      const view = renderApp("/settings/mail");

      await selectPick(u, await mode(), m.mode.daily);
      await u.click(
        within(await screen.findByRole("dialog")).getByRole("button", { name: enGB.dialog.close }),
      );

      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await waitFor(() => expect(view.param("mail")).toBeNull());
      expect(await mode()).toHaveTextContent(m.mode.off);
      expect(w.puts).toHaveLength(0);
    });

    it("drops a link to a turn-on that has nothing to do", async () => {
      use(world({ mail: { backup_alerts: true, backups_by_mail: "daily" } }));
      const view = renderApp("/settings/mail?mail=weekly");

      await mode();
      await waitFor(() => expect(view.param("mail")).toBeNull());
      expect(screen.queryByRole("dialog")).toBeNull();
    });

    it("switches daily to weekly, and either to off, with no password", async () => {
      const w = world({ mail: { backup_alerts: true, backups_by_mail: "daily" } });
      use(w);
      const u = user();
      renderApp("/settings/mail");

      await selectPick(u, await mode(), m.mode.weekly);
      await waitFor(() => expect(w.puts).toHaveLength(1));
      expect(w.puts[0]).toEqual({ backup_alerts: true, backups_by_mail: "weekly" });
      await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));

      await selectPick(u, await mode(), m.mode.off);
      await waitFor(() => expect(w.puts).toHaveLength(2));
      expect(w.puts[1]).toEqual({ backup_alerts: true, backups_by_mail: "off" });
      expect(screen.queryByRole("dialog")).toBeNull();
    });

    it("rolls a failed switch back with an error toast", async () => {
      const w = world({
        mail: { backup_alerts: true, backups_by_mail: "daily" },
        answer: { code: "INTERNAL", status: 500 },
      });
      use(w);
      const u = user();
      renderApp("/settings/mail");

      await selectPick(u, await mode(), m.mode.weekly);

      await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
      await waitFor(async () => expect(await mode()).toHaveTextContent(m.mode.daily));
    });

    it("offers only Off while no Backup passphrase is set, and links to where to set one", async () => {
      use(world({ passphrase: { set: false, key_generation: 0 } }));
      const u = user();
      renderApp("/settings/mail");

      await u.click(await mode());
      expect(await screen.findByRole("option", { name: m.mode.off })).toBeVisible();
      expect(screen.getByRole("option", { name: m.mode.daily })).toHaveAttribute(
        "aria-disabled",
        "true",
      );
      expect(screen.getByRole("option", { name: m.mode.weekly })).toHaveAttribute(
        "aria-disabled",
        "true",
      );
      await u.keyboard("{Escape}");
      expect(screen.getByText(m.noPassphrase, { exact: false })).toBeVisible();
      expect(screen.getByRole("link", { name: m.passphraseLink })).toHaveAttribute(
        "href",
        "/settings/backups",
      );
    });

    it("does not disable the choices while it cannot tell, and does not show the link when one is set", async () => {
      use(world());
      const u = user();
      renderApp("/settings/mail");

      await u.click(await mode());
      expect(await screen.findByRole("option", { name: m.mode.daily })).not.toHaveAttribute(
        "aria-disabled",
        "true",
      );
      await u.keyboard("{Escape}");
      expect(screen.queryByRole("link", { name: m.passphraseLink })).toBeNull();
    });
  });

  describe("the marks", () => {
    it("says when the last Backup was mailed, in the Member's own zone", async () => {
      use(
        world({
          mail: {
            backup_alerts: true,
            backups_by_mail: "daily",
            last_mailed_at: "2026-12-20T08:30:00.000Z",
          },
        }),
      );
      renderApp("/settings/mail");

      // Asia/Jakarta is UTC+7.
      expect(
        await screen.findByText(m.lastMailed.replace("{{time}}", "20 December 2026, 15:30")),
      ).toBeVisible();
    });

    it.each(Object.keys(m.failure.reason))("words the failure code %s", async (code) => {
      use(
        world({
          mail: {
            backup_alerts: true,
            backups_by_mail: "daily",
            last_failure: { code, at: "2026-12-20T08:30:00.000Z" },
          },
        }),
      );
      renderApp("/settings/mail");

      const line = await screen.findByText(
        m.failure.line
          .replace("{{time}}", "20 December 2026, 15:30")
          .replace("{{reason}}", m.failure.reason[code as keyof typeof m.failure.reason]),
      );
      expect(line).toBeVisible();
      // A failure is information, never an alert.
      expect(line).not.toHaveAttribute("role", "alert");
    });

    it("reads a code it does not know as the general failure", async () => {
      use(
        world({
          mail: {
            backup_alerts: true,
            backups_by_mail: "daily",
            last_failure: { code: "a_code_from_the_future", at: "2026-12-20T08:30:00.000Z" },
          },
        }),
      );
      renderApp("/settings/mail");

      expect(
        await screen.findByText(
          m.failure.line
            .replace("{{time}}", "20 December 2026, 15:30")
            .replace("{{reason}}", m.failure.reason.unknown),
        ),
      ).toBeVisible();
    });
  });

  describe("Send a Backup now", () => {
    const sendButton = () => screen.findByRole("button", { name: m.send.button });

    async function submit(u: ReturnType<typeof user>, password = PASSWORD) {
      await u.click(await sendButton());
      const d = within(await screen.findByRole("dialog"));
      await u.type(d.getByLabelText(enGB.backups.password), password);
      await u.click(d.getByRole("button", { name: m.send.submit }));
      return d;
    }

    function hold(w: World) {
      let release!: () => void;
      w.held = new Promise<void>((r) => (release = r));
      return () => release();
    }

    it.each(["off", "daily", "weekly"] as const)("is offered with frequency %s", async (v) => {
      use(world({ mail: { backup_alerts: true, backups_by_mail: v } }));
      renderApp("/settings/mail");

      expect(await sendButton()).toBeEnabled();
    });

    it("is disabled with no Backup passphrase, with only the hint already there", async () => {
      use(world({ passphrase: { set: false, key_generation: 0 } }));
      renderApp("/settings/mail");

      await waitFor(async () => expect(await sendButton()).toBeDisabled());
      expect(screen.getAllByRole("link", { name: m.passphraseLink })).toHaveLength(1);
    });

    it("is enabled while it cannot tell whether a passphrase is set", async () => {
      use(world());
      server.use(
        http.get("/api/backups/passphrase", async () => {
          await delay("infinite");
          return new HttpResponse();
        }),
      );
      renderApp("/settings/mail");

      expect(await sendButton()).toBeEnabled();
    });

    it("opens by URL, naming the address", async () => {
      use(world());
      const view = renderApp("/settings/mail?mail=now");

      const d = within(await screen.findByRole("dialog"));
      expect(d.getByRole("heading", { name: m.send.title })).toBeVisible();
      expect(d.getByText(m.send.body.replace("{{email}}", alice.email))).toBeVisible();
      expect(d.queryByText(m.send.wait)).toBeNull();
      expect(view.param("mail")).toBe("now");
    });

    it("drops the link when no passphrase is set", async () => {
      use(world({ passphrase: { set: false, key_generation: 0 } }));
      const view = renderApp("/settings/mail?mail=now");

      await mode();
      await waitFor(() => expect(view.param("mail")).toBeNull());
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    });

    it("mails it: one toast, the cache updated, the password kept nowhere", async () => {
      const w = world();
      use(w);
      const u = user();
      const view = renderApp("/settings/mail");

      await submit(u);

      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await waitFor(() => expect(view.param("mail")).toBeNull());
      expect(w.sends).toEqual([{ current_password: PASSWORD }]);
      expect(toastMock).toHaveBeenCalledTimes(1);
      expect(toastMock.mock.calls[0]![0]).toBe(m.send.done);
      expect(
        await screen.findByText(m.lastMailed.replace("{{time}}", "26 December 2026, 09:00")),
      ).toBeVisible();
      expect(view.client.getQueryData(["my-mail"])).toEqual(w.mail);
      await waitFor(() => expect(view.client.getMutationCache().getAll()).toHaveLength(0));
      const everywhere =
        JSON.stringify(
          view.client
            .getQueryCache()
            .getAll()
            .map((q) => q.state),
        ) +
        JSON.stringify(toastMock.mock.calls) +
        (view.getByTestId("location").textContent ?? "") +
        document.documentElement.outerHTML;
      expect(everywhere).not.toContain(PASSWORD);
    });

    it("says so when the Backup was too large to attach", async () => {
      use(world({ attached: false }));
      const u = user();
      renderApp("/settings/mail");

      await submit(u);

      await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
      expect(toastMock.mock.calls[0]![0]).toBe(m.send.doneNotAttached);
    });

    it("shows a wrong password under its field", async () => {
      use(world());
      const u = user();
      renderApp("/settings/mail");

      const d = await submit(u, "nope");

      expect(await d.findByRole("alert")).toHaveTextContent(enGB.errors.INVALID_CURRENT_PASSWORD);
      expect(d.getByLabelText(enGB.backups.password)).toHaveAccessibleDescription(
        enGB.errors.INVALID_CURRENT_PASSWORD,
      );
      expect(toastMock).not.toHaveBeenCalled();
    });

    const tooSoon = enGB.errors.SEND_NOW_TOO_SOON_other;
    const failed = (reason: keyof typeof m.failure.reason) =>
      enGB.errors.SEND_NOW_FAILED.replace("{{reason}}", m.failure.reason[reason]);

    it.each<[string, Fail, () => string]>([
      [
        "no passphrase",
        { code: "SEND_NOW_NEEDS_PASSPHRASE", status: 409 },
        () => enGB.errors.SEND_NOW_NEEDS_PASSPHRASE,
      ],
      [
        "no Backup",
        { code: "SEND_NOW_NO_BACKUP", status: 409 },
        () => enGB.errors.SEND_NOW_NO_BACKUP,
      ],
      [
        "too soon, with the wait in minutes, rounded up",
        { code: "SEND_NOW_TOO_SOON", status: 429, retryAfter: 90 },
        () => tooSoon.replace("{{count}}", "2"),
      ],
      [
        "too soon, with no wait",
        { code: "SEND_NOW_TOO_SOON", status: 429 },
        () => enGB.errors.SEND_NOW_TOO_SOON_soon,
      ],
      [
        "in progress",
        { code: "SEND_NOW_IN_PROGRESS", status: 409 },
        () => enGB.errors.SEND_NOW_IN_PROGRESS,
      ],
      [
        "failed for a known reason",
        { code: "SEND_NOW_FAILED", status: 502, args: { reason: "dial" } },
        () => failed("dial"),
      ],
      [
        "failed for a reason it does not know",
        { code: "SEND_NOW_FAILED", status: 502, args: { reason: "from_the_future" } },
        () => failed("unknown"),
      ],
    ])("words a refusal above the footer: %s", async (_, answer, text) => {
      use(world({ sendAnswer: answer }));
      const u = user();
      renderApp("/settings/mail");

      const d = await submit(u);

      expect(await d.findByRole("alert")).toHaveTextContent(text());
      expect(d.getByLabelText(enGB.backups.password)).not.toHaveAccessibleDescription();
      expect(toastMock).not.toHaveBeenCalled();
      expect(d.queryAllByRole("link")).toHaveLength(answer.code === "SEND_NOW_NO_BACKUP" ? 1 : 0);
    });

    it("links to the Backups page, to take one, when there is no Backup", async () => {
      use(world({ sendAnswer: { code: "SEND_NOW_NO_BACKUP", status: 409 } }));
      const u = user();
      const view = renderApp("/settings/mail");
      const d = await submit(u);

      const link = await d.findByRole("link", { name: enGB.backups.take });
      expect(link).toHaveAttribute("href", "/settings/backups");
      await u.click(link);

      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(await screen.findByRole("button", { name: enGB.backups.take })).toBeInTheDocument();
      // Back is the Mail page, not a dialog with nothing left to say.
      void view.navigate(-1);
      expect(await sendButton()).toBeInTheDocument();
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(view.param("mail")).toBeNull();
    });

    it("sends once, never retrying, and reads the new last failure", async () => {
      const w = world({
        sendAnswer: { code: "SEND_NOW_FAILED", status: 502, args: { reason: "auth" } },
      });
      use(w);
      const u = user();
      // The app's own client, with its default retries.
      renderApp("/settings/mail", createQueryClient());

      await submit(u);

      expect(
        await screen.findByText(
          m.failure.line
            .replace("{{time}}", "26 December 2026, 08:00")
            .replace("{{reason}}", m.failure.reason.auth),
        ),
      ).toBeInTheDocument();
      expect(w.sends).toHaveLength(1);
    });

    it("stays up while sending: not closed, not lost to Back, sent once", async () => {
      const w = world();
      use(w);
      const release = hold(w);
      const u = user();
      const view = renderApp("/settings/mail");

      const d = await submit(u);

      expect(await d.findByText(m.send.wait)).toBeVisible();
      expect(d.getByText(m.send.wait).closest('[role="status"]')).not.toBeNull();
      const pending = d.getByRole("button", { name: m.send.submitting });
      expect(pending).toBeDisabled();
      await u.click(pending);
      await u.type(d.getByLabelText(enGB.backups.password), "{Enter}");
      await u.click(d.getByRole("button", { name: enGB.dialog.close }));
      await u.keyboard("{Escape}");
      expect(screen.getByRole("dialog")).toBeVisible();

      void view.navigate(-1);
      await waitFor(() => expect(view.param("mail")).toBeNull());
      expect(screen.getByRole("dialog")).toBeVisible();
      expect(w.sends).toHaveLength(1);

      release();
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      expect(toastMock).toHaveBeenCalledTimes(1);
      expect(w.sends).toHaveLength(1);
    });

    it("sends even while the browser says it is offline, so no paused request holds the password", async () => {
      const w = world();
      use(w);
      const u = user();
      renderApp("/settings/mail");
      await u.click(await sendButton());
      const d = within(await screen.findByRole("dialog"));
      await u.type(d.getByLabelText(enGB.backups.password), PASSWORD);

      onlineManager.setOnline(false);
      try {
        await u.click(d.getByRole("button", { name: m.send.submit }));
        await waitFor(() => expect(w.sends).toHaveLength(1));
        await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      } finally {
        onlineManager.setOnline(true);
      }
    });
  });

  it.each(["no_passphrase", "settings_unreadable", "backup_not_prepared"])(
    "has its own words for the failure %s, in both languages",
    (code) => {
      expect(m.failure.reason).toHaveProperty(code);
      expect(idID.mail.failure.reason).toHaveProperty(code);
    },
  );

  it("words the page in id-ID too, with the same reasons", () => {
    expect(Object.keys(idID.mail.failure.reason).sort()).toEqual(
      Object.keys(m.failure.reason).sort(),
    );
    expect(idID.errors.MAIL_NOT_ENABLED).toBeTruthy();
  });
});

describe("a lost answer on the mail settings (#425, #435)", () => {
  afterEach(() => vi.useRealTimers());

  const hows: How[] = ["dropped", "proxy", "limit"];

  it.each(hows)(
    "says a change of the alerts is not known after %s, and reads again",
    async (how) => {
      const w = world();
      use(w);
      server.use(lostRoute("put", "/api/me/mail", how));
      renderApp("/settings/mail");

      const box = await alerts();
      // What Afloat holds once the lost write has gone through.
      w.mail = { ...w.mail, backup_alerts: false };
      await press(box, how, 20_000);

      await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
      expect(toastMock.error.mock.calls[0]![0]).toBe(unsure["en-GB"]);
      await waitFor(async () => expect(await alerts()).not.toBeChecked());
    },
  );

  it("says a change of the frequency is not known, and reads again", async () => {
    const w = world({ mail: { backup_alerts: true, backups_by_mail: "daily" } });
    use(w);
    server.use(lostRoute("put", "/api/me/mail", "dropped"));
    const u = user();
    renderApp("/settings/mail");

    const trigger = await mode();
    w.mail = { ...w.mail, backups_by_mail: "weekly" };
    await selectPick(u, trigger, m.mode.weekly);

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(unsure["en-GB"]);
    await waitFor(async () => expect(await mode()).toHaveTextContent(m.mode.weekly));
  });

  it.each(hows)("says a turn-on is not known after %s, with the dialog still up", async (how) => {
    const w = world();
    use(w);
    server.use(lostRoute("put", "/api/me/mail", how));
    const u = user();
    renderApp("/settings/mail?mail=daily");

    const dialog = within(await screen.findByRole("dialog", { name: m.turnOn.title }));
    await u.type(dialog.getByLabelText(enGB.backups.password), PASSWORD);
    w.mail = { ...w.mail, backups_by_mail: "daily" };
    const gets = w.gets;
    await press(dialog.getByRole("button", { name: m.turnOn.submit }), how, 20_000);

    expect(await dialog.findByText(unsure["en-GB"])).toBeVisible();
    await waitFor(() => expect(w.gets).toBeGreaterThan(gets));
    expect(dialog.getByText(unsure["en-GB"])).toBeVisible();
  });

  it.each(hows)("says a send is not known after %s, and reads the marks again", async (how) => {
    const w = world();
    use(w);
    server.use(lostRoute("post", "/api/me/mail/send-now", how));
    const u = user();
    renderApp("/settings/mail?mail=now");

    const dialog = within(await screen.findByRole("dialog", { name: m.send.title }));
    await u.type(dialog.getByLabelText(enGB.backups.password), PASSWORD);
    w.mail = { ...w.mail, last_mailed_at: "2026-12-26T02:00:00.000Z" };
    await press(dialog.getByRole("button", { name: m.send.submit }), how, 15 * 60_000);

    expect(await dialog.findByText(unsureSend["en-GB"])).toBeVisible();
    expect(screen.queryByText(unsure["en-GB"])).toBeNull();
    expect(await screen.findByText(/^Last mailed to you/)).toBeInTheDocument();
  });

  it("is still waiting for a send after 6 minutes, longer than the server takes", async () => {
    use(world());
    server.use(lostRoute("post", "/api/me/mail/send-now", "limit"));
    const u = user();
    renderApp("/settings/mail?mail=now");

    const dialog = within(await screen.findByRole("dialog", { name: m.send.title }));
    await u.type(dialog.getByLabelText(enGB.backups.password), PASSWORD);
    await press(dialog.getByRole("button", { name: m.send.submit }), "limit", 6 * 60_000);

    expect(dialog.getByRole("button", { name: m.send.submitting })).toBeDisabled();
    expect(screen.queryByText(unsureSend["en-GB"])).toBeNull();
  });

  // A read that fails would swap the page for its error state, dialog and all.
  it("keeps the dialog and its words while Afloat stays out of reach", async () => {
    const w = world();
    use(w);
    const u = user();
    const view = renderApp("/settings/mail?mail=daily");

    const dialog = within(await screen.findByRole("dialog", { name: m.turnOn.title }));
    await u.type(dialog.getByLabelText(enGB.backups.password), PASSWORD);
    server.use(
      lostRoute("put", "/api/me/mail", "dropped"),
      lostRoute("put", "/api/me", "dropped"),
      http.get("/api/me", () => HttpResponse.error()),
      http.get("/api/me/mail", () => HttpResponse.error()),
    );
    await u.click(dialog.getByRole("button", { name: m.turnOn.submit }));

    expect(await dialog.findByText(unsure["en-GB"])).toBeVisible();
    // The stored settings are only marked stale, to be read on a later visit.
    await waitFor(() => expect(view.client.getQueryState(["my-mail"])?.isInvalidated).toBe(true));
    expect(view.client.getQueryState(["my-mail"])?.status).toBe("success");
    expect(dialog.getByText(unsure["en-GB"])).toBeVisible();
  });
});
