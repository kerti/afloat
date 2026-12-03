import { describe, expect, it } from "vitest";
import { act, fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { alice, defaultHandlers, envelope, server, type State } from "@/test/server";
import { createQueryClient } from "@/api/queryClient";
import { renderApp } from "@/test/render";
import { i18n } from "@/i18n";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";

// Low-entropy on purpose: a realistic random string trips gitleaks' generic-api-key rule.
const TOKEN = "join-test-token-".padEnd(43, "x");
const preview = {
  household_display_name: "Putri Household",
  inviter_user_display_name: "Alice",
  invited_email: "dewi@example.com",
};
const fresh = (extra: Partial<State> = {}): State => ({
  signedIn: false,
  me: alice,
  invitations: { [TOKEN]: preview },
  ...extra,
});
const submitLabel = () => i18n.t("join.submit", { household: preview.household_display_name });
const link = `/join#${TOKEN}`;

// Every URL and Referer the page asks for, to prove the token is in none.
function captureRequests() {
  const seen: { url: string; referrer: string }[] = [];
  const handler = ({ request }: { request: Request }) =>
    seen.push({ url: request.url, referrer: request.referrer });
  server.events.on("request:start", handler);
  return {
    seen,
    stop: () => server.events.removeListener("request:start", handler),
  };
}

async function fill(
  user: ReturnType<typeof userEvent.setup>,
  name = "  Dewi Putri ",
  pw = "kucing oranye di atap",
) {
  if (name)
    await user.type(await screen.findByLabelText(enGB.fields.userDisplayNameRequired), name);
  await user.type(screen.getByLabelText("Password"), pw);
}

describe("the invitee's page", () => {
  it("joins end to end: lookup, one POST, /me refetched, Home with replace", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    const { navigate } = renderApp(link);

    expect(
      await screen.findByRole("heading", {
        name: i18n.t("join.heading", { household: "Putri Household" }),
      }),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        i18n.t("join.invitedBy", { inviter: "Alice", household: "Putri Household" }),
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/Everyone in Putri Household sees all of its spending/),
    ).toBeInTheDocument();
    await fill(user);
    await user.click(screen.getByRole("button", { name: submitLabel() }));

    expect(await screen.findByRole("heading", { name: "Home" })).toBeInTheDocument();
    // No email, no household: the Invitation decides both. The name as typed.
    expect(state.joins).toEqual([
      {
        token: TOKEN,
        user_display_name: "  Dewi Putri ",
        password: "kucing oranye di atap",
        locale: i18n.language,
      },
    ]);
    // replace: the entry that held the token is gone, and Back does not bring it back.
    expect(screen.getByTestId("location")).toHaveTextContent(/^\/$/);
    act(() => navigate(-1));
    expect(screen.getByTestId("location")).not.toHaveTextContent(TOKEN);
  });

  it("shows the address read-only and the name required, without 'optional'", async () => {
    server.use(...defaultHandlers(fresh()));
    renderApp(link);
    const email = await screen.findByLabelText("Email");
    expect(email).toHaveValue("dewi@example.com");
    expect(email).toHaveAttribute("readonly");
    const name = screen.getByLabelText("Your name");
    expect(name).toBeRequired();
    expect(screen.queryByLabelText(/optional/)).not.toBeInTheDocument();
  });

  it("is the dead-link state, with no request, when the hash has no token", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const cap = captureRequests();
    renderApp("/join");
    expect(await screen.findByText(enGB.errors.INVITATION_NO_LONGER_VALID)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/login");
    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
    expect(state.lookups).toBeUndefined();
    cap.stop();
    expect(cap.seen.some((r) => r.url.includes("/invitations/lookup"))).toBe(false);
  });

  it("is the dead-link state for a link the server no longer knows, and asks only once", async () => {
    const state = fresh({ invitations: {} });
    server.use(...defaultHandlers(state));
    // The production defaults: only the hook's own retry: false keeps a 409
    // from being asked three more times.
    renderApp(link, createQueryClient());
    expect(await screen.findByText(enGB.errors.INVITATION_NO_LONGER_VALID)).toBeInTheDocument();
    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
    await new Promise((r) => setTimeout(r, 50));
    // retry: false, so a 409 is an answer and not three more asks.
    expect(state.lookups).toHaveLength(1);
  });

  it("reads a VALIDATION on token as the same dead link", async () => {
    server.use(
      http.post("/api/invitations/lookup", () =>
        HttpResponse.json(envelope("VALIDATION", { field: "token", rule: "required" }), {
          status: 400,
        }),
      ),
      ...defaultHandlers(fresh()),
    );
    renderApp(link);
    expect(await screen.findByText(enGB.errors.INVITATION_NO_LONGER_VALID)).toBeInTheDocument();
  });

  it("shows a lookup failure other than a dead link with Try again", async () => {
    let calls = 0;
    server.use(
      http.post("/api/invitations/lookup", () => {
        calls++;
        return calls === 1
          ? HttpResponse.json(envelope("INTERNAL"), { status: 500 })
          : HttpResponse.json(preview);
      }),
      ...defaultHandlers(fresh()),
    );
    const user = userEvent.setup();
    renderApp(link);
    expect(await screen.findByText(enGB.errors.INTERNAL)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: enGB.app.retry }));
    expect(await screen.findByLabelText("Email")).toBeInTheDocument();
  });

  it("says a signed-in User already belongs to a Household, and asks nothing", async () => {
    const state = fresh({ signedIn: true });
    server.use(...defaultHandlers(state));
    renderApp(link);
    expect(await screen.findByText(enGB.join.alreadyMember)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: enGB.join.goHome })).toHaveAttribute("href", "/");
    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
    await new Promise((r) => setTimeout(r, 50));
    expect(state.lookups).toBeUndefined();
  });

  it("shows the register page's wording, and asks nothing, when local sign-in is off", async () => {
    const state = fresh();
    server.use(
      http.get("/api/auth/methods", () =>
        HttpResponse.json({ local: false, google: true, founding_open: true }),
      ),
      ...defaultHandlers(state),
    );
    renderApp(link);
    expect(await screen.findByText(enGB.register.unavailable)).toBeInTheDocument();
    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
    await new Promise((r) => setTimeout(r, 50));
    expect(state.lookups).toBeUndefined();
  });

  it("is not affected by founding being closed", async () => {
    server.use(...defaultHandlers(fresh({ foundingOpen: false })));
    renderApp(link);
    expect(await screen.findByLabelText("Password")).toBeInTheDocument();
    expect(screen.queryByText(/isn't accepting/)).not.toBeInTheDocument();
  });

  it("flips to the dead link when the Invitation dies between lookup and submit", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp(link);
    await fill(user);
    state.joinFails = { status: 409, code: "INVITATION_NO_LONGER_VALID" };
    await user.click(screen.getByRole("button", { name: submitLabel() }));
    expect(await screen.findByText(enGB.errors.INVITATION_NO_LONGER_VALID)).toBeInTheDocument();
    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
  });

  it("gives EMAIL_TAKEN its own state, naming the address, with no retry", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp(link);
    await fill(user);
    state.joinFails = { status: 409, code: "EMAIL_TAKEN" };
    await user.click(screen.getByRole("button", { name: submitLabel() }));
    expect(
      await screen.findByText(i18n.t("join.emailTaken", { email: "dewi@example.com" })),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/login");
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Password")).not.toBeInTheDocument();
  });

  it("shows WEAK_PASSWORD under the password field, and typing clears it", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp(link);
    await fill(user);
    state.joinFails = { status: 400, code: "WEAK_PASSWORD", args: { reason: "breached" } };
    await user.click(screen.getByRole("button", { name: submitLabel() }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent(enGB.errors.WEAK_PASSWORD.breached);
    expect(screen.getByLabelText("Password")).toHaveAccessibleDescription(
      new RegExp(enGB.errors.WEAK_PASSWORD.breached),
    );
    await user.type(screen.getByLabelText("Password"), "x");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows a blank name's own message on blur once edited, and on submit, sending nothing", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp(link);
    const name = await screen.findByLabelText("Your name");
    // A blur alone shows nothing.
    await user.click(name);
    await user.tab();
    expect(screen.queryByText(enGB.join.nameRequired)).not.toBeInTheDocument();
    // Edited to blank, then blurred.
    await user.type(name, " ");
    await user.tab();
    expect(await screen.findByText(enGB.join.nameRequired)).toBeInTheDocument();
    // On submit, even untouched: fresh page.
    await user.type(screen.getByLabelText("Password"), "kucing oranye di atap");
    await user.click(screen.getByRole("button", { name: submitLabel() }));
    expect(screen.getByText(enGB.join.nameRequired)).toBeInTheDocument();
    expect(state.joins).toBeUndefined();
  });

  it("shows a blank name on submit when the field was never touched", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp(link);
    await user.type(await screen.findByLabelText("Password"), "kucing oranye di atap");
    await user.click(screen.getByRole("button", { name: submitLabel() }));
    expect(await screen.findByText(enGB.join.nameRequired)).toBeInTheDocument();
    expect(state.joins).toBeUndefined();
  });

  it.each(["required", "pattern"])(
    "shows the server's VALIDATION %s on the name under the name field",
    async (rule) => {
      const state = fresh();
      server.use(...defaultHandlers(state));
      const user = userEvent.setup();
      renderApp(link);
      await fill(user);
      state.joinFails = {
        status: 400,
        code: "VALIDATION",
        args: { field: "user_display_name", rule },
      };
      await user.click(screen.getByRole("button", { name: submitLabel() }));
      const alert = await screen.findByRole("alert");
      expect(alert).toHaveTextContent(i18n.t("errors.VALIDATION", { field: "name" }));
      expect(screen.getByLabelText("Your name")).toHaveAccessibleDescription(
        i18n.t("errors.VALIDATION", { field: "name" }),
      );
    },
  );

  it("shows the wait on 429 above the button, and the form stays", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp(link);
    await fill(user);
    server.use(
      http.post("/api/auth/local/join", () =>
        HttpResponse.json(envelope("TOO_MANY_ATTEMPTS"), {
          status: 429,
          headers: { "Retry-After": "30" },
        }),
      ),
    );
    await user.click(screen.getByRole("button", { name: submitLabel() }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      i18n.t("errors.TOO_MANY_ATTEMPTS", { count: 30 }),
    );
    expect(screen.getByLabelText("Password")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: submitLabel() })).toBeEnabled();
  });

  it("shows any other failure in the form above the button, from its code", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp(link);
    await fill(user);
    state.joinFails = { status: 500, code: "INTERNAL" };
    await user.click(screen.getByRole("button", { name: submitLabel() }));
    expect(await screen.findByRole("alert")).toHaveTextContent(enGB.errors.INTERNAL);
  });

  // What this proves: no request the page made carries the token in its URL,
  // path or query (it rides the POST body). It does not cover the Referer (a
  // fragment is never sent in one) or what the page writes to storage.
  it("puts the token in no request URL", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const cap = captureRequests();
    const user = userEvent.setup();
    renderApp(link);
    await fill(user);
    await user.click(screen.getByRole("button", { name: submitLabel() }));
    await screen.findByRole("heading", { name: "Home" });
    cap.stop();
    expect(cap.seen.length).toBeGreaterThan(0);
    for (const r of cap.seen) {
      expect(r.url).not.toContain(TOKEN);
    }
    expect(state.lookups).toEqual([TOKEN]);
  });

  it("sends one join for a double submit", async () => {
    const state = fresh();
    server.use(
      http.post("/api/auth/local/join", async () => {
        await new Promise((r) => setTimeout(r, 100));
        return HttpResponse.json(envelope("INTERNAL"), { status: 500 });
      }),
      ...defaultHandlers(state),
    );
    const joins: number[] = [];
    const count = ({ request }: { request: Request }) => {
      if (request.url.endsWith("/auth/local/join")) joins.push(1);
    };
    server.events.on("request:start", count);
    const user = userEvent.setup();
    renderApp(link);
    await fill(user);
    const form = screen.getByLabelText("Password").closest("form")!;
    fireEvent.submit(form);
    fireEvent.submit(form);
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    server.events.removeListener("request:start", count);
    expect(joins).toHaveLength(1);
  });

  it.each([
    ["/api/me", "me"],
    ["/api/auth/methods", "methods"],
  ])("shows Try again, not endless Loading, when %s fails", async (path) => {
    let calls = 0;
    server.use(
      http.get(path, () => {
        calls++;
        if (calls === 1) return HttpResponse.json(envelope("INTERNAL"), { status: 500 });
        return path === "/api/me"
          ? HttpResponse.json(envelope("UNAUTHORIZED"), { status: 401 })
          : HttpResponse.json({ local: true, google: false, founding_open: true });
      }),
      ...defaultHandlers(fresh()),
    );
    const user = userEvent.setup();
    renderApp(link);
    expect(await screen.findByText(enGB.errors.INTERNAL)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: enGB.app.retry }));
    expect(await screen.findByLabelText("Password")).toBeInTheDocument();
  });

  it("never calls /onboarding", async () => {
    const state = fresh();
    server.use(...defaultHandlers(state));
    const cap = captureRequests();
    const user = userEvent.setup();
    renderApp(link);
    await fill(user);
    await user.click(screen.getByRole("button", { name: submitLabel() }));
    await screen.findByRole("heading", { name: "Home" });
    cap.stop();
    expect(cap.seen.some((r) => r.url.includes("/onboarding"))).toBe(false);
  });
});

describe("the invitee's copy", () => {
  it("is complete in id-ID, with the required name without the optional parenthetical", () => {
    expect(Object.keys(idID.join).sort()).toEqual(Object.keys(enGB.join).sort());
    expect(idID.fields.userDisplayNameRequired).not.toMatch(/opsional/);
    expect(idID.fields.userDisplayNameRequired).toBe(
      idID.fields.userDisplayName.replace(/ \(opsional\)$/, ""),
    );
  });
});
