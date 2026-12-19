import { describe, expect, it } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import enGB from "@/locales/en-GB.json";
import { alice, defaultHandlers, envelope, server, type State } from "@/test/server";
import { renderApp } from "@/test/render";

const signedIn = (extra: Partial<State> = {}): State => ({ signedIn: true, me: alice, ...extra });
const pocket = (id: string, name: string) => ({ id, pocket_display_name: name, active: true });

const bob = { id: "0192f0a0-0000-7000-8000-0000000000b2", user_display_name: "Bob" };
const inactive = (id: string, name: string) => ({ ...pocket(id, name), active: false });
const main = () => within(screen.getByRole("main"));

describe("the Settings index", () => {
  it("is two groups in order, each a heading and a sentence over one card of linked rows", async () => {
    server.use(
      ...defaultHandlers(
        signedIn({
          users: [{ id: alice.id, user_display_name: "Alice" }, bob],
          pockets: [pocket("a", "Cash"), pocket("b", "OVO"), inactive("c", "Old")],
        }),
      ),
    );
    renderApp("/settings");

    expect(await screen.findByRole("heading", { level: 1, name: "Settings" })).toBeVisible();
    // The Backups group is not here: #326 adds it.
    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual([
      "You",
      "Household",
    ]);
    const you = within(screen.getByRole("region", { name: "You" }));
    expect(you.getByText(enGB.settings.index.you.body)).toBeVisible();
    const household = within(screen.getByRole("region", { name: "Household" }));
    expect(household.getByText(enGB.settings.index.household.body)).toBeVisible();

    const rows = (r: { getAllByRole: (role: "link") => HTMLElement[] }) =>
      r.getAllByRole("link").map((l) => [l.textContent, l.getAttribute("href")]);
    await waitFor(() =>
      expect(rows(you)).toEqual([
        ["Profile Alice", "/settings/profile"],
        ["Sign-in alice@example.com", "/settings/sign-in"],
      ]),
    );
    await waitFor(() =>
      expect(rows(household)).toEqual([
        ["Household Test Household", "/settings/household"],
        ["Members 2 Members", "/settings/members"],
        // The Pockets page lists the active ones, so that is the count.
        ["Pockets 2 Pockets", "/settings/pockets"],
      ]),
    );
    // Each group's rows are one list in one card.
    expect(within(household.getByRole("list")).getAllByRole("listitem")).toHaveLength(3);
  });

  it("says one Member and one Pocket in the singular", async () => {
    server.use(...defaultHandlers(signedIn({ pockets: [pocket("a", "Cash")] })));
    renderApp("/settings");

    expect(await screen.findByText("1 Member")).toBeVisible();
    expect(await screen.findByText("1 Pocket")).toBeVisible();
  });

  it("leaves a state off when its read fails, with the row still there and no error", async () => {
    server.use(
      http.get("/api/users", () => HttpResponse.json(envelope("INTERNAL"), { status: 500 })),
      http.get("/api/pockets", () => HttpResponse.json(envelope("INTERNAL"), { status: 500 })),
      ...defaultHandlers(signedIn()),
    );
    renderApp("/settings");

    const members = await screen.findByRole("link", { name: /^Members/ });
    expect(members).toHaveAttribute("href", "/settings/members");
    expect(members).toHaveTextContent(/^Members$/);
    expect(screen.getByRole("link", { name: /^Pockets/ })).toHaveTextContent(/^Pockets$/);
    // The reads settle; the index still shows no alert and no retry.
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("button", { name: enGB.app.retry })).toBeNull();
    expect(screen.getByRole("link", { name: /^Household/ })).toHaveTextContent("Test Household");
  });

  it("keeps a row's name on one line and its state to one truncated line", async () => {
    server.use(
      ...defaultHandlers(
        signedIn({
          me: {
            ...alice,
            household: {
              ...alice.household,
              household_display_name: "A very long Household name ".repeat(4),
            },
          },
        }),
      ),
    );
    renderApp("/settings");

    const link = await screen.findByRole("link", { name: /^Household/ });
    const [label, state] = Array.from(link.querySelectorAll("span"));
    expect(label).toHaveClass("whitespace-nowrap", "shrink-0");
    expect(state).toHaveClass("truncate", "min-w-0");
  });

  it("leaves any other query on /settings alone", async () => {
    server.use(...defaultHandlers(signedIn()));
    const view = renderApp("/settings?something=else");

    expect(await screen.findByRole("heading", { level: 1, name: "Settings" })).toBeVisible();
    expect(view.getByTestId("location")).toHaveTextContent(/^\/settings\?something=else$/);
  });

  it("words the groups and rows in Indonesian", async () => {
    server.use(
      ...defaultHandlers(
        signedIn({ me: { ...alice, locale: "id-ID" }, pockets: [pocket("a", "Tunai")] }),
      ),
    );
    renderApp("/settings");

    expect(await screen.findByRole("heading", { level: 1, name: "Pengaturan" })).toBeVisible();
    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual([
      "Anda",
      "Rumah tangga",
    ]);
    expect(await screen.findByRole("link", { name: /^Anggota 1 anggota$/ })).toBeVisible();
    expect(await screen.findByRole("link", { name: /^Kantong 1 kantong$/ })).toBeVisible();
  });
});

describe("the Settings pages", () => {
  it.each([
    ["/settings/profile", "Profile", [], []],
    ["/settings/sign-in", "Sign-in", ["Email", "Password"], []],
    ["/settings/household", "Household", [], []],
    ["/settings/members", "Members", [], ["Pending invitations"]],
    ["/settings/pockets", "Pockets", [], []],
  ])(
    "%s: a back link to the index, the title as the h1, and Settings lit",
    async (path, title, h2s, h3s) => {
      server.use(...defaultHandlers(signedIn()));
      const user = userEvent.setup();
      renderApp(path);

      expect(await screen.findByRole("heading", { level: 1, name: title })).toBeVisible();
      // The page's one h1; the section's own title is gone, so no h2 stands in
      // for it. Sign-in's two forms are its own h2s.
      expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
      for (const h2 of h2s)
        expect(await screen.findByRole("heading", { level: 2, name: h2 })).toBeVisible();
      expect(screen.queryAllByRole("heading", { level: 2 })).toHaveLength(h2s.length);
      for (const h3 of h3s)
        expect(await screen.findByRole("heading", { level: 3, name: h3 })).toBeVisible();

      const back = main().getByRole("link", { name: "Settings" });
      expect(back).toHaveAttribute("href", "/settings");
      const tabs = within(screen.getByRole("navigation", { name: enGB.shell.mainNav }));
      expect(tabs.getByRole("link", { name: "Settings" })).toHaveAttribute("aria-current", "page");

      await user.click(back);
      expect(await screen.findByRole("heading", { level: 1, name: "Settings" })).toBeVisible();
      expect(screen.getByTestId("location")).toHaveTextContent(/^\/settings$/);
    },
  );

  it("opens each from its row on the index", async () => {
    server.use(...defaultHandlers(signedIn()));
    const user = userEvent.setup();
    renderApp("/settings");

    await user.click(await screen.findByRole("link", { name: /^Members/ }));
    expect(await screen.findByRole("heading", { level: 1, name: "Members" })).toBeVisible();
    expect(screen.getByTestId("location")).toHaveTextContent(/^\/settings\/members$/);
  });

  it("words the pages in Indonesian", async () => {
    server.use(...defaultHandlers(signedIn({ me: { ...alice, locale: "id-ID" } })));
    renderApp("/settings/sign-in");

    expect(await screen.findByRole("heading", { level: 1, name: "Cara masuk" })).toBeVisible();
    expect(main().getByRole("link", { name: "Pengaturan" })).toHaveAttribute("href", "/settings");
    expect(await screen.findByRole("region", { name: "Kata sandi" })).toBeInTheDocument();
  });
});

describe("Home", () => {
  it("links to Settings, once, and no longer to the three old screens", async () => {
    server.use(...defaultHandlers(signedIn()));
    const user = userEvent.setup();
    renderApp("/");

    const link = await screen.findByRole("link", { name: "Settings" });
    expect(link).toHaveAttribute("href", "/settings");
    for (const gone of ["Household settings", "Your settings", "Pockets"]) {
      expect(screen.queryByRole("link", { name: gone })).not.toBeInTheDocument();
    }
    expect(screen.getByRole("link", { name: "Budget" })).toHaveAttribute("href", "/budget");

    await user.click(link);
    expect(await screen.findByRole("heading", { level: 1, name: "Settings" })).toBeVisible();
  });
});
