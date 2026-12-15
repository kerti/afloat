import { describe, expect, it } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http } from "msw";
import { alice, currentPeriod, defaultHandlers, server, type State } from "@/test/server";
import { renderApp } from "@/test/render";
import enGB from "@/locales/en-GB.json";

// The Expenses list's filter (#192, PRD E11): the URL names it, the server
// filters, and the page says what it shows and offers Change and Clear.
const signedIn = (extra: Partial<State> = {}): State => ({
  signedIn: true,
  me: alice,
  pockets: [
    { id: "p-cash", pocket_display_name: "Cash", active: true },
    { id: "p-old", pocket_display_name: "Old wallet", active: false },
  ],
  categories: [
    { id: "c-food", category_display_name: "Eating out", bucket: "daily", active: true },
    { id: "c-old", category_display_name: "Retired", bucket: "daily", active: false },
  ],
  dashboard: { currency: "IDR", ...currentPeriod() },
  expenses: [],
  ...extra,
});

const shown = () => screen.findByRole("heading", { level: 1, name: enGB.expenses.title });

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

describe("the Expenses filter", () => {
  it("sends the URL's filter to the server as its query parameters", async () => {
    const rec = recording();
    const period = currentPeriod().period.year_month;
    server.use(rec.handler, ...defaultHandlers(signedIn()));
    renderApp(`/expenses?category=c-food&pocket=p-cash&period=${period}`);
    await shown();
    await waitFor(() => expect(rec.queries.length).toBeGreaterThan(0));
    const q = rec.queries[0]!;
    expect(q.get("category_id")).toBe("c-food");
    expect(q.get("pocket_id")).toBe("p-cash");
    expect(q.get("period")).toBe(period);
  });

  it("says what it shows, hides the Needs a category row, and clears to the whole list", async () => {
    const user = userEvent.setup();
    server.use(...defaultHandlers(signedIn()));
    renderApp("/expenses?category=c-food");
    await shown();
    const main = within(screen.getByRole("main"));
    expect(await main.findByText(enGB.expenses.filter.showing)).toBeInTheDocument();
    expect(main.getByText("Eating out")).toBeInTheDocument();
    expect(main.getByText(enGB.expenses.filter.empty)).toBeInTheDocument();
    expect(main.queryByRole("button", { name: enGB.expenses.filter.button })).toBeNull();

    await user.click(main.getByRole("button", { name: enGB.expenses.filter.clear }));
    expect(
      await main.findByRole("button", { name: enGB.expenses.filter.button }),
    ).toBeInTheDocument();
    expect(main.queryByText(enGB.expenses.filter.showing)).toBeNull();
  });

  it("applies the dialog's choice through the URL, and Clear in it filters nothing", async () => {
    const user = userEvent.setup();
    const rec = recording();
    server.use(rec.handler, ...defaultHandlers(signedIn()));
    renderApp("/expenses");
    await shown();
    const main = within(screen.getByRole("main"));
    await user.click(await main.findByRole("button", { name: enGB.expenses.filter.button }));

    const dialog = within(await screen.findByRole("dialog"));
    await user.click(dialog.getByRole("combobox", { name: enGB.expenses.filter.pocket }));
    await user.click(await screen.findByRole("option", { name: "Old wallet (inactive)" }));
    await user.click(dialog.getByRole("button", { name: enGB.expenses.filter.apply }));

    await waitFor(() => expect(rec.queries.at(-1)?.get("pocket_id")).toBe("p-old"));
    expect(rec.queries.at(-1)?.has("category_id")).toBe(false);
    expect(await main.findByText("Old wallet")).toBeInTheDocument();
  });
});
