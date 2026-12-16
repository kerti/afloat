import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { alice, currentPeriod, defaultHandlers, envelope, server, type State } from "@/test/server";
import { renderApp } from "@/test/render";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";

// The Expenses list's search (#309): the field is local state while typed, the
// URL's ?q= follows after a pause, and the server does the searching.
const signedIn = (extra: Partial<State> = {}): State => ({
  signedIn: true,
  me: alice,
  pockets: [{ id: "p-cash", pocket_display_name: "Cash", active: true }],
  categories: [
    { id: "c-food", category_display_name: "Eating out", bucket: "daily", active: true },
  ],
  dashboard: { currency: "IDR", ...currentPeriod() },
  expenses: [],
  ...extra,
});

const shown = () => screen.findByRole("heading", { level: 1, name: enGB.expenses.title });
const field = () => screen.getByRole("searchbox", { name: enGB.expenses.search.label });
const main = () => within(screen.getByRole("main"));

function recording() {
  const queries: URLSearchParams[] = [];
  return {
    queries,
    handler: http.get("/api/expenses", ({ request }) => {
      queries.push(new URL(request.url).searchParams);
      return undefined;
    }),
  };
}

afterEach(() => vi.useRealTimers());

describe("the Expenses search", () => {
  it("writes ?q= after a 300 ms pause, replacing the entry", async () => {
    server.use(...defaultHandlers(signedIn()));
    const view = renderApp("/expenses");
    await shown();
    vi.useFakeTimers();

    fireEvent.change(field(), { target: { value: "  lunch " } });
    expect(view.param("q")).toBeNull();
    act(() => void vi.advanceTimersByTime(299));
    expect(view.param("q")).toBeNull();
    act(() => void vi.advanceTimersByTime(2));
    expect(view.param("q")).toBe("lunch");
    vi.useRealTimers();

    // One history entry for the whole search, not one a keystroke.
    act(() => view.navigate(-1));
    expect(view.param("q")).toBe("lunch");
    expect(field()).toHaveValue("  lunch ");
  });

  it("drops q from the URL when the field is emptied", async () => {
    const rec = recording();
    server.use(rec.handler, ...defaultHandlers(signedIn()));
    const user = userEvent.setup();
    const view = renderApp("/expenses?q=lunch");
    await shown();
    expect(field()).toHaveValue("lunch");
    await waitFor(() => expect(rec.queries.at(-1)?.get("q")).toBe("lunch"));

    await user.clear(field());
    await waitFor(() => expect(view.param("q")).toBeNull());
    await waitFor(() => expect(rec.queries.at(-1)?.has("q")).toBe(false));
  });

  it("leaves a draft that trims to the URL's q alone", async () => {
    const rec = recording();
    server.use(rec.handler, ...defaultHandlers(signedIn()));
    const user = userEvent.setup();
    renderApp("/expenses?q=lunch");
    await shown();
    await waitFor(() => expect(rec.queries.length).toBeGreaterThan(0));
    const before = rec.queries.length;
    await user.type(field(), "  ");
    await new Promise((r) => setTimeout(r, 450));
    expect(rec.queries.length).toBe(before);
    expect(field()).toHaveValue("lunch  ");
  });

  it("keeps q when a filter is applied, and when the summary's Clear is pressed", async () => {
    const user = userEvent.setup();
    const view = renderApp("/expenses?q=lunch");
    server.use(...defaultHandlers(signedIn()));
    await shown();
    await user.click(await main().findByRole("button", { name: enGB.expenses.filter.button }));
    const dialog = within(await screen.findByRole("dialog"));
    await user.click(dialog.getByRole("combobox", { name: enGB.expenses.filter.category }));
    await user.click(await screen.findByRole("option", { name: "Eating out" }));
    await user.click(dialog.getByRole("button", { name: enGB.expenses.filter.apply }));

    await main().findByText(enGB.expenses.filter.showing);
    expect(view.param("category")).toBe("c-food");
    expect(view.param("q")).toBe("lunch");

    await user.click(main().getByRole("button", { name: enGB.expenses.filter.clear }));
    await waitFor(() => expect(view.param("category")).toBeNull());
    expect(view.param("q")).toBe("lunch");
    expect(field()).toHaveValue("lunch");
  });

  it("names the search when nothing matches, with or without a filter", async () => {
    server.use(...defaultHandlers(signedIn()));
    const view = renderApp("/expenses?q=zzz");
    await shown();
    expect(await main().findByText("No Expenses match “zzz”.")).toBeInTheDocument();
    expect(main().queryByText(enGB.expenses.empty)).toBeNull();
    view.unmount();

    renderApp("/expenses?q=zzz&category=c-food");
    await shown();
    expect(await main().findByText("No Expenses match “zzz”.")).toBeInTheDocument();
  });

  it("shows a failed search as the connection error, never as no results", async () => {
    server.use(
      http.get("/api/expenses", () => HttpResponse.json(envelope("INTERNAL"), { status: 500 })),
      ...defaultHandlers(signedIn()),
    );
    renderApp("/expenses?q=zzz");
    await shown();
    expect(await main().findByRole("alert")).toHaveTextContent(enGB.errors.INTERNAL);
    expect(main().queryByText(/No Expenses match/)).toBeNull();
    expect(field()).toBeInTheDocument();
  });

  it("is on the Needs a category view, which has no Filter button, and sends q", async () => {
    const rec = recording();
    server.use(rec.handler, ...defaultHandlers(signedIn()));
    renderApp("/expenses?uncategorised=true&q=zzz");
    await screen.findByRole("heading", { level: 1, name: enGB.expenses.needsCategoryTitle });
    expect(field()).toHaveValue("zzz");
    await waitFor(() => expect(rec.queries.at(-1)?.get("q")).toBe("zzz"));
    expect(rec.queries.at(-1)?.get("uncategorised")).toBe("true");
    expect(main().queryByRole("button", { name: enGB.expenses.filter.button })).toBeNull();
  });

  it("is not on the Recycle Bin", async () => {
    server.use(...defaultHandlers(signedIn()));
    renderApp("/expenses/recycle-bin");
    await screen.findByRole("heading", { level: 1, name: enGB.expenses.recycleBin });
    expect(screen.queryByRole("searchbox")).toBeNull();
  });

  it("hides the Needs a category row while searching", async () => {
    const expenses = [
      {
        id: "1",
        captured_at: "2026-11-25T03:00:00Z",
        occurred_on: "2026-11-25",
        amount: "10000",
        currency: "IDR",
        pocket_id: "p-cash",
        ownership: "joint" as const,
      },
    ];
    server.use(...defaultHandlers(signedIn({ expenses })));
    const view = renderApp("/expenses");
    await shown();
    expect(await main().findByRole("link", { name: /Needs a category/ })).toBeInTheDocument();
    view.unmount();

    renderApp("/expenses?q=a");
    await shown();
    await main().findByText("Cash");
    expect(main().queryByRole("link", { name: /Needs a category/ })).toBeNull();
  });

  it("has its copy in id-ID", async () => {
    const me = { ...alice, locale: "id-ID" as const };
    server.use(...defaultHandlers(signedIn({ me })));
    renderApp("/expenses?q=zzz");
    expect(
      await screen.findByRole("searchbox", { name: idID.expenses.search.label }),
    ).toHaveAttribute("placeholder", idID.expenses.search.placeholder);
    expect(
      await screen.findByText("Tidak ada pengeluaran yang cocok dengan “zzz”."),
    ).toBeInTheDocument();
  });
});
