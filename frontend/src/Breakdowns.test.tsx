import { describe, expect, it } from "vitest";
import { screen, within } from "@testing-library/react";
import type { CategoryFigure, Dashboard, PocketFigure } from "@/api/client";
import { alice, currentPeriod, defaultHandlers, server, type State } from "@/test/server";
import { renderApp } from "@/test/render";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";

// Home's Daily spending and Pockets (#155 PR 7, D7): the server's two lists,
// shown in the order they came, as spent or, where there is an allocation,
// "spent / allocation (pct)" over a share bar (ruled 28 Nov 2026).

const food: CategoryFigure = {
  category_id: "0192f0a0-0000-7000-8000-0000000000c1",
  category_display_name: "Food",
  active: true,
  spent: "40000.0000",
  allocation: "1500000.0000",
};
const snacks: CategoryFigure = {
  category_id: "0192f0a0-0000-7000-8000-0000000000c2",
  category_display_name: "Snacks",
  active: false,
  spent: "16000.0000",
};
const uncategorised: CategoryFigure = { spent: "45000.0000" };
const wallet: PocketFigure = {
  pocket_id: "0192f0a0-0000-7000-8000-0000000000b1",
  pocket_display_name: "Wallet",
  active: true,
  spent: "3107000.0000",
};
const oldCard: PocketFigure = {
  pocket_id: "0192f0a0-0000-7000-8000-0000000000b2",
  pocket_display_name: "Old card",
  active: false,
  spent: "4000.0000",
};

const dashboardOf = (over: Partial<Dashboard> = {}): Dashboard => ({
  currency: "IDR",
  ...currentPeriod(),
  trajectory: {
    left_to_spend_today: "203448.2758",
    todays_allowance: "203448.2758",
    days_remaining: 17,
    remaining_daily_pool: "3458620.7586",
    baseline_daily_budget: "100000.0000",
    today_elapsed_share: "25",
  },
  ...over,
});

async function home(dashboard: Dashboard, locale: "en-GB" | "id-ID" = "en-GB") {
  const state: State = {
    signedIn: true,
    me: { ...alice, locale, household: { ...alice.household, allowance_mode: "adaptive" } },
    dashboard,
  };
  server.use(...defaultHandlers(state));
  const view = renderApp("/");
  await screen.findByRole("heading", { name: locale === "id-ID" ? "Beranda" : "Home" });
  await screen.findByRole("region", {
    name: locale === "id-ID" ? idID.dashboard.dailySpending : enGB.dashboard.dailySpending,
  });
  return view;
}

const section = (name: string) => within(screen.getByRole("region", { name }));
const rowsOf = (name: string) => section(name).queryAllByRole("listitem");

describe("Daily spending", () => {
  it("is a section titled Daily spending after the State, with one row per figure, in the order sent", async () => {
    await home(dashboardOf({ categories: [uncategorised, food, snacks] }));
    expect(screen.getByRole("heading", { level: 2, name: "Daily spending" })).toBeInTheDocument();
    const rows = rowsOf("Daily spending");
    expect(rows).toHaveLength(3);
    expect(rows[0]).toHaveTextContent("Uncategorised");
    expect(rows[1]).toHaveTextContent("Food");
    expect(rows[2]).toHaveTextContent("Snacks");
    // After the supporting figures, the last thing on Home for now.
    const main = document.querySelector("main")!.textContent!;
    expect(main.indexOf("Remaining Daily Pool")).toBeGreaterThanOrEqual(0);
    expect(main.indexOf("Remaining Daily Pool")).toBeLessThan(main.indexOf("Daily spending"));
    expect(main.indexOf("Daily spending")).toBeLessThan(main.indexOf("Pockets"));
  });

  it("keeps the server's order, whatever the figures are", async () => {
    await home(
      dashboardOf({ categories: [snacks, food] }), // the larger is second: not re-sorted here
    );
    const rows = rowsOf("Daily spending");
    expect(rows[0]).toHaveTextContent("Snacks");
    expect(rows[1]).toHaveTextContent("Food");
  });

  it("shows spent / allocation (percent) where there is an allocation, and spent alone where not", async () => {
    await home(dashboardOf({ categories: [food, snacks] }));
    const [foodRow, snacksRow] = rowsOf("Daily spending");
    const figure = within(foodRow!).getByText("Rp40,000 / Rp1,500,000 (2%)");
    expect(figure.className).toContain("tabular-nums");
    expect(figure).not.toHaveTextContent("Food");
    expect(within(snacksRow!).getByText("Rp16,000")).toBeInTheDocument();
    expect(snacksRow!.textContent).not.toMatch(/\/|%|No allocation|Rp0/);
  });

  it("draws a share bar only under a Category with an allocation above zero", async () => {
    await home(
      dashboardOf({
        categories: [
          food,
          snacks,
          uncategorised,
          { ...food, category_id: "z", allocation: "0.0000" },
        ],
        pockets: [wallet],
      }),
    );
    const [foodRow, snacksRow, uncatRow, zeroRow] = rowsOf("Daily spending");
    expect(parseFloat(within(foodRow!).getByTestId("share-bar-fill").style.width)).toBeCloseTo(
      (40000 / 1500000 / 1.25) * 100,
    );
    for (const row of [snacksRow, uncatRow, zeroRow]) {
      expect(within(row!).queryByTestId("share-bar")).not.toBeInTheDocument();
    }
    expect(section("Pockets").queryByTestId("share-bar")).not.toBeInTheDocument();
  });

  it("shows an allocation of zero as an allocation, and a refund net as negative", async () => {
    await home(
      dashboardOf({
        categories: [{ ...food, spent: "-5000.0000", allocation: "0.0000" }],
      }),
    );
    const [row] = rowsOf("Daily spending");
    expect(within(row!).getByText("-Rp5,000 / Rp0")).toBeInTheDocument();
  });

  it("formats spent half-up, as every figure but the allowances, and never abbreviates", async () => {
    await home(
      dashboardOf({
        categories: [{ ...food, spent: "9999999.5000", allocation: "1500000.4999" }],
      }),
    );
    const [row] = rowsOf("Daily spending");
    expect(within(row!).getByText("Rp10,000,000 / Rp1,500,000 (666%)")).toBeInTheDocument();
  });

  it("wears an inactive Category as a muted title and the Inactive badge, as every list row does", async () => {
    await home(dashboardOf({ categories: [food, snacks] }));
    const [foodRow, snacksRow] = rowsOf("Daily spending");
    const title = within(snacksRow!).getByText("Snacks");
    expect(title.className).toContain("text-muted-foreground");
    expect(within(snacksRow!).getByText("Inactive")).toBeInTheDocument();
    expect(within(foodRow!).getByText("Food").className).not.toContain("text-muted-foreground");
    expect(within(foodRow!).queryByText("Inactive")).not.toBeInTheDocument();
  });

  it("shows spending with no Category as Uncategorised, in the muted title of an Expense row, never as a link", async () => {
    await home(dashboardOf({ categories: [uncategorised] }));
    const [row] = rowsOf("Daily spending");
    expect(row).toHaveTextContent("Uncategorised");
    expect(row).toHaveTextContent("Rp45,000");
    expect(within(row!).getByText("Uncategorised").className).toContain("text-muted-foreground");
    expect(within(row!).queryByText("Inactive")).not.toBeInTheDocument();
    expect(row!.querySelector("a,button")).toBeNull();
    expect(screen.queryByText(/needs a category/i)).not.toBeInTheDocument();
  });

  it("says what will appear when the server sent no row", async () => {
    await home(dashboardOf({ pockets: [wallet] }));
    expect(
      section("Daily spending").getByText("Nothing recorded yet this Period."),
    ).toBeInTheDocument();
    expect(rowsOf("Daily spending")).toHaveLength(0);
    expect(rowsOf("Pockets")).toHaveLength(1);
  });
});

describe("Pockets", () => {
  it("is a section titled Pockets with one row per figure, in the order sent", async () => {
    await home(dashboardOf({ pockets: [wallet, oldCard] }));
    expect(screen.getByRole("heading", { level: 2, name: "Pockets" })).toBeInTheDocument();
    const rows = rowsOf("Pockets");
    expect(rows).toHaveLength(2);
    expect(rows[0]).toHaveTextContent("Wallet");
    expect(rows[0]).toHaveTextContent("Rp3,107,000");
    expect(rows[1]).toHaveTextContent("Old card");
  });

  it("has no detail line: a Pocket has no allocation", async () => {
    await home(dashboardOf({ pockets: [wallet] }));
    expect(section("Pockets").queryByText(/\//)).not.toBeInTheDocument();
  });

  it("wears an inactive Pocket as a muted title and the Inactive badge", async () => {
    await home(dashboardOf({ pockets: [wallet, oldCard] }));
    const [walletRow, cardRow] = rowsOf("Pockets");
    expect(within(cardRow!).getByText("Old card").className).toContain("text-muted-foreground");
    expect(within(cardRow!).getByText("Inactive")).toBeInTheDocument();
    expect(within(walletRow!).queryByText("Inactive")).not.toBeInTheDocument();
  });

  it("says what will appear when the server sent no row", async () => {
    await home(dashboardOf({ categories: [food] }));
    expect(section("Pockets").getByText("Nothing recorded yet this Period.")).toBeInTheDocument();
  });
});

// The Totals section (#332, ruled 18 Dec 2026): the server's `daily_total`,
// `commitments` and `period_total` as three rows in the one figure form, in a
// card under the hero and before Daily spending, none of them a link. The
// percent is the one thing worked out here (D6, D7); the figures are the wire's.
describe("the Totals section", () => {
  const totals = {
    daily_total: { daily_pool: "4000000.0000", spent: "101000.0000" },
    commitments: {
      commitments_budget: "2500000.0000",
      paid: "3000000.0000",
      still_due: "-500000.0000",
      items: [],
    },
    period_total: { monthly_budget: "6500000.0000", spent: "3111000.0000" },
  } satisfies Partial<Dashboard>;

  it("is a section titled Totals under the hero and before Daily spending", async () => {
    await home(dashboardOf({ categories: [food], pockets: [wallet], ...totals }));
    expect(screen.getByRole("heading", { level: 2, name: "Totals" })).toBeInTheDocument();
    const main = document.querySelector("main")!.textContent!;
    expect(main.indexOf("Remaining Daily Pool")).toBeLessThan(main.indexOf("Totals"));
    expect(main.indexOf("Totals")).toBeLessThan(main.indexOf("Daily spending"));
  });

  it("has three rows in order, Daily spending, Commitments and All spending, as spent / whole (percent) over a share bar", async () => {
    await home(dashboardOf({ ...totals }));
    const rows = rowsOf("Totals");
    expect(rows).toHaveLength(3);
    expect(rows[0]).toHaveTextContent("Daily spending");
    expect(within(rows[0]!).getByText("Rp101,000 / Rp4,000,000 (2%)").className).toContain(
      "tabular-nums",
    );
    expect(rows[1]).toHaveTextContent("Commitments");
    expect(within(rows[1]!).getByText("Rp3,000,000 / Rp2,500,000 (120%)")).toBeInTheDocument();
    expect(rows[2]).toHaveTextContent("All spending");
    expect(within(rows[2]!).getByText("Rp3,111,000 / Rp6,500,000 (47%)")).toBeInTheDocument();
    for (const row of rows) {
      expect(within(row).getByTestId("share-bar")).toBeInTheDocument();
      expect(row.querySelector("a,button")).toBeNull();
    }
  });

  it("is one row, All spending, where the server sent no Commitments", async () => {
    await home(dashboardOf({ daily_total: totals.daily_total, period_total: totals.period_total }));
    const rows = rowsOf("Totals");
    expect(rows).toHaveLength(1);
    expect(rows[0]).toHaveTextContent("All spending");
    expect(within(rows[0]!).getByText("Rp3,111,000 / Rp6,500,000 (47%)")).toBeInTheDocument();
    expect(section("Totals").queryByText("Daily spending")).not.toBeInTheDocument();
  });

  it("is there with a Budget and nothing spent, the lists below it saying what will appear", async () => {
    await home(
      dashboardOf({
        daily_total: { daily_pool: "4000000.0000", spent: "0.0000" },
        period_total: { monthly_budget: "6500000.0000", spent: "0.0000" },
      }),
    );
    expect(within(rowsOf("Totals")[0]!).getByText("Rp0 / Rp6,500,000 (0%)")).toBeInTheDocument();
    expect(screen.getAllByText("Nothing recorded yet this Period.")).toHaveLength(2);
  });

  it("is not rendered at all where the server sent no total, and no empty state stands in", async () => {
    await home(dashboardOf({ categories: [food], pockets: [wallet] }));
    expect(screen.queryByRole("region", { name: "Totals" })).not.toBeInTheDocument();
    expect(screen.queryByText("Totals")).not.toBeInTheDocument();
  });

  it("is not a figure of Daily spending, Commitments or Pockets, each of which is a plain list", async () => {
    await home(
      dashboardOf({
        categories: [food, snacks],
        pockets: [wallet],
        ...totals,
        commitments: {
          ...totals.commitments,
          items: [
            {
              category_id: "0192f0a0-0000-7000-8000-0000000000c9",
              category_display_name: "Rent",
              active: true,
              allocation: "2500000.0000",
              paid: "3000000.0000",
              still_due: "-500000.0000",
            },
          ],
        },
      }),
    );
    expect(rowsOf("Daily spending")).toHaveLength(2);
    expect(rowsOf("Commitments")).toHaveLength(1);
    expect(rowsOf("Pockets")).toHaveLength(1);
    for (const name of ["Daily spending", "Commitments", "Pockets"]) {
      expect(section(name).queryByText("Total")).not.toBeInTheDocument();
    }
    // Each figure is on Home once.
    expect(screen.getAllByText("Rp3,000,000 / Rp2,500,000 (120%)")).toHaveLength(2);
  });

  it("reads past 100% as the share it is, with the bar's attention mark and no word of fault", async () => {
    await home(
      dashboardOf({
        daily_total: { daily_pool: "3000000.0000", spent: "3900000.0000" },
        period_total: { monthly_budget: "6500000.0000", spent: "3900000.0000" },
        commitments: totals.commitments,
      }),
    );
    const [row] = rowsOf("Totals");
    expect(within(row!).getByText("Rp3,900,000 / Rp3,000,000 (130%)")).toBeInTheDocument();
    expect(within(row!).getByTestId("share-bar-over")).toBeInTheDocument();
    expect(section("Totals").queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Totals" }).textContent).not.toMatch(
      /overspen|over budget|warning|careful/i,
    );
  });

  it("drops the percent against a Daily Pool at or below zero, and keeps the figures", async () => {
    await home(
      dashboardOf({
        daily_total: { daily_pool: "-1000000.0000", spent: "40000.0000" },
        period_total: { monthly_budget: "6000000.0000", spent: "40000.0000" },
        commitments: { ...totals.commitments, commitments_budget: "7000000.0000" },
      }),
    );
    const [row] = rowsOf("Totals");
    expect(row).toHaveTextContent("Rp40,000 / -Rp1,000,000");
    expect(row!.textContent).not.toContain("%");
  });

  it("states a net refund as a negative spent, toward zero, and formats half-up to sixteen digits", async () => {
    await home(
      dashboardOf({
        daily_total: { daily_pool: "3000000.0000", spent: "-330000.0000" },
        period_total: { monthly_budget: "9999999999999999.4999", spent: "1500000.9999" },
        commitments: totals.commitments,
      }),
    );
    const [daily, , all] = rowsOf("Totals");
    expect(daily).toHaveTextContent("-Rp330,000 / Rp3,000,000 (-11%)");
    expect(all).toHaveTextContent("Rp1,500,001 / Rp9,999,999,999,999,999 (0%)");
  });

  it("is worded in Indonesian, grouped with dots", async () => {
    await home(dashboardOf({ ...totals }), "id-ID");
    expect(screen.getByRole("heading", { level: 2, name: "Total" })).toBeInTheDocument();
    const rows = within(
      screen.getByRole("region", { name: idID.dashboard.totals.title }),
    ).getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("Pengeluaran harian");
    expect(within(rows[0]!).getByText("Rp101.000 / Rp4.000.000 (2%)")).toBeInTheDocument();
    expect(rows[1]).toHaveTextContent("Komitmen");
    expect(rows[2]).toHaveTextContent("Semua pengeluaran");
    expect(within(rows[2]!).getByText("Rp3.111.000 / Rp6.500.000 (47%)")).toBeInTheDocument();
  });
});

describe("both sections", () => {
  it("say so, each in its own place, on a Period with no spending at all", async () => {
    await home(dashboardOf());
    expect(screen.getAllByText("Nothing recorded yet this Period.")).toHaveLength(2);
    expect(screen.getByRole("heading", { name: "Daily spending" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Pockets" })).toBeInTheDocument();
  });

  it("are not on Home while there is no Monthly Budget: the server sent nothing, and Home asks for one", async () => {
    const state: State = {
      signedIn: true,
      me: alice,
      dashboard: { currency: "IDR", ...currentPeriod(false) },
    };
    server.use(...defaultHandlers(state));
    renderApp("/");
    await screen.findByText(enGB.dashboard.noBudget);
    expect(screen.queryByText("Daily spending")).not.toBeInTheDocument();
    expect(screen.queryByText("Pockets")).not.toBeInTheDocument();
    expect(screen.queryByText("Totals")).not.toBeInTheDocument();
  });

  it("derive nothing but the percent: no meter or difference, colour only past 100% of a bar, and no word of fault", async () => {
    await home(
      dashboardOf({
        categories: [food, snacks, uncategorised],
        pockets: [wallet, oldCard],
      }),
    );
    const main = document.querySelector("main")!;
    expect(
      main.querySelector("meter,progress,[role=progressbar],[role=meter],svg[role=img]"),
    ).toBeNull();
    // The share bar (ruled 28 Nov 2026) is a picture the figures already say:
    // hidden from assistive technology, its fill the one bg-primary and the
    // share past 100% the one attention colour.
    // The hero's card is --primary whatever the figures say (ruled 28 Nov 2026):
    // a surface, not a tone, so it is out of this audit.
    screen.getByRole("region", { name: "Left to spend today" }).remove();
    for (const bar of main.querySelectorAll("[data-testid=share-bar]")) {
      expect(bar).toHaveAttribute("aria-hidden", "true");
      bar.remove();
    }
    expect(
      main.querySelector(
        "[class*=attention],[class*=destructive],[class*=success],[class*=bg-primary]",
      ),
    ).toBeNull();
    expect(main.textContent).not.toMatch(
      /overspen|over budget|under budget|left of|remaining of|failed|should|careful|warning|streak|score/i,
    );
    // The figures shown are the wire's and no other: Food's 40,000 of 1,500,000
    // leaves no 1,460,000 anywhere.
    expect(main.textContent).not.toContain("1,460,000");
    expect(main.textContent).not.toContain("Rp61,000");
  });

  it("are no live region: a refetch announces nothing", async () => {
    await home(dashboardOf({ categories: [food], pockets: [wallet] }));
    const main = document.querySelector("main")!;
    expect(main.querySelector("[aria-live],[role=status],[role=alert]")).toBeNull();
  });
});

describe("in Indonesian", () => {
  it("words the sections, groups with dots, and names Uncategorised", async () => {
    await home(
      dashboardOf({ categories: [food, uncategorised, snacks], pockets: [wallet, oldCard] }),
      "id-ID",
    );
    expect(screen.getByRole("heading", { name: "Pengeluaran harian" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Kantong" })).toBeInTheDocument();
    const rows = within(
      screen.getByRole("region", { name: idID.dashboard.dailySpending }),
    ).getAllByRole("listitem");
    expect(within(rows[0]!).getByText("Rp40.000 / Rp1.500.000 (2%)")).toBeInTheDocument();
    expect(rows[1]).toHaveTextContent("Tanpa kategori");
    expect(within(rows[2]!).getByText(idID.pockets.inactive)).toBeInTheDocument();
  });

  it("says what will appear in Indonesian when a list is empty", async () => {
    await home(dashboardOf(), "id-ID");
    expect(screen.getAllByText(idID.dashboard.breakdownEmpty)).toHaveLength(2);
  });
});
