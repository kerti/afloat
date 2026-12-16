import { describe, expect, it } from "vitest";
import { screen, within } from "@testing-library/react";
import type { CommitmentFigure, Dashboard } from "@/api/client";
import { alice, currentPeriod, defaultHandlers, server, type State } from "@/test/server";
import { renderApp } from "@/test/render";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";

// Home's Commitments panel (#155 PR 9, D6, R16): the server's figures per
// Budget Period, as "paid / set aside (pct)" over a share bar (ruled 28 Nov
// 2026). Nothing else is derived, and no word says what the figures mean.

const rent: CommitmentFigure = {
  category_id: "0192f0a0-0000-7000-8000-0000000000c1",
  category_display_name: "Rent",
  active: true,
  allocation: "2000000.0000",
  paid: "1500000.0000",
  still_due: "500000.0000",
};
const school: CommitmentFigure = {
  category_id: "0192f0a0-0000-7000-8000-0000000000c2",
  category_display_name: "School",
  active: true,
  allocation: "1000000.0000",
  paid: "1000000.0000",
  still_due: "0.0000",
};
const tax: CommitmentFigure = {
  category_id: "0192f0a0-0000-7000-8000-0000000000c3",
  category_display_name: "Tax",
  active: false,
  allocation: "1000000.0000",
  paid: "1200000.0000",
  still_due: "-200000.0000",
};

const commitmentsOf = (items: CommitmentFigure[]): NonNullable<Dashboard["commitments"]> => ({
  commitments_budget: "4000000.0000",
  paid: "3700000.0000",
  still_due: "300000.0000",
  items,
});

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
    name: locale === "id-ID" ? idID.dashboard.commitments.title : enGB.dashboard.commitments.title,
  });
  return view;
}

const section = (name = "Commitments") => within(screen.getByRole("region", { name }));
const rowsOf = (name = "Commitments") => section(name).queryAllByRole("listitem");

describe("Commitments", () => {
  it("is a section titled Commitments with a totals row first, then one row per Commitment in the order sent", async () => {
    await home(dashboardOf({ commitments: commitmentsOf([rent, school, tax]) }));
    expect(screen.getByRole("heading", { level: 2, name: "Commitments" })).toBeInTheDocument();
    const rows = rowsOf();
    expect(rows).toHaveLength(4);
    expect(rows[0]).toHaveTextContent("Total");
    expect(rows[1]).toHaveTextContent("Rent");
    expect(rows[2]).toHaveTextContent("School");
    expect(rows[3]).toHaveTextContent("Tax");
  });

  it("goes after Daily spending and before Pockets, daily spending being what a person looks for first", async () => {
    await home(
      dashboardOf({
        commitments: commitmentsOf([rent]),
        categories: [{ spent: "1000.0000" }],
        chart: { points: [{ date: "2026-11-01", target: "100.0000", actual: "0.0000" }] },
      }),
    );
    const regions = screen
      .getAllByRole("region")
      .map((r) => r.querySelector("h2")?.textContent)
      .filter((name) => name !== undefined);
    expect(regions).toEqual(["Daily spending", "Commitments", "Pockets"]);
  });

  it("reads paid / set aside (percent), on one line beside the name", async () => {
    await home(dashboardOf({ commitments: commitmentsOf([rent, school, tax]) }));
    const [total, rentRow, schoolRow, taxRow] = rowsOf();
    expect(within(total!).getByText("Rp3,700,000 / Rp4,000,000 (92%)")).toBeInTheDocument();
    const figure = within(rentRow!).getByText("Rp1,500,000 / Rp2,000,000 (75%)");
    expect(figure.className).toContain("tabular-nums");
    expect(figure.className).toContain("text-sm");
    expect(figure).not.toHaveTextContent("Rent");
    expect(schoolRow).toHaveTextContent("Rp1,000,000 / Rp1,000,000 (100%)");
    expect(taxRow).toHaveTextContent("Rp1,200,000 / Rp1,000,000 (120%)");
    // The status words are gone (ruled 28 Nov 2026).
    expect(section().queryByText(/still due|Paid|set aside|paid of/)).not.toBeInTheDocument();
  });

  it("draws paid against the allocation as a share bar, the Total's too", async () => {
    await home(dashboardOf({ commitments: commitmentsOf([rent, tax]) }));
    const [total, rentRow, taxRow] = rowsOf();
    expect(within(total!).getByTestId("share-bar")).toBeInTheDocument();
    expect(within(rentRow!).getByTestId("share-bar-fill").style.width).toBe("60%");
    expect(within(rentRow!).queryByTestId("share-bar-over")).not.toBeInTheDocument();
    // Paid more than set aside: the share past 100% shows.
    expect(within(taxRow!).getByTestId("share-bar-over")).toBeInTheDocument();
  });

  it("floors the percent, so 100% only shows once the whole is paid", async () => {
    await home(
      dashboardOf({
        commitments: commitmentsOf([{ ...rent, paid: "1999999.9999", still_due: "0.0001" }]),
      }),
    );
    expect(rowsOf()[1]).toHaveTextContent("Rp2,000,000 / Rp2,000,000 (99%)");
  });

  it("shows an allocation of zero as it is, with no percent and no bar, and a refund as a negative paid", async () => {
    await home(
      dashboardOf({
        commitments: commitmentsOf([
          { ...school, allocation: "0.0000", paid: "-50000.0000", still_due: "50000.0000" },
        ]),
      }),
    );
    const row = rowsOf()[1]!;
    expect(within(row).getByText("-Rp50,000 / Rp0")).toBeInTheDocument();
    expect(within(row).queryByTestId("share-bar")).not.toBeInTheDocument();
  });

  it("wears an inactive Commitment as a muted title and the Inactive badge, as every list row does", async () => {
    await home(dashboardOf({ commitments: commitmentsOf([rent, tax]) }));
    const [, rentRow, taxRow] = rowsOf();
    expect(within(taxRow!).getByText("Tax").className).toContain("text-muted-foreground");
    expect(within(taxRow!).getByText("Inactive")).toBeInTheDocument();
    expect(within(rentRow!).getByText("Rent").className).not.toContain("text-muted-foreground");
    expect(within(rentRow!).queryByText("Inactive")).not.toBeInTheDocument();
  });

  it("leaves out an inactive Commitment with nothing set aside and nothing paid, and keeps one with either", async () => {
    const empty = {
      ...tax,
      category_id: "0192f0a0-0000-7000-8000-0000000000c4",
      category_display_name: "Trip",
      allocation: "0.0000",
      paid: "0.0000",
      still_due: "0.0000",
    };
    const paidOnly = {
      ...empty,
      category_id: "0192f0a0-0000-7000-8000-0000000000c5",
      category_display_name: "Visa",
      paid: "50000.0000",
      still_due: "-50000.0000",
    };
    const activeEmpty = {
      ...empty,
      category_id: "0192f0a0-0000-7000-8000-0000000000c6",
      category_display_name: "Gift",
      active: true,
    };
    await home(dashboardOf({ commitments: commitmentsOf([rent, empty, paidOnly, activeEmpty]) }));
    const names = rowsOf().map((r) => r.textContent ?? "");
    expect(names).toHaveLength(4);
    expect(names.join(" ")).not.toContain("Trip");
    expect(names[2]).toContain("Visa");
    expect(names[3]).toContain("Gift");
  });

  it("formats half-up and never abbreviates, to sixteen digits", async () => {
    await home(
      dashboardOf({
        commitments: {
          commitments_budget: "9999999999999999.4999",
          paid: "1500000.9999",
          still_due: "9999999998499998.5000",
          items: [
            { ...rent, allocation: "1500000.4999", paid: "1500000.9999", still_due: "-0.5000" },
          ],
        },
      }),
    );
    expect(
      within(rowsOf()[0]!).getByText("Rp1,500,001 / Rp9,999,999,999,999,999 (0%)"),
    ).toBeInTheDocument();
    expect(within(rowsOf()[1]!).getByText("Rp1,500,001 / Rp1,500,000 (100%)")).toBeInTheDocument();
  });

  it("says what will appear, and keeps its heading, when the server sent no Commitments", async () => {
    await home(dashboardOf());
    expect(screen.getByRole("heading", { level: 2, name: "Commitments" })).toBeInTheDocument();
    expect(section().getByText("Your Commitments will appear here.")).toBeInTheDocument();
    expect(rowsOf()).toHaveLength(0);
  });

  it("is not on Home while there is no Monthly Budget: the server sent nothing, and Home asks for one", async () => {
    const state: State = {
      signedIn: true,
      me: alice,
      dashboard: { currency: "IDR", ...currentPeriod(false) },
    };
    server.use(...defaultHandlers(state));
    renderApp("/");
    await screen.findByText(enGB.dashboard.noBudget);
    expect(screen.queryByText("Commitments")).not.toBeInTheDocument();
  });

  it("derives nothing but the percent: no meter, colour only past 100% of a bar, no word of fault, and no live region", async () => {
    await home(dashboardOf({ commitments: commitmentsOf([rent, school, tax]) }));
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
    expect(main.querySelector("[aria-live],[role=status],[role=alert]")).toBeNull();
    expect(main.textContent).not.toMatch(/overspen|over budget|failed|should|warning/i);
    // The figures shown are the wire's and the percent: no still due, no sum.
    expect(main.textContent).not.toContain("Rp500,000");
    expect(main.textContent).not.toContain("Rp3,000,000");
  });

  // A Commitment row opens the Expenses list filtered to it and this Period
  // (#192, E11); the Total is a sum of rows and opens nothing. No button.
  it("links each Commitment to its Expenses in this Period, and the Total to nothing", async () => {
    await home(dashboardOf({ commitments: commitmentsOf([rent, school, tax]) }));
    const [total, ...rows] = rowsOf();
    expect(total!.querySelector("a,button")).toBeNull();
    for (const row of rows) {
      expect(row.querySelector("button")).toBeNull();
      expect(row.querySelector("a")?.getAttribute("href")).toMatch(
        /^\/expenses\?category=[0-9a-f-]+&period=\d{4}-\d{2}$/,
      );
    }
  });
});

describe("in Indonesian", () => {
  it("words the panel and groups with dots", async () => {
    await home(dashboardOf({ commitments: commitmentsOf([rent, school, tax]) }), "id-ID");
    expect(screen.getByRole("heading", { level: 2, name: "Komitmen" })).toBeInTheDocument();
    const rows = section("Komitmen").getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent("Total");
    expect(within(rows[0]!).getByText("Rp3.700.000 / Rp4.000.000 (92%)")).toBeInTheDocument();
    expect(within(rows[1]!).getByText("Rp1.500.000 / Rp2.000.000 (75%)")).toBeInTheDocument();
    expect(within(rows[3]!).getByText(idID.pockets.inactive)).toBeInTheDocument();
  });

  it("says what will appear in Indonesian when the server sent none", async () => {
    await home(dashboardOf(), "id-ID");
    expect(screen.getByText(idID.dashboard.commitments.empty)).toBeInTheDocument();
  });
});
