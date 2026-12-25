import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { toast } from "sonner";
import type { components } from "@/api/schema.gen";
import { alice, defaultHandlers, envelope, server } from "@/test/server";
import { renderApp } from "@/test/render";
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

type Fail = { code: ErrorCode; status: number; args?: Record<string, unknown> };
type World = {
  mail: MailSettings;
  passphrase: BackupPassphrase;
  password: string;
  puts: SetBody[];
  gets: number;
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
  ...over,
});

const fail = (a: Fail) => HttpResponse.json(envelope(a.code, a.args), { status: a.status });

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

  it("says what the alerts cover and what always goes to every Member", async () => {
    use(world());
    renderApp("/settings/mail");
    expect(await screen.findByText(m.alerts.hint)).toBeVisible();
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

  it("words the page in id-ID too, with the same reasons", () => {
    expect(Object.keys(idID.mail.failure.reason).sort()).toEqual(
      Object.keys(m.failure.reason).sort(),
    );
    expect(idID.errors.MAIL_NOT_ENABLED).toBeTruthy();
  });
});
