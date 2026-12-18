import { describe, expect, it } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { ApiError, type Dashboard, type DashboardPeriod } from "@/api/client";
import { createQueryClient, retryUnlessRefused } from "@/api/queryClient";
import { alice, currentPeriod, defaultHandlers, server, type State } from "@/test/server";
import { selectPick } from "@/test/pickers";
import { renderApp } from "@/test/render";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";

// Home can show a past Period (#172, B-view frontend): `?period=YYYY-MM` names
// it, the selector reaches the Periods the server listed, and a past Period
// reads as its outcome. Every figure here is the fixture's; the screen derives
// none, and the labels are the server's dates.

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

const SEP = "1 September to 30 September 2026";
const OCT = "1 October to 31 October 2026";
const NOV = "1 November to 30 November 2026";
// What the panel shows: abbreviated so it fits one line (ruled 2 Dec 2026). The
// arrows are still named in full.
const SEP_SHORT = "1 Sep to 30 Sep 2026";
const OCT_SHORT = "1 Oct to 31 Oct 2026";
const NOV_SHORT = "1 Nov to 30 Nov 2026";

const current: Dashboard = {
  currency: "IDR",
  period: nov,
  periods,
  trajectory: {
    left_to_spend_today: "203448.2758",
    todays_allowance: "203448.2758",
    days_remaining: 17,
    remaining_daily_pool: "3458620.7586",
    baseline_daily_budget: "100000.0000",
    today_elapsed_share: "25",
    state: "afloat",
  },
};

// October, whole: 31 days, every one with an actual, none in progress.
const octoberChart = {
  points: Array.from({ length: 31 }, (_, i) => ({
    date: `2026-10-${String(i + 1).padStart(2, "0")}`,
    target: ((6000000 * (i + 1)) / 31).toFixed(4),
    actual: ((4500000 * (i + 1)) / 31).toFixed(4),
  })),
};

const october: Dashboard = {
  currency: "IDR",
  period: oct,
  periods,
  outcome: {
    daily_pool: "6000000.0000",
    settled_spend: "4500000.0000",
    baseline_daily_budget: "193548.3870",
    spent_share: "75",
    trajectory_variance: "1500000.0000",
    buffer_days: "7.7500",
    state: "afloat",
  },
  chart: octoberChart,
  daily_total: { daily_pool: "6000000.0000", spent: "4500000.0000" },
  period_total: { monthly_budget: "7000000.0000", spent: "5500000.0000" },
  categories: [
    {
      category_id: "c-food",
      category_display_name: "Food",
      active: true,
      spent: "1200000.0000",
      allocation: "2000000.0000",
    },
  ],
  pockets: [
    { pocket_id: "p-cash", pocket_display_name: "Cash", active: true, spent: "4500000.0000" },
  ],
  commitments: {
    commitments_budget: "1000000.0000",
    paid: "1000000.0000",
    still_due: "0.0000",
    items: [
      {
        category_id: "c-rent",
        category_display_name: "Rent",
        active: true,
        allocation: "1000000.0000",
        paid: "1000000.0000",
        still_due: "0.0000",
      },
    ],
  },
};

const signedIn = (
  over: Partial<State> = {},
  dashboard: Dashboard = current,
  locale: "en-GB" | "id-ID" = "en-GB",
): State => ({
  signedIn: true,
  me: { ...alice, locale },
  dashboard,
  pastDashboards: { "2026-10": october },
  ...over,
});

async function home(state: State, path = "/") {
  server.use(...defaultHandlers(state));
  const view = renderApp(path);
  await screen.findByRole("heading", { name: state.me.locale === "id-ID" ? "Beranda" : "Home" });
  return view;
}

const picker = (name = enGB.dashboard.period.label) => screen.findByRole("combobox", { name });
const arrow = (name: string) => screen.findByRole("button", { name });
const previousTo = (label: string) => enGB.dashboard.period.previousTo.replace("{{label}}", label);
const nextTo = (label: string) => enGB.dashboard.period.nextTo.replace("{{label}}", label);
const outcomeHero = () => screen.findByRole("region", { name: enGB.dashboard.outcome.spent });
// The dial face alone: its figure also stands in the Figures face and the chart's table.
const dialOf = (hero: ReturnType<typeof within>, name: string) =>
  within(hero.getByRole("group", { name }));

describe("the Period selector", () => {
  it("names the Period on screen by the server's dates, with an arrow each way", async () => {
    await home(signedIn());
    expect(await picker()).toHaveTextContent(NOV_SHORT);
    expect(await arrow(previousTo(OCT))).toBeEnabled();
    expect(await arrow(enGB.dashboard.period.next)).toBeDisabled();
    // Never the label the URL carries, never a month.
    expect(screen.queryByText(/2026-\d\d/)).not.toBeInTheDocument();
  });

  it("opens above the hero, which stays the current Period's, and asks for no Period", async () => {
    const state = signedIn();
    await home(state);
    await picker();
    expect(
      await screen.findByRole("region", { name: enGB.dashboard.leftToSpendToday }),
    ).toBeInTheDocument();
    expect(state.dashboardRequests).toEqual([null]);
  });

  it("is not there when the Household has one Period", async () => {
    await home(
      signedIn({}, { currency: "IDR", ...currentPeriod(), trajectory: current.trajectory }),
    );
    await screen.findByRole("region", { name: enGB.dashboard.leftToSpendToday });
    expect(
      screen.queryByRole("combobox", { name: enGB.dashboard.period.label }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Period/ })).not.toBeInTheDocument();
  });

  it("goes back a Period with its arrow, into the URL, and asks for it by name", async () => {
    const state = signedIn();
    const view = await home(state);
    const user = userEvent.setup();
    await user.click(await arrow(previousTo(OCT)));
    expect(await outcomeHero()).toBeInTheDocument();
    expect(view.param("period")).toBe("2026-10");
    expect(state.dashboardRequests).toEqual([null, "2026-10"]);
    expect(await picker()).toHaveTextContent(OCT_SHORT);
    // Now both ways: September before it, the current Period after it.
    expect(await arrow(previousTo(SEP))).toBeEnabled();
    expect(await arrow(nextTo(NOV))).toBeEnabled();
  });

  it("disables previous on the first Period and next on the current one", async () => {
    await home(signedIn(), "/?period=2026-09");
    expect(await picker()).toHaveTextContent(SEP_SHORT);
    expect(await arrow(enGB.dashboard.period.previous)).toBeDisabled();
    expect(await arrow(nextTo(OCT))).toBeEnabled();
  });

  it("hands keyboard focus to the other arrow when one reaches the end", async () => {
    await home(signedIn(), "/?period=2026-10");
    const user = userEvent.setup();
    await user.click(await arrow(previousTo(SEP)));
    expect(await picker()).toHaveTextContent(SEP_SHORT);
    expect(await arrow(nextTo(OCT))).toHaveFocus();

    await user.click(await arrow(nextTo(OCT)));
    expect(await picker()).toHaveTextContent(OCT_SHORT);
    await user.click(await arrow(nextTo(NOV)));
    expect(await picker()).toHaveTextContent(NOV_SHORT);
    expect(await arrow(previousTo(OCT))).toHaveFocus();
  });

  it("holds the selector's row while a link to a past Period loads", async () => {
    server.use(...defaultHandlers(signedIn()));
    let answer: () => void = () => {};
    const held = new Promise<void>((resolve) => (answer = resolve));
    server.use(
      http.get("/api/dashboard", async ({ request }) => {
        await held;
        return HttpResponse.json(
          new URL(request.url).searchParams.get("period") === "2026-10" ? october : current,
        );
      }),
    );
    const { container } = renderApp("/?period=2026-10");
    await screen.findByRole("heading", { name: "Home" });
    expect(container.querySelector('div[aria-hidden="true"].h-11')).not.toBeNull();
    answer();
    expect(await picker()).toHaveTextContent(OCT_SHORT);
    expect(container.querySelector('div[aria-hidden="true"].h-11')).toBeNull();
  });

  it("picks any listed Period from the themed picker, the current one removing the parameter", async () => {
    const view = await home(signedIn());
    const user = userEvent.setup();
    await selectPick(user, await picker(), OCT_SHORT);
    expect(await outcomeHero()).toBeInTheDocument();
    expect(view.param("period")).toBe("2026-10");

    await selectPick(user, await picker(), NOV_SHORT);
    expect(
      await screen.findByRole("region", { name: enGB.dashboard.leftToSpendToday }),
    ).toBeInTheDocument();
    expect(view.param("period")).toBeNull();
  });

  it("offers every listed Period, the gap included, and no other", async () => {
    await home(signedIn());
    const user = userEvent.setup();
    await user.click(await picker());
    const names = (await screen.findAllByRole("option")).map((o) => o.textContent);
    expect(names).toEqual([SEP_SHORT, OCT_SHORT, NOV_SHORT]);
  });

  it("returns to the current Period with next, and the parameter goes", async () => {
    const view = await home(signedIn(), "/?period=2026-10");
    const user = userEvent.setup();
    await user.click(await arrow(nextTo(NOV)));
    expect(
      await screen.findByRole("region", { name: enGB.dashboard.leftToSpendToday }),
    ).toBeInTheDocument();
    expect(view.param("period")).toBeNull();
  });

  it("works with back and forward", async () => {
    const view = await home(signedIn());
    const user = userEvent.setup();
    await user.click(await arrow(previousTo(OCT)));
    await outcomeHero();
    await user.click(await arrow(previousTo(SEP)));
    await screen.findByText(enGB.dashboard.period.noBudget);
    expect(view.param("period")).toBe("2026-09");

    act(() => view.navigate(-1));
    expect(await outcomeHero()).toBeInTheDocument();
    expect(view.param("period")).toBe("2026-10");
    act(() => view.navigate(-1));
    expect(
      await screen.findByRole("region", { name: enGB.dashboard.leftToSpendToday }),
    ).toBeInTheDocument();
    expect(view.param("period")).toBeNull();
    act(() => view.navigate(1));
    await outcomeHero();
    expect(view.param("period")).toBe("2026-10");
  });

  it("stays where it is while another Period loads", async () => {
    const state = signedIn();
    await home(state);
    const user = userEvent.setup();
    await user.click(await arrow(previousTo(OCT)));
    expect(await picker()).toBeInTheDocument();
    await outcomeHero();
  });
});

describe("a past Period with a Budget", () => {
  it("reads as its outcome: spent of the Daily Pool, with no allowance and no days left", async () => {
    await home(signedIn(), "/?period=2026-10");
    const dial = dialOf(within(await outcomeHero()), enGB.dashboard.faces.outcome);
    expect(dial.getByText("Rp4,500,000")).toBeInTheDocument();
    expect(dial.getByText("of Rp6,000,000")).toBeInTheDocument();
    // Drawn along the ring, and read once more plainly to a screen reader.
    expect(dial.getAllByText("75% spent")).toHaveLength(2);
    expect(dial.getByText(enGB.dashboard.state.afloat)).toBeInTheDocument();
    for (const gone of [/left to spend/i, /days? left/, /allowance/i, /remaining/i]) {
      expect(screen.queryByText(gone)).not.toBeInTheDocument();
    }
    expect(
      screen.queryByRole("region", { name: enGB.dashboard.leftToSpendToday }),
    ).not.toBeInTheDocument();
  });

  it("names its dial face Outcome, and its figures the server's", async () => {
    await home(signedIn(), "/?period=2026-10");
    const hero = within(await outcomeHero());
    expect(hero.getAllByRole("group").map((g) => g.getAttribute("aria-label"))).toEqual([
      enGB.dashboard.faces.outcome,
      enGB.dashboard.faces.figures,
      enGB.dashboard.chart.title,
      enGB.dashboard.bars.title,
    ]);
    // The Figures face's rows: the bar face's legend names its Baseline line too.
    const figures = within(hero.getByRole("group", { name: enGB.dashboard.faces.figures }));
    const row = (label: string) => figures.getByText(label, { selector: "span" }).closest("li")!;
    expect(row(enGB.budget.dailyPool)).toHaveTextContent("Rp6,000,000");
    expect(row(enGB.dashboard.outcome.spent)).toHaveTextContent("Rp4,500,000");
    expect(row(enGB.dashboard.baseline)).toHaveTextContent("Rp193,548");
    expect(row(enGB.dashboard.pace.label)).toHaveTextContent("Rp1,500,000 surplus");
    expect(row(enGB.dashboard.pace.daysLabel)).toHaveTextContent("7.8-day surplus");
    expect(screen.queryByText(enGB.dashboard.pace.startsTomorrow)).not.toBeInTheDocument();
  });

  it("has the whole chart, every day settled and none in progress", async () => {
    await home(signedIn(), "/?period=2026-10");
    const image = await within(
      await screen.findByRole("group", { name: enGB.dashboard.chart.title }),
    ).findByRole("img");
    expect(image).toHaveAttribute("aria-label", "Rp1,500,000 surplus against the target");
    const rows = within(
      await screen.findByRole("table", { name: enGB.dashboard.chart.label }),
    ).getAllByRole("row");
    expect(rows).toHaveLength(31 + 1);
    expect(screen.queryByText(enGB.dashboard.chart.inProgress)).not.toBeInTheDocument();
  });

  it("lists that Period's Daily spending, Commitments and Pockets as sent", async () => {
    await home(signedIn(), "/?period=2026-10");
    await outcomeHero();
    expect(screen.getByText("Rp1,200,000 / Rp2,000,000 (60%)")).toBeInTheDocument();
    expect(screen.getByText("Rent")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: enGB.dashboard.pockets })).toBeInTheDocument();
    expect(screen.getByText("Cash")).toBeInTheDocument();
  });

  it("has one way to write: the link to that Period's Budget, and no edit or add here", async () => {
    await home(signedIn(), "/?period=2026-10");
    await outcomeHero();
    const main = within(document.querySelector("main")!);
    // Every other link reads: a Category's Expenses in that same Period (#192).
    const hrefs = main.getAllByRole("link").map((l) => l.getAttribute("href"));
    expect(hrefs.filter((h) => !h?.startsWith("/expenses?"))).toEqual(["/budget?period=2026-10"]);
    for (const h of hrefs.filter((h) => h?.startsWith("/expenses?"))) {
      expect(h).toMatch(/&period=2026-10$/);
    }
    expect(main.queryByRole("button", { name: /edit|add|set|save/i })).not.toBeInTheDocument();
  });

  it("reads its own Totals under the hero: Daily spending, Commitments and All spending, none a link", async () => {
    await home(signedIn(), "/?period=2026-10");
    await outcomeHero();
    const rows = within(
      screen.getByRole("region", { name: enGB.dashboard.totals.title }),
    ).getAllByRole("listitem");
    expect(rows).toHaveLength(3);
    expect(rows[0]).toHaveTextContent("Daily spending");
    expect(within(rows[0]!).getByText("Rp4,500,000 / Rp6,000,000 (75%)")).toBeInTheDocument();
    expect(within(rows[1]!).getByText("Rp1,000,000 / Rp1,000,000 (100%)")).toBeInTheDocument();
    expect(within(rows[2]!).getByText("Rp5,500,000 / Rp7,000,000 (78%)")).toBeInTheDocument();
    for (const row of rows) expect(row.querySelector("a,button")).toBeNull();
  });

  it("shows what a fully committed Period shows, minus today's figures: the two it always states", async () => {
    const full: Dashboard = {
      ...october,
      outcome: { daily_pool: "-100000.0000", settled_spend: "250000.0000" },
    };
    await home(signedIn({ pastDashboards: { "2026-10": full } }), "/?period=2026-10");
    const dial = dialOf(within(await outcomeHero()), enGB.dashboard.faces.outcome);
    expect(dial.getByText("Rp250,000")).toBeInTheDocument();
    // No pool to speak of, so no "of", no share of it, no State and no pace.
    expect(dial.queryByText(/^of /)).not.toBeInTheDocument();
    expect(dial.queryByText(/spent$/)).not.toBeInTheDocument();
    for (const state of Object.values(enGB.dashboard.state)) {
      expect(dial.queryByText(state)).not.toBeInTheDocument();
    }
    expect(screen.queryByText(enGB.dashboard.baseline)).not.toBeInTheDocument();
    expect(screen.queryByText(enGB.dashboard.pace.label)).not.toBeInTheDocument();
    expect(screen.queryByText(enGB.dashboard.pace.daysLabel)).not.toBeInTheDocument();
  });
});

describe("a gap", () => {
  it("reads as no Budget for that Period, with one link to set it", async () => {
    const state = signedIn();
    await home(state, "/?period=2026-09");
    expect(await screen.findByText(enGB.dashboard.period.noBudget)).toBeInTheDocument();
    expect(await picker()).toHaveTextContent(SEP_SHORT);
    expect(screen.queryByText(enGB.dashboard.noBudget)).not.toBeInTheDocument();
    expect(
      screen.queryByRole("link", { name: enGB.dashboard.noBudgetLink }),
    ).not.toBeInTheDocument();
    expect(
      within(document.querySelector("main")!)
        .getAllByRole("link")
        .map((l) => l.getAttribute("href")),
    ).toEqual(["/budget?period=2026-09"]);
    expect(
      screen.queryByRole("region", { name: enGB.dashboard.outcome.spent }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("region", { name: enGB.dashboard.leftToSpendToday }),
    ).not.toBeInTheDocument();
  });

  it("is still the current Period's own words when that Period has no Budget", async () => {
    const none: Dashboard = { currency: "IDR", period: { ...nov, has_budget: false }, periods };
    await home(signedIn({}, none));
    expect(await screen.findByText(enGB.dashboard.noBudget)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: enGB.dashboard.noBudgetLink })).toBeInTheDocument();
    expect(await picker()).toHaveTextContent(NOV_SHORT);
  });
});

describe("a Period the server refuses", () => {
  it.each([
    ["malformed", "2026-13"],
    ["not a label at all", "last-month"],
    ["in the future", "2027-01"],
    ["before the first Period", "2019-01"],
  ])("falls back to the current Period when it is %s", async (_why, bad) => {
    const state = signedIn();
    const view = await home(state, `/?period=${bad}`);
    expect(
      await screen.findByRole("region", { name: enGB.dashboard.leftToSpendToday }),
    ).toBeInTheDocument();
    expect(view.param("period")).toBeNull();
    // Asked once for the bad label, then for the current Period, and no more.
    expect(state.dashboardRequests).toEqual([bad, null]);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("replaces the entry, so back does not return to it", async () => {
    const view = await home(signedIn(), "/?period=2026-13");
    await screen.findByRole("region", { name: enGB.dashboard.leftToSpendToday });
    act(() => view.navigate(-1));
    // Nothing behind it: the memory history stays on the one entry.
    expect(view.param("period")).toBeNull();
    expect(
      screen.getByRole("region", { name: enGB.dashboard.leftToSpendToday }),
    ).toBeInTheDocument();
  });

  it("drops a label that names the current Period, since absent is current", async () => {
    const view = await home(signedIn(), "/?period=2026-11");
    await waitFor(() => expect(view.param("period")).toBeNull());
    expect(
      await screen.findByRole("region", { name: enGB.dashboard.leftToSpendToday }),
    ).toBeInTheDocument();
  });

  it("still says so when the read fails for another reason", async () => {
    server.use(...defaultHandlers(signedIn()));
    server.use(
      http.get("/api/dashboard", () => HttpResponse.json({ code: "INTERNAL" }, { status: 500 })),
    );
    const view = renderApp("/?period=2026-10");
    expect(await screen.findByRole("alert")).toHaveTextContent(enGB.errors.INTERNAL);
    expect(view.param("period")).toBe("2026-10");
  });
});

describe("in Indonesian", () => {
  it("words the selector, the outcome and a gap in the drafted terms", async () => {
    const state = signedIn({}, current, "id-ID");
    const view = await home(state);
    const sepId = "1 September sampai 30 September 2026";
    const octId = "1 Oktober sampai 31 Oktober 2026";
    expect(await picker(idID.dashboard.period.label)).toHaveTextContent("1 Nov sampai 30 Nov 2026");
    const user = userEvent.setup();
    await user.click(await arrow(idID.dashboard.period.previousTo.replace("{{label}}", octId)));
    const hero = within(await screen.findByRole("region", { name: idID.dashboard.outcome.spent }));
    const dial = dialOf(hero, idID.dashboard.faces.outcome);
    expect(dial.getByText("Rp4.500.000")).toBeInTheDocument();
    expect(dial.getByText("dari Rp6.000.000")).toBeInTheDocument();
    expect(dial.getAllByText("75% terpakai")).toHaveLength(2);
    expect(dial.getByText(idID.dashboard.state.afloat)).toBeInTheDocument();
    expect(hero.getAllByRole("group").map((g) => g.getAttribute("aria-label"))).toEqual([
      idID.dashboard.faces.outcome,
      idID.dashboard.faces.figures,
      idID.dashboard.chart.title,
      idID.dashboard.bars.title,
    ]);

    await user.click(await arrow(idID.dashboard.period.previousTo.replace("{{label}}", sepId)));
    expect(await screen.findByText(idID.dashboard.period.noBudget)).toBeInTheDocument();
    expect(await arrow(idID.dashboard.period.previous)).toBeDisabled();
    expect(view.param("period")).toBe("2026-09");
  });
});

describe("retryUnlessRefused", () => {
  it("never asks again for a Period the server refused, and retries the rest as before", () => {
    const refused = new ApiError(400, "VALIDATION", { field: "period", rule: "invalid" });
    const down = new ApiError(500, "INTERNAL");
    expect(retryUnlessRefused(0, refused)).toBe(false);
    expect(retryUnlessRefused(0, down)).toBe(true);
    expect(retryUnlessRefused(2, down)).toBe(true);
    expect(retryUnlessRefused(3, down)).toBe(false);
    expect(createQueryClient().getDefaultOptions().queries?.retry).toBe(retryUnlessRefused);
  });
});
