import { describe, expect, it } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Budget, Category, Dashboard, DashboardPeriod } from "@/api/client";
import {
  alice,
  currentPeriod,
  defaultHandlers,
  emptyBudget,
  server,
  type State,
} from "@/test/server";
import { selectPick } from "@/test/pickers";
import { renderApp } from "@/test/render";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";

// The Budget screen can show and edit a past Period (#172, B-edit frontend):
// `?period=YYYY-MM` names it, the selector reaches the Periods the server
// listed, and a past Period shows its own parts only. Every figure is the
// fixture's; the screen derives none.

const sep: DashboardPeriod = {
  year_month: "2026-09",
  starts_on: "2026-09-01",
  ends_on: "2026-09-30",
  is_current: false,
  has_budget: false,
};
const oct: DashboardPeriod = {
  year_month: "2026-10",
  starts_on: "2026-10-01",
  ends_on: "2026-10-31",
  is_current: false,
  has_budget: true,
};
const nov = currentPeriod().period;
const periods = [sep, oct, nov];
const OCT_SHORT = "1 Oct to 31 Oct 2026";
const NOV_SHORT = "1 Nov to 30 Nov 2026";
const WINDOW_LINE = "1 November to 30 November 2026";
const SEP_SHORT = "1 Sep to 30 Sep 2026";

const cat = (
  id: string,
  name: string,
  bucket: "daily" | "commitment",
  active = true,
): Category => ({
  id,
  category_display_name: name,
  bucket,
  active,
});

const dashboard: Dashboard = { currency: "IDR", period: nov, periods };
const october: Budget = {
  period: { year_month: "2026-10", starts_on: "2026-10-01", ends_on: "2026-10-31" },
  monthly_budget: "8000000.0000",
  allocations: [
    { category_id: "a", allocation: "2500000.0000" },
    { category_id: "b", allocation: "1000000.0000" },
    { category_id: "z", allocation: "300000.0000" },
  ],
  commitments_budget: "2500000.0000",
  daily_pool: "5500000.0000",
  unallocated: "4200000.0000",
};
const current: Budget = {
  ...emptyBudget,
  monthly_budget: "9000000.0000",
  allocations: [{ category_id: "a", allocation: "3000000.0000" }],
  commitments_budget: "3000000.0000",
  daily_pool: "6000000.0000",
  unallocated: "6000000.0000",
};

const signedIn = (over: Partial<State> = {}): State => ({
  signedIn: true,
  me: alice,
  dashboard,
  budget: current,
  pastBudgets: { "2026-10": october },
  categories: [
    cat("a", "Rent", "commitment"),
    cat("b", "Groceries", "daily"),
    cat("y", "Old gym", "daily", false),
    cat("z", "Old rent", "commitment", false),
  ],
  ...over,
});

async function budgetScreen(state: State, path = "/budget") {
  server.use(...defaultHandlers(state));
  const view = renderApp(path);
  await screen.findByRole("heading", { name: enGB.budget.title });
  return view;
}

const picker = () => screen.findByRole("combobox", { name: enGB.dashboard.period.label });
const monthly = () => screen.findByLabelText(enGB.fields.monthlyBudget);
const monthlyNow = () => screen.getByLabelText(enGB.fields.monthlyBudget);

describe("the Budget screen's Period selector", () => {
  it("names the current Period below the title, and asks for no Period", async () => {
    const state = signedIn();
    await budgetScreen(state);
    expect(await picker()).toHaveTextContent(NOV_SHORT);
    expect(await monthly()).toHaveValue("9,000,000");
    expect(state.budgetRequests).toEqual([null]);
    expect(screen.getByLabelText(enGB.fields.expectedMonthlyIncome)).toBeInTheDocument();
    // The selector names the Period, so the window line is not there too.
    expect(screen.queryByText(WINDOW_LINE)).toBeNull();
  });

  it("is not shown when only one Period is listed, and the window line stands in", async () => {
    await budgetScreen(signedIn({ dashboard: { currency: "IDR", ...currentPeriod() } }));
    await monthly();
    expect(screen.queryByRole("combobox", { name: enGB.dashboard.period.label })).toBeNull();
    expect(screen.getByText(WINDOW_LINE)).toBeInTheDocument();
  });

  it("drops a failed save's error when another Period is chosen", async () => {
    const user = userEvent.setup();
    const state = signedIn({ budgetPatchFails: "INTERNAL" });
    await budgetScreen(state);
    const field = await monthly();
    await user.clear(field);
    await user.type(field, "9500000");
    await user.click(screen.getAllByRole("button", { name: "Save" })[0]!);
    expect(await screen.findByRole("alert")).toHaveTextContent(enGB.errors.INTERNAL);
    await selectPick(user, await picker(), OCT_SHORT);
    await waitFor(() => expect(monthlyNow()).toHaveValue("8,000,000"));
    expect(screen.queryByRole("alert")).toBeNull();
    expect(monthlyNow()).not.toHaveAttribute("aria-invalid", "true");
  });

  it("writes ?period= for a past Period and removes it for the current one", async () => {
    const user = userEvent.setup();
    const state = signedIn();
    const view = await budgetScreen(state);
    await selectPick(user, await picker(), OCT_SHORT);
    await waitFor(() => expect(view.param("period")).toBe("2026-10"));
    await waitFor(() =>
      expect(screen.getByLabelText(enGB.fields.monthlyBudget)).toHaveValue("8,000,000"),
    );
    expect(state.budgetRequests).toEqual([null, "2026-10"]);
    await selectPick(user, await picker(), NOV_SHORT);
    await waitFor(() => expect(view.param("period")).toBeNull());
  });

  it("reads ?period= from the URL", async () => {
    await budgetScreen(signedIn(), "/budget?period=2026-10");
    expect(await picker()).toHaveTextContent(OCT_SHORT);
    await waitFor(() =>
      expect(screen.getByLabelText(enGB.fields.monthlyBudget)).toHaveValue("8,000,000"),
    );
  });

  it("drops a param the server refuses, and one that names the current Period", async () => {
    const refused = await budgetScreen(signedIn(), "/budget?period=2099-01");
    await waitFor(() => expect(refused.param("period")).toBeNull());
    expect(await monthly()).toHaveValue("9,000,000");
    refused.unmount();

    const named = await budgetScreen(signedIn(), "/budget?period=2026-11");
    await waitFor(() => expect(named.param("period")).toBeNull());
    expect(await monthly()).toHaveValue("9,000,000");
  });
});

describe("a past Period's Budget", () => {
  it("shows its own parts only: Monthly Budget, figures and allocations", async () => {
    await budgetScreen(signedIn(), "/budget?period=2026-10");
    await waitFor(() =>
      expect(screen.getByLabelText(enGB.fields.monthlyBudget)).toHaveValue("8,000,000"),
    );
    expect(screen.getByText(enGB.budget.commitmentsBudget).nextSibling).toHaveTextContent(
      "Rp2,500,000",
    );
    expect(screen.getByText(enGB.budget.dailyPool).nextSibling).toHaveTextContent("Rp5,500,000");
    expect(screen.getByText(enGB.budget.unallocated).nextSibling).toHaveTextContent("Rp4,200,000");
    // Household parts and the Category list's controls are the current Period's.
    expect(screen.queryByLabelText(enGB.fields.expectedMonthlyIncome)).toBeNull();
    expect(screen.queryByRole("button", { name: enGB.categories.addHeading })).toBeNull();
    expect(screen.queryByRole("checkbox")).toBeNull();
    // R9 on that Period's allocations: the inactive one holding an allocation is
    // listed; the inactive one with none is not, and nothing offers it.
    expect(screen.getByRole("button", { name: /^Edit Rent, / })).toHaveTextContent("Rp2,500,000");
    expect(screen.getByRole("button", { name: /^Edit Old rent, .*inactive/ })).toBeInTheDocument();
    expect(screen.queryByText("Old gym")).toBeNull();
    // No marker, and never "closed".
    expect(screen.queryByText(/closed/i)).toBeNull();
  });

  it("says over-allocated from that Period's figures", async () => {
    const over = { ...october, unallocated: "-100.0000" };
    await budgetScreen(signedIn({ pastBudgets: { "2026-10": over } }), "/budget?period=2026-10");
    expect(await screen.findByText(enGB.budget.overAllocated)).toBeInTheDocument();
  });

  it("opens a dialog with the allocation alone, and PATCHes that Period", async () => {
    const user = userEvent.setup();
    const state = signedIn();
    await budgetScreen(state, "/budget?period=2026-10");
    await user.click(await screen.findByRole("button", { name: /^Edit Groceries, / }));
    // Titled with the Category's name, since the name field is not there.
    const dialog = await screen.findByRole("dialog", { name: "Groceries" });
    expect(within(dialog).queryByLabelText(enGB.fields.categoryDisplayName)).toBeNull();
    expect(within(dialog).queryByLabelText(enGB.fields.categoryBucket)).toBeNull();
    expect(within(dialog).queryByRole("button", { name: enGB.categories.deactivate })).toBeNull();
    expect(within(dialog).queryByRole("button", { name: enGB.categories.delete })).toBeNull();
    const field = within(dialog).getByLabelText(enGB.fields.allocation);
    await user.clear(field);
    await user.type(field, "1200000");
    await user.click(within(dialog).getByRole("button", { name: enGB.categories.save }));
    await waitFor(() =>
      expect(state.budgetPatches).toEqual([
        { allocations: [{ category_id: "b", allocation: "1200000" }] },
      ]),
    );
    expect(state.budgetPatchPeriods).toEqual(["2026-10"]);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    // The current Period's Budget is untouched.
    expect(state.budget).toEqual(current);
    expect(
      await screen.findByRole("button", { name: /^Edit Groceries, .*1,200,000/ }),
    ).toBeInTheDocument();
  });

  it("keeps the dialog's name field on the current Period, and saves through the Category, not a Period's Budget", async () => {
    const user = userEvent.setup();
    const state = signedIn();
    await budgetScreen(state);
    await user.click(await screen.findByRole("button", { name: /^Edit Rent, / }));
    const dialog = await screen.findByRole("dialog", { name: enGB.categories.editHeading });
    expect(within(dialog).getByLabelText(enGB.fields.categoryDisplayName)).toBeInTheDocument();
    const field = within(dialog).getByLabelText(enGB.fields.allocation);
    await user.clear(field);
    await user.type(field, "3100000");
    await user.click(within(dialog).getByRole("button", { name: enGB.categories.save }));
    await waitFor(() =>
      expect(state.categoryPatches).toEqual([{ id: "a", body: { allocation: "3100000" } }]),
    );
    // The current Period's allocation rides in the Category's own PATCH (one
    // transaction, #312); only a past Period's dialog sends PATCH /budget.
    expect(state.budgetPatchPeriods).toBeUndefined();
  });

  it("is a gap: the empty state, editable, and setting the Monthly Budget materialises it", async () => {
    const user = userEvent.setup();
    const state = signedIn();
    await budgetScreen(state, "/budget?period=2026-09");
    expect(await picker()).toHaveTextContent(SEP_SHORT);
    expect(await screen.findByText(enGB.budget.empty)).toBeInTheDocument();
    await waitFor(() => expect(state.dashboardRequests?.length).toBeGreaterThan(0));
    const dashboardReads = state.dashboardRequests!.length;
    await user.type(await monthly(), "5000000");
    await user.click(screen.getAllByRole("button", { name: "Save" })[0]!);
    await waitFor(() => expect(state.budgetPatchPeriods).toEqual(["2026-09"]));
    // The write refreshes the dashboard too, so Home's Periods redraw.
    await waitFor(() => expect(state.dashboardRequests!.length).toBeGreaterThan(dashboardReads));
    expect(state.budgetPatches).toEqual([{ monthly_budget: "5000000" }]);
    expect(await screen.findByText(enGB.budget.dailyPool)).toBeInTheDocument();
    expect(state.budget).toEqual(current);
  });
});

describe("Home's links to a past Period's Budget", () => {
  const home = (state: State, path: string) => {
    server.use(...defaultHandlers(state));
    return renderApp(path);
  };
  const octoberDashboard: Dashboard = {
    currency: "IDR",
    period: oct,
    periods,
    outcome: {
      daily_pool: "6000000.0000",
      settled_spend: "4500000.0000",
      state: "afloat",
    },
  };

  it("links the outcome to that Period's Budget", async () => {
    const view = home(
      signedIn({ pastDashboards: { "2026-10": octoberDashboard } }),
      "/?period=2026-10",
    );
    const link = await screen.findByRole("link", { name: enGB.dashboard.period.editBudget });
    expect(link).toHaveAttribute("href", "/budget?period=2026-10");
    const user = userEvent.setup();
    await user.click(link);
    expect(await screen.findByRole("heading", { name: enGB.budget.title })).toBeInTheDocument();
    expect(view.param("period")).toBe("2026-10");
    await waitFor(() =>
      expect(screen.getByLabelText(enGB.fields.monthlyBudget)).toHaveValue("8,000,000"),
    );
  });

  it("links the gap to set that Period's Budget", async () => {
    home(signedIn(), "/?period=2026-09");
    expect(await screen.findByText(enGB.dashboard.period.noBudget)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: enGB.dashboard.period.setBudget })).toHaveAttribute(
      "href",
      "/budget?period=2026-09",
    );
  });

  it("offers neither link on the current Period", async () => {
    home(signedIn(), "/");
    await screen.findByRole("heading", { name: "Home" });
    expect(screen.queryByRole("link", { name: enGB.dashboard.period.editBudget })).toBeNull();
    expect(screen.queryByRole("link", { name: enGB.dashboard.period.setBudget })).toBeNull();
  });
});

describe("the new strings", () => {
  it("are in both locales", () => {
    for (const k of ["editBudget", "setBudget"] as const) {
      expect(enGB.dashboard.period[k]).toBeTruthy();
      expect(idID.dashboard.period[k]).toBeTruthy();
    }
  });
});
