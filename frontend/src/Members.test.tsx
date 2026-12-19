import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toast } from "sonner";
import { http, HttpResponse } from "msw";
import { alice, defaultHandlers, envelope, server, type State } from "@/test/server";
import { renderApp } from "@/test/render";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";

vi.mock("sonner", async () => (await import("@/test/sonnerMock")).sonnerMock());

const toastMock = vi.mocked(toast);
const m = enGB.members;
// Obviously low-entropy, so a secret scanner has nothing to flag.
const TOKEN = "invite-test-token-".padEnd(43, "x");
const bob = { id: "0192f0a0-0000-7000-8000-0000000000b2", user_display_name: "Bob" };
const pending = (n: number, email: string) => ({
  id: `0192f0a0-0000-7000-8000-00000000c00${n}`,
  invited_email: email,
  created_at: "2026-11-24T03:00:00Z",
  expires_at: "2026-11-27T03:00:00Z",
});
const signedIn = (extra: Partial<State> = {}): State => ({
  signedIn: true,
  me: alice,
  inviteToken: TOKEN,
  ...extra,
});

beforeEach(() => {
  vi.clearAllMocks();
});

async function section() {
  return within(await screen.findByRole("region", { name: m.title }));
}

async function invite(user: ReturnType<typeof userEvent.setup>, email: string) {
  await user.click(await screen.findByRole("button", { name: m.invite }));
  const dialog = await screen.findByRole("dialog", { name: m.inviteHeading });
  await user.type(within(dialog).getByLabelText(enGB.fields.invitedEmail), email);
  await user.click(within(dialog).getByRole("button", { name: m.submit }));
  return dialog;
}

describe("the Members section", () => {
  it("lists the Users with the caller marked as text, and the pending invitations", async () => {
    server.use(
      ...defaultHandlers(
        signedIn({
          users: [{ id: alice.id, user_display_name: "Alice" }, bob],
          pendingInvitations: [pending(1, "carol@example.com")],
        }),
      ),
    );
    renderApp("/settings/members");

    const members = await section();
    const items = await members.findAllByRole("listitem");
    expect(items.map((i) => i.textContent)).toEqual([
      "Alice (you)",
      "Bob",
      "carol@example.comRevoke",
    ]);
    // A member row is not a control.
    expect(within(items[0]!).queryByRole("button")).toBeNull();
    expect(members.getByRole("heading", { level: 3, name: m.pendingHeading })).toBeVisible();
    expect(
      members.getByRole("button", { name: "Revoke the invitation for carol@example.com" }),
    ).toBeVisible();
  });

  it("shows for a one-User Household, with its empty sentence", async () => {
    server.use(...defaultHandlers(signedIn()));
    renderApp("/settings/members");

    const members = await section();
    expect(await members.findByText(m.noPending)).toBeVisible();
    expect(members.getByText("Alice")).toBeVisible();
    expect(members.getByRole("button", { name: m.invite })).toBeVisible();
  });

  it("invites: shows the link once, composed from the origin and the route, token in the fragment only", async () => {
    const user = userEvent.setup();
    const state = signedIn();
    server.use(...defaultHandlers(state));
    const view = renderApp("/settings/members");

    const dialog = await invite(user, "Dana@Example.com");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(dialog).not.toBeInTheDocument();
    expect(state.invitationPosts).toEqual([{ invited_email: "Dana@Example.com" }]);

    const link = await screen.findByRole("textbox", { name: m.linkLabel });
    expect(link).toHaveAttribute("readonly");
    const url = new URL((link as HTMLInputElement).value);
    expect(url.origin).toBe(window.location.origin);
    expect(url.pathname).toBe("/join");
    expect(url.search).toBe("");
    expect(url.hash).toBe(`#${TOKEN}`);
    expect(screen.getByText("Link for dana@example.com")).toBeVisible();
    expect(screen.getByText(m.linkNote)).toBeVisible();
    // The token is in neither the location nor the cache.
    expect(view.getByTestId("location").textContent).not.toContain(TOKEN);
    expect(
      JSON.stringify(
        view.client
          .getMutationCache()
          .getAll()
          .map((x) => x.state.data),
      ),
    ).toBe("[]");

    // One plain toast, and the list shows the new address.
    expect(toastMock).toHaveBeenCalledTimes(1);
    expect(toastMock.mock.calls[0]![0]).toBe(m.created);
    const members = await section();
    expect(await members.findByRole("button", { name: /dana@example\.com/ })).toBeVisible();
  });

  it("Copy writes the link to the clipboard", async () => {
    const user = userEvent.setup();
    server.use(...defaultHandlers(signedIn()));
    renderApp("/settings/members");

    await invite(user, "dana@example.com");
    const link = (await screen.findByRole("textbox", { name: m.linkLabel })) as HTMLInputElement;
    await user.click(screen.getByRole("button", { name: m.copy }));

    expect(await navigator.clipboard.readText()).toBe(link.value);
    expect(await screen.findByRole("button", { name: m.copied })).toBeVisible();
  });

  it("does not show the link again once dismissed", async () => {
    const user = userEvent.setup();
    server.use(...defaultHandlers(signedIn()));
    renderApp("/settings/members");

    await invite(user, "dana@example.com");
    await screen.findByRole("textbox", { name: m.linkLabel });
    await user.click(screen.getByRole("button", { name: m.dismiss }));
    expect(screen.queryByRole("textbox", { name: m.linkLabel })).toBeNull();
  });

  it("is gone, and never stored or logged, after Settings, Home, Settings", async () => {
    const user = userEvent.setup();
    server.use(...defaultHandlers(signedIn()));
    const setItem = vi.spyOn(Storage.prototype, "setItem");
    const logs = (["log", "info", "warn", "error", "debug"] as const).map((k) =>
      vi.spyOn(console, k),
    );
    renderApp("/settings/members");

    await invite(user, "dana@example.com");
    await screen.findByRole("textbox", { name: m.linkLabel });
    await user.click(screen.getByRole("link", { name: "Home" }));
    await screen.findByRole("heading", { level: 1, name: "Home" });
    await user.click(screen.getByRole("link", { name: "Settings" }));
    await user.click(await screen.findByRole("link", { name: /^Members/ }));
    await section();
    await screen.findByText("dana@example.com");

    expect(screen.queryByRole("textbox", { name: m.linkLabel })).toBeNull();
    const seen = JSON.stringify([setItem, ...logs].map((spy) => spy.mock.calls));
    expect(seen).not.toContain(TOKEN);
    vi.restoreAllMocks();
  });

  it("moves focus to the card's Copy button after a create", async () => {
    const user = userEvent.setup();
    server.use(...defaultHandlers(signedIn()));
    renderApp("/settings/members");

    await invite(user, "dana@example.com");
    const copy = await screen.findByRole("button", { name: m.copy });
    await waitFor(() => expect(copy).toHaveFocus());
  });

  it("drops the card when its invitation is revoked", async () => {
    const user = userEvent.setup();
    server.use(...defaultHandlers(signedIn()));
    renderApp("/settings/members");

    await invite(user, "dana@example.com");
    await screen.findByRole("textbox", { name: m.linkLabel });
    await user.click(
      await screen.findByRole("button", { name: "Revoke the invitation for dana@example.com" }),
    );
    await waitFor(() => expect(screen.queryByRole("textbox", { name: m.linkLabel })).toBeNull());
  });

  it("drops the card when its invitation is no longer pending (someone joined)", async () => {
    const user = userEvent.setup();
    const state = signedIn();
    server.use(...defaultHandlers(state));
    const view = renderApp("/settings/members");

    await invite(user, "dana@example.com");
    await screen.findByRole("textbox", { name: m.linkLabel });
    state.pendingInvitations = [];
    await view.client.invalidateQueries({ queryKey: ["invitations"] });
    await waitFor(() => expect(screen.queryByRole("textbox", { name: m.linkLabel })).toBeNull());
  });

  it("keeps the card when the list fails to refetch", async () => {
    const user = userEvent.setup();
    const state = signedIn();
    server.use(...defaultHandlers(state));
    const view = renderApp("/settings/members");

    await invite(user, "dana@example.com");
    await screen.findByRole("textbox", { name: m.linkLabel });
    server.use(
      http.get("/api/invitations", () => HttpResponse.json(envelope("INTERNAL"), { status: 500 })),
    );
    await view.client.invalidateQueries({ queryKey: ["invitations"] });
    const members = await section();
    await members.findByRole("alert");
    expect(screen.getByRole("textbox", { name: m.linkLabel })).toBeVisible();
  });

  it("an outside tap closes the dialog", async () => {
    const user = userEvent.setup();
    server.use(...defaultHandlers(signedIn()));
    renderApp("/settings/members?new=invitation");

    await screen.findByRole("dialog", { name: m.inviteHeading });
    await user.click(document.querySelector('[data-slot="dialog-overlay"]')!);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("shows EMAIL_TAKEN inline and keeps the dialog open", async () => {
    const user = userEvent.setup();
    server.use(...defaultHandlers(signedIn({ inviteFails: { status: 409, code: "EMAIL_TAKEN" } })));
    renderApp("/settings/members");

    const dialog = await invite(user, "bob@example.com");
    const field = within(dialog).getByLabelText(enGB.fields.invitedEmail);
    expect(await within(dialog).findByText(m.emailTaken)).toBeVisible();
    expect(field).toHaveAccessibleDescription(m.emailTaken);
    expect(toastMock).not.toHaveBeenCalled();
  });

  it("shows VALIDATION on invited_email under the field", async () => {
    const user = userEvent.setup();
    server.use(
      ...defaultHandlers(
        signedIn({
          inviteFails: { status: 400, code: "VALIDATION", args: { field: "invited_email" } },
        }),
      ),
    );
    renderApp("/settings/members");

    const dialog = await invite(user, "nonsense");
    expect(
      await within(dialog).findByText(
        enGB.errors.VALIDATION.replace("{{field}}", enGB.fieldNames.invited_email),
      ),
    ).toBeVisible();
  });

  it("a blank address sends no request", async () => {
    const user = userEvent.setup();
    const state = signedIn();
    server.use(...defaultHandlers(state));
    renderApp("/settings/members");

    await user.click(await screen.findByRole("button", { name: m.invite }));
    const dialog = await screen.findByRole("dialog", { name: m.inviteHeading });
    await user.click(within(dialog).getByRole("button", { name: m.submit }));
    expect(await within(dialog).findByText(m.emailRequired)).toBeVisible();
    expect(state.invitationPosts).toBeUndefined();
  });
});

describe("revoking", () => {
  it("removes the row with one plain toast naming the address, and no Undo", async () => {
    const user = userEvent.setup();
    const state = signedIn({ pendingInvitations: [pending(1, "carol@example.com")] });
    server.use(...defaultHandlers(state));
    renderApp("/settings/members");

    await user.click(
      await screen.findByRole("button", { name: "Revoke the invitation for carol@example.com" }),
    );

    await waitFor(() => expect(screen.queryByText("carol@example.com")).toBeNull());
    expect(state.invitationRevokes).toEqual([pending(1, "").id]);
    expect(toastMock).toHaveBeenCalledTimes(1);
    expect(toastMock.mock.calls[0]![0]).toBe("Revoked the invitation for carol@example.com.");
    expect(toastMock.mock.calls[0]![1]).not.toHaveProperty("action");
    expect(await screen.findByText(m.noPending)).toBeVisible();
  });

  it("raises the error toast when a revoke fails for another reason", async () => {
    const user = userEvent.setup();
    server.use(
      http.delete("/api/invitations/:id", () =>
        HttpResponse.json(envelope("INTERNAL"), { status: 500 }),
      ),
      ...defaultHandlers(signedIn({ pendingInvitations: [pending(1, "carol@example.com")] })),
    );
    renderApp("/settings/members");

    await user.click(
      await screen.findByRole("button", { name: "Revoke the invitation for carol@example.com" }),
    );

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(enGB.errors.INTERNAL);
    expect(screen.getByText("carol@example.com")).toBeVisible();
  });

  it("a 404 means already gone: both lists refetch and no error toast is raised", async () => {
    const user = userEvent.setup();
    const state = signedIn({ pendingInvitations: [pending(1, "carol@example.com")] });
    let userReads = 0;
    // Overrides first: the first matching handler answers.
    server.use(
      http.get("/api/users", () => {
        userReads++;
        return HttpResponse.json({ items: [{ id: alice.id, user_display_name: "Alice" }] });
      }),
      http.delete("/api/invitations/:id", () => {
        // Someone else revoked it first.
        state.pendingInvitations = [];
        return HttpResponse.json(envelope("NOT_FOUND"), { status: 404 });
      }),
      ...defaultHandlers(state),
    );
    renderApp("/settings/members");

    await user.click(
      await screen.findByRole("button", { name: "Revoke the invitation for carol@example.com" }),
    );

    await waitFor(() => expect(screen.queryByText("carol@example.com")).toBeNull());
    await waitFor(() => expect(userReads).toBeGreaterThan(1));
    expect(toastMock.error).not.toHaveBeenCalled();
    expect(toastMock).not.toHaveBeenCalled();
  });
});

describe("when a list fails", () => {
  it("shows the section's ErrorState and still renders the page's title and way back", async () => {
    server.use(
      http.get("/api/invitations", () => HttpResponse.json(envelope("INTERNAL"), { status: 500 })),
      ...defaultHandlers(signedIn()),
    );
    renderApp("/settings/members");

    const members = await section();
    expect(await members.findByRole("alert")).toHaveTextContent(enGB.errors.INTERNAL);
    expect(members.getByRole("button", { name: enGB.app.retry })).toBeVisible();
    expect(screen.getByRole("heading", { level: 1, name: "Members" })).toBeVisible();
    expect(
      within(screen.getByRole("main")).getByRole("link", { name: "Settings" }),
    ).toHaveAttribute("href", "/settings");
  });
});

describe("both locales", () => {
  it("words the section in Indonesian", async () => {
    const user = userEvent.setup();
    server.use(
      ...defaultHandlers(
        signedIn({
          me: { ...alice, locale: "id-ID" },
          pendingInvitations: [pending(1, "carol@example.com")],
        }),
      ),
    );
    renderApp("/settings/members");

    const members = within(await screen.findByRole("region", { name: idID.members.title }));
    expect(await members.findByText(idID.members.you)).toBeVisible();
    expect(members.getByRole("heading", { name: idID.members.pendingHeading })).toBeVisible();
    expect(
      members.getByRole("button", {
        name: idID.members.revokeFor.replace("{{email}}", "carol@example.com"),
      }),
    ).toBeVisible();
    await user.click(members.getByRole("button", { name: idID.members.invite }));
    expect(await screen.findByRole("dialog", { name: idID.members.inviteHeading })).toBeVisible();
  });
});
