import { describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ChartPoint, Dashboard } from "@/api/client";
import { alice, currentPeriod, defaultHandlers, server, type State } from "@/test/server";
import { renderApp } from "@/test/render";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";

// "Include Commitments" and the bar face (#306): the server sends every series
// (`actual`, `actual_all`, `day_spent`, `day_spent_commitments`, `day_spent_all`),
// and the checkbox is a layer toggle: it adds the Monthly Budget and All spending
// to the line chart and stacks the Commitments' segment on each bar, and never
// takes the daily layer away. The tests read the faces'
// tables, the documents' structure and the drawn marks, not pixels.

// A 30-day Period, Today the 14th, a Monthly Budget of 3.000.000 and a Daily Pool
// of 2.000.000 (a target of 66.666 a day). Test data in plain numbers; the app
// derives none of it. Daily spend: 40.000 on the 3rd, a 15.000 refund on the
// 5th (a negative day), 7.000 today. Commitments: a 1.000.000 rent on the 1st and
// a 3.000 payment today.
const money = (n: number) => n.toFixed(4);
const daily: Record<number, number> = { 3: 40000, 5: -15000, 14: 7000 };
const commitment: Record<number, number> = { 1: 1000000, 14: 3000 };

function pointsOf(
  today = 14,
  spend: Record<number, number> = daily,
  committed: Record<number, number> = commitment,
): ChartPoint[] {
  let sum = 0;
  let sumAll = 0;
  return Array.from({ length: 30 }, (_, i) => {
    const day = i + 1;
    const point: ChartPoint = {
      date: `2026-11-${String(day).padStart(2, "0")}`,
      target: money((2000000 / 30) * day),
    };
    if (day <= today) {
      const d = spend[day] ?? 0;
      const c = committed[day] ?? 0;
      sum += d;
      sumAll += d + c;
      point.actual = money(sum);
      point.actual_all = money(sumAll);
      point.day_spent = money(d);
      point.day_spent_commitments = money(c);
      point.day_spent_all = money(d + c);
    }
    if (day === today) point.in_progress = true;
    return point;
  });
}

function dashboardOf(
  options: { baseline?: string | null; periodTotal?: boolean; points?: ChartPoint[] } = {},
): Dashboard {
  const { baseline = "66666.6666", periodTotal = true, points = pointsOf() } = options;
  return {
    currency: "IDR",
    ...currentPeriod(),
    trajectory: {
      left_to_spend_today: "59666.6666",
      todays_allowance: "66666.6666",
      days_remaining: 17,
      remaining_daily_pool: "1975000.0000",
      today_elapsed_share: "25",
      state: "afloat",
      trajectory_variance: "910000.0000",
      buffer_days: "13.6500",
      ...(baseline === null ? {} : { baseline_daily_budget: baseline }),
    },
    daily_total: { daily_pool: "2000000.0000", spent: "32000.0000" },
    ...(periodTotal
      ? { period_total: { monthly_budget: "3000000.0000", spent: "1035000.0000" } }
      : {}),
    chart: { points },
  };
}

const signedIn = (dashboard: Dashboard, locale: "en-GB" | "id-ID" = "en-GB"): State => ({
  signedIn: true,
  me: { ...alice, locale },
  dashboard,
});

const strings = enGB.dashboard;

async function home(state: State) {
  server.use(...defaultHandlers(state));
  const view = renderApp("/");
  await screen.findByRole("heading", { name: state.me.locale === "id-ID" ? "Beranda" : "Home" });
  await screen.findByRole("region", {
    name: state.me.locale === "id-ID" ? idID.dashboard.leftToSpendToday : strings.leftToSpendToday,
  });
  return view;
}

const KEY = "afloat.includeCommitments";

const hero = async () =>
  within(await screen.findByRole("region", { name: enGB.dashboard.leftToSpendToday }));
const face = async (name: string) => (await hero()).getByRole("group", { name });
const checkbox = (name = strings.includeCommitments) => screen.queryByRole("checkbox", { name });
// The dots are the way to a face without a swipe.
const goTo = async (name: string) => {
  await userEvent.setup().click(screen.getByRole("button", { name }));
};

const cellsOf = (table: HTMLElement) =>
  within(table)
    .getAllByRole("row")
    .slice(1)
    .map((row) =>
      within(row)
        .getAllByRole("cell")
        .map((c) => c.textContent),
    );
const barsTable = () => screen.findByRole("table", { name: strings.bars.label });
const lineTable = () => screen.findByRole("table", { name: strings.chart.label });
const headersOf = (table: HTMLElement) =>
  within(table)
    .getAllByRole("columnheader")
    .map((h) => h.textContent);
const legendRowsOf = (face: HTMLElement) =>
  [...face.querySelectorAll(".recharts-default-legend")].map((row) =>
    [...row.querySelectorAll(".recharts-legend-item-text span")].map((x) => x.textContent),
  );
const legendOf = (face: HTMLElement) =>
  [...face.querySelectorAll(".recharts-legend-item-text span")].map((x) => x.textContent);

// A mark of the bar face's drawing: Recharts draws one rectangle for every bar.
const drawnBars = async () => {
  await waitFor(async () =>
    expect(
      (await face(strings.bars.title)).querySelector(".recharts-legend-item-text span"),
    ).not.toBeNull(),
  );
  return [...(await face(strings.bars.title)).querySelectorAll(".recharts-bar-rectangle path")];
};
const baselineDrawn = async () => {
  await drawnBars();
  return [...(await face(strings.bars.title)).querySelectorAll("path.recharts-line-curve")].filter(
    (p) => p.getAttribute("stroke-dasharray") === "6 4",
  );
};

describe("the checkbox", () => {
  it("is one checkbox, unticked, under both chart faces and under no other", async () => {
    await home(signedIn(dashboardOf()));
    // The dial and the Figures have no use for it.
    expect(checkbox()).not.toBeInTheDocument();
    await goTo(strings.faces.figures);
    expect(checkbox()).not.toBeInTheDocument();

    await goTo(strings.chart.title);
    expect(checkbox()).toBeInTheDocument();
    expect(checkbox()).not.toBeChecked();
    await goTo(strings.bars.title);
    expect(screen.getAllByRole("checkbox")).toHaveLength(1);
    expect(checkbox()).not.toBeChecked();
    // A checkbox, never a switch (the "Show inactive" rule).
    expect(screen.queryByRole("switch")).not.toBeInTheDocument();
  });

  it("is remembered on this device, and holds no money", async () => {
    const first = await home(signedIn(dashboardOf()));
    await goTo(strings.chart.title);
    await userEvent.setup().click(checkbox()!);
    expect(checkbox()).toBeChecked();
    expect(window.localStorage.getItem(KEY)).toBe("true");
    first.unmount();

    await home(signedIn(dashboardOf()));
    await goTo(strings.bars.title);
    expect(checkbox()).toBeChecked();

    await userEvent.setup().click(checkbox()!);
    expect(checkbox()).not.toBeChecked();
    expect(window.localStorage.getItem(KEY)).toBe("false");
  });

  it("still works for the session when storage throws", async () => {
    const set = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("quota");
    });
    try {
      await home(signedIn(dashboardOf()));
      await goTo(strings.chart.title);
      await userEvent.setup().click(checkbox()!);
      expect(checkbox()).toBeChecked();
      expect(headersOf(await lineTable())).toContain(strings.totals.all);
    } finally {
      set.mockRestore();
      // Storage works again: the next choice is kept there, and the session's own
      // (held only while it would not) is let go.
      await userEvent.setup().click(checkbox()!);
    }
    expect(checkbox()).not.toBeChecked();
    expect(window.localStorage.getItem(KEY)).toBe("false");
  });

  it("unticks when storage holds true but refuses the write", async () => {
    window.localStorage.setItem(KEY, "true");
    const set = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("quota");
    });
    try {
      await home(signedIn(dashboardOf()));
      await goTo(strings.chart.title);
      expect(checkbox()).toBeChecked();
      await userEvent.setup().click(checkbox()!);
      expect(checkbox()).not.toBeChecked();
    } finally {
      set.mockRestore();
      await userEvent.setup().click(checkbox()!);
      await userEvent.setup().click(checkbox()!);
    }
    expect(window.localStorage.getItem(KEY)).toBe("false");
  });

  it("is one choice for both faces", async () => {
    await home(signedIn(dashboardOf()));
    await goTo(strings.bars.title);
    await userEvent.setup().click(checkbox()!);
    await goTo(strings.chart.title);
    expect(checkbox()).toBeChecked();
    // Both tables moved with it: the line chart has its two more columns and the
    // bars their Commitments and all-spending columns.
    expect(cellsOf(await lineTable())[0]).toEqual([
      "Rp66,667",
      "Rp0",
      "Rp3,000,000",
      "Rp1,000,000",
    ]);
    expect(cellsOf(await barsTable())[0]).toEqual(["Rp0", "Rp1,000,000", "Rp1,000,000"]);
  });

  it("is worded in Indonesian", async () => {
    await home(signedIn(dashboardOf(), "id-ID"));
    await goTo(idID.dashboard.chart.title);
    expect(checkbox(idID.dashboard.includeCommitments)).toBeInTheDocument();
    expect(idID.dashboard.includeCommitments).toBe("Termasuk Komitmen");
    expect(idID.dashboard.bars.title).toBe("Pengeluaran per hari");
  });

  it("never changes the dial, the Figures or the State", async () => {
    await home(signedIn(dashboardOf()));
    const before = [
      (await face(strings.faces.dial)).textContent,
      (await face(strings.faces.figures)).textContent,
    ];
    expect(before[0]).toContain(strings.state.afloat);
    await goTo(strings.chart.title);
    await userEvent.setup().click(checkbox()!);
    expect([
      (await face(strings.faces.dial)).textContent,
      (await face(strings.faces.figures)).textContent,
    ]).toEqual(before);
  });
});

describe("the bar face", () => {
  it("is the fourth face, after the chart, and has its own image and table", async () => {
    await home(signedIn(dashboardOf()));
    const names = (await hero()).getAllByRole("group").map((g) => g.getAttribute("aria-label"));
    expect(names).toEqual([
      strings.faces.dial,
      strings.faces.figures,
      strings.chart.title,
      strings.bars.title,
    ]);
    const bars = await face(strings.bars.title);
    expect(within(bars).getByRole("img")).toHaveAttribute("aria-label", strings.bars.label);
    const table = await barsTable();
    expect(table.closest("[role=img]")).toBeNull();
    expect(table.parentElement!.className).toContain("sr-only");
  });

  it("is a loop: the dots reach it and the first face is still a dot away", async () => {
    await home(signedIn(dashboardOf()));
    await goTo(strings.bars.title);
    expect(screen.getByRole("button", { name: strings.bars.title })).toHaveAttribute(
      "aria-current",
      "true",
    );
    await goTo(strings.faces.dial);
    expect(screen.getByRole("button", { name: strings.faces.dial })).toHaveAttribute(
      "aria-current",
      "true",
    );
  });

  it("is absent with the chart: no chart, no bars and no checkbox", async () => {
    const { chart: _chart, ...noChart } = dashboardOf();
    void _chart;
    await home(signedIn(noChart));
    await screen.findByText("Remaining Daily Pool");
    expect(screen.queryByRole("group", { name: strings.bars.title })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: strings.bars.title })).not.toBeInTheDocument();
    expect(checkbox()).not.toBeInTheDocument();
  });

  it("has one bar for every Period Day up to Today, from the server's day_spent", async () => {
    await home(signedIn(dashboardOf()));
    const rows = cellsOf(await barsTable());
    expect(rows).toHaveLength(14);
    // The 1st holds the rent, which is not a daily bar; the 3rd 40.000; the 5th a refund.
    expect(rows[0]).toEqual(["Rp0"]);
    expect(rows[2]).toEqual(["Rp40,000"]);
    expect(rows[4]).toEqual(["-Rp15,000"]);
    expect(rows[13]).toEqual(["Rp7,000"]);
    // A day of nothing draws no rectangle: the 3rd, the 5th's refund and Today's.
    expect(await drawnBars()).toHaveLength(3);
  });

  it("is stacked when ticked: the daily segment, the Commitments' segment and all spending", async () => {
    window.localStorage.setItem(KEY, "true");
    await home(signedIn(dashboardOf()));
    const table = await barsTable();
    expect(headersOf(table)).toEqual([
      strings.chart.date,
      strings.dailySpending,
      strings.commitments.title,
      strings.totals.all,
    ]);
    const rows = cellsOf(table);
    expect(rows).toHaveLength(14);
    expect(rows[0]).toEqual(["Rp0", "Rp1,000,000", "Rp1,000,000"]); // the lumpy Commitment on day 1
    expect(rows[2]).toEqual(["Rp40,000", "Rp0", "Rp40,000"]);
    expect(rows[4]).toEqual(["-Rp15,000", "Rp0", "-Rp15,000"]);
    expect(rows[13]).toEqual(["Rp7,000", "Rp3,000", "Rp10,000"]); // the strings the server sent
    // Rectangles: the 1st's rent, the 3rd, the 5th's refund and, Today, two segments.
    expect(await drawnBars()).toHaveLength(5);
  });

  it("stacks a negative segment below the zero line, on its own side", async () => {
    window.localStorage.setItem(KEY, "true");
    // The 8th: 20.000 spent and a 10.000 Commitment refund.
    const points = pointsOf(14, { 8: 20000 }, { 8: -10000 });
    await home(signedIn(dashboardOf({ points })));
    const marks = await drawnBars();
    expect(marks).toHaveLength(2);
    const [up, down] = marks.map((m) => {
      const y = Number(m.getAttribute("y"));
      const h = Number(m.getAttribute("height"));
      return { top: Math.min(y, y + h), bottom: Math.max(y, y + h), h: Math.abs(h) };
    });
    expect(up!.h / down!.h).toBeCloseTo(2, 3);
    // The daily segment ends on the zero line and the refund hangs from it.
    expect(down!.top).toBeCloseTo(up!.bottom, 3);
    expect(down!.bottom).toBeGreaterThan(up!.bottom);
  });

  it("draws a negative day below the zero line, unclamped", async () => {
    await home(signedIn(dashboardOf()));
    // Recharts draws no rectangle for a day of nothing: the 3rd (spend), the 5th
    // (refund) and Today's remain. A rectangle is x, y, width and a signed height.
    const [spend, refund] = (await drawnBars()).map((m) => ({
      y: Number(m.getAttribute("y")),
      height: Number(m.getAttribute("height")),
    }));
    const zero = spend!.y + spend!.height; // the spend bar stands on the zero line
    // The refund starts at the zero line and hangs below it: no clamping, and
    // in proportion (15.000 against 40.000).
    expect(Math.min(refund!.y, refund!.y + refund!.height)).toBeCloseTo(zero, 3);
    expect(Math.max(refund!.y, refund!.y + refund!.height)).toBeGreaterThan(zero);
    expect(Math.abs(refund!.height) / spend!.height).toBeCloseTo(15000 / 40000, 3);
  });

  it("marks Today's bar as the line chart marks Today: open, outlined, dashed, and in progress", async () => {
    await home(signedIn(dashboardOf()));
    const marks = await drawnBars();
    const outlined = marks.filter((m) => m.getAttribute("stroke") === "var(--primary)");
    expect(outlined).toHaveLength(1);
    expect(marks[marks.length - 1]).toBe(outlined[0]);
    expect(outlined[0]!.getAttribute("fill")).toBe("var(--card)");
    expect(outlined[0]!.getAttribute("stroke-dasharray")).toBe("2 3");
    // The settled days are solid and primary.
    for (const m of marks.slice(0, -1)) {
      expect(m.getAttribute("fill")).toBe("var(--primary)");
      expect(m.getAttribute("stroke-dasharray")).toBeNull();
    }
    const rows = within(await barsTable())
      .getAllByRole("row")
      .slice(1);
    expect(rows.filter((r) => r.textContent?.includes(strings.chart.inProgress))).toHaveLength(1);
    expect(rows[13]).toHaveTextContent(strings.chart.inProgress);
  });

  it("marks both of Today's segments, ticked, as the line chart marks Today", async () => {
    window.localStorage.setItem(KEY, "true");
    await home(signedIn(dashboardOf()));
    // Recharts draws a series at a time: the daily segments (the 3rd, the 5th,
    // Today) and then the Commitments' (the 1st's rent, Today).
    const [d3, d5, dToday, c1, cToday] = await drawnBars();
    expect(dToday!.getAttribute("stroke")).toBe("var(--primary)");
    expect(cToday!.getAttribute("stroke")).toBe("var(--muted-foreground)");
    for (const m of [dToday!, cToday!]) {
      expect(m.getAttribute("fill")).toBe("var(--card)");
      expect(m.getAttribute("stroke-dasharray")).toBe("2 3");
    }
    // The settled days: the daily segment solid primary, the Commitments' striped
    // (a pattern, not a second colour, tells them apart).
    expect([d3, d5].map((m) => m!.getAttribute("fill"))).toEqual([
      "var(--primary)",
      "var(--primary)",
    ]);
    const stripes = c1!.getAttribute("fill")!.match(/^url\(#(.+)\)$/)?.[1];
    expect(stripes).toBeDefined();
    const pattern = (await face(strings.bars.title)).querySelector(`pattern[id="${stripes}"]`);
    expect(pattern?.querySelector("rect")).toHaveAttribute("fill", "var(--muted-foreground)");
    expect(c1!.getAttribute("stroke")).toBe("var(--muted-foreground)");
    for (const m of [d3!, d5!, c1!]) expect(m.getAttribute("stroke-dasharray")).toBeNull();
  });

  it("draws the Baseline Daily Budget as a flat dashed line, unticked", async () => {
    await home(signedIn(dashboardOf()));
    expect(await baselineDrawn()).toHaveLength(1);
    const legend = (await face(strings.bars.title)).querySelector(".recharts-legend-wrapper")!;
    expect(legend).toHaveTextContent(strings.baseline);
    // The Baseline on a row of its own, first: references above the values, as
    // on the line chart (ruled at the phone check).
    expect(legendRowsOf(await face(strings.bars.title))).toEqual([
      [strings.baseline],
      [strings.bars.title],
    ]);
  });

  it("keeps the Baseline line when ticked, and names the two segments", async () => {
    window.localStorage.setItem(KEY, "true");
    await home(signedIn(dashboardOf()));
    expect(await baselineDrawn()).toHaveLength(1);
    expect(legendRowsOf(await face(strings.bars.title))).toEqual([
      [strings.baseline],
      [strings.dailySpending, strings.commitments.title],
    ]);
  });

  it("leaves no empty legend row when there is no Baseline", async () => {
    await home(signedIn(dashboardOf({ baseline: null })));
    await drawnBars();
    expect(legendRowsOf(await face(strings.bars.title))).toEqual([[strings.bars.title]]);
  });

  it("draws no reference line in Fixed allowance mode, which has no Baseline", async () => {
    await home({
      ...signedIn(dashboardOf()),
      me: { ...alice, household: { ...alice.household, allowance_mode: "fixed" } },
    });
    expect(await drawnBars()).toHaveLength(3);
    expect(await baselineDrawn()).toHaveLength(0);
    const legend = (await face(strings.bars.title)).querySelector(".recharts-legend-wrapper")!;
    expect(legend).not.toHaveTextContent(strings.baseline);
  });

  it("draws no reference line while fully committed, ticked or not", async () => {
    for (const ticked of [false, true]) {
      window.localStorage.setItem(KEY, String(ticked));
      const view = await home(signedIn(dashboardOf({ baseline: null })));
      expect(await baselineDrawn()).toHaveLength(0);
      const legend = (await face(strings.bars.title)).querySelector(".recharts-legend-wrapper")!;
      expect(legend).not.toHaveTextContent(strings.baseline);
      view.unmount();
    }
  });

  it("holds the whole Period of a past one, every day a bar and none in progress", async () => {
    // A past Period: Today is the day after its last, so every point has its spend.
    const points = pointsOf(30).map((p) => {
      const { in_progress: _in, ...rest } = p;
      void _in;
      return rest;
    });
    await home(signedIn(dashboardOf({ points })));
    expect(cellsOf(await barsTable())).toHaveLength(30);
    expect(screen.queryByText(strings.chart.inProgress)).not.toBeInTheDocument();
  });
});

describe("the line chart under the checkbox", () => {
  const lines = async () =>
    [...(await face(strings.chart.title)).querySelectorAll("path.recharts-line-curve")].map(
      (p) => ({ stroke: p.getAttribute("stroke"), dash: p.getAttribute("stroke-dasharray") }),
    );
  const drawnLines = async () => {
    await waitFor(async () =>
      expect(
        (await face(strings.chart.title)).querySelector(".recharts-legend-item-text span"),
      ).not.toBeNull(),
    );
    return lines();
  };

  it("is as it was when unticked: the daily actual against the target line", async () => {
    await home(signedIn(dashboardOf()));
    const table = await lineTable();
    expect(headersOf(table)).toEqual([
      strings.chart.date,
      strings.chart.target,
      strings.chart.actual,
    ]);
    const rows = cellsOf(table);
    expect(rows[0]).toEqual(["Rp66,667", "Rp0"]);
    expect(rows[2]).toEqual(["Rp200,000", "Rp40,000"]);
    expect(rows[13]).toEqual(["Rp933,333", "Rp32,000"]);
    expect(rows[14]![1]).toBe(""); // nothing after Today
    expect(await drawnLines()).toHaveLength(3);
    expect(legendOf(await face(strings.chart.title))).toEqual([
      strings.chart.target,
      strings.chart.actual,
    ]);
  });

  it("adds the Monthly Budget and All spending when ticked, and keeps the daily lines", async () => {
    window.localStorage.setItem(KEY, "true");
    await home(signedIn(dashboardOf()));
    const table = await lineTable();
    expect(headersOf(table)).toEqual([
      strings.chart.date,
      strings.chart.target,
      strings.dailySpending,
      enGB.fields.monthlyBudget,
      strings.totals.all,
    ]);
    const rows = cellsOf(table);
    expect(rows).toHaveLength(30);
    // The daily target is still the diagonal, the daily actual is still the
    // daily bucket's; the flat line is the Monthly Budget on every day and All
    // spending carries the lumpy Commitment from day 1.
    expect(rows[0]).toEqual(["Rp66,667", "Rp0", "Rp3,000,000", "Rp1,000,000"]);
    expect(rows[2]).toEqual(["Rp200,000", "Rp40,000", "Rp3,000,000", "Rp1,040,000"]);
    expect(rows[13]).toEqual(["Rp933,333", "Rp32,000", "Rp3,000,000", "Rp1,035,000"]);
    expect(rows[14]).toEqual(["Rp1,000,000", "", "Rp3,000,000", ""]);
    // Two legend rows: the references, then the actuals (ruled at the phone check).
    const chartFace = await face(strings.chart.title);
    await waitFor(() => expect(legendRowsOf(chartFace)).toHaveLength(2));
    expect(legendRowsOf(chartFace)).toEqual([
      [strings.chart.target, enGB.fields.monthlyBudget],
      [strings.dailySpending, strings.totals.all],
    ]);
    // All spending's key is drawn as much wider as its band is (5 to 2).
    const keys = [...chartFace.querySelectorAll(".recharts-legend-item")];
    const iconOf = (name: string) =>
      keys.find((k) => k.textContent === name)!.querySelector(".recharts-legend-icon")!;
    expect(iconOf(strings.totals.all)).toHaveAttribute("stroke-width", "10");
    expect(iconOf(strings.dailySpending)).toHaveAttribute("stroke-width", "4");
  });

  it("tells the four lines apart by style, and marks Today on both actuals", async () => {
    window.localStorage.setItem(KEY, "true");
    await home(signedIn(dashboardOf()));
    const drawn = await drawnLines();
    expect(drawn).toHaveLength(6);
    expect(drawn).toEqual(
      expect.arrayContaining([
        { stroke: "var(--muted-foreground)", dash: "6 4" }, // the daily target
        { stroke: "var(--primary)", dash: null }, // the daily actual
        { stroke: "var(--primary)", dash: "2 3" }, // ... its last stretch
        { stroke: "var(--muted-foreground)", dash: "1 3" }, // the Monthly Budget
        { stroke: "var(--muted-foreground)", dash: null }, // All spending
        { stroke: "var(--muted-foreground)", dash: "2 3" }, // ... its last stretch
      ]),
    );
    const dots = [
      ...(await face(strings.chart.title)).querySelectorAll(".recharts-reference-dot circle"),
    ];
    expect(dots.map((d) => d.getAttribute("stroke")).sort()).toEqual([
      "var(--muted-foreground)",
      "var(--primary)",
    ]);
  });

  it("draws All spending under the daily actual, so a Period with no Commitment paid still shows the daily line", async () => {
    window.localStorage.setItem(KEY, "true");
    await home(signedIn(dashboardOf()));
    await drawnLines();
    // SVG paints in document order: the later path is on top.
    const curves = [
      ...(await face(strings.chart.title)).querySelectorAll("path.recharts-line-curve"),
    ];
    const solid = (stroke: string) =>
      curves.findIndex(
        (c) => c.getAttribute("stroke") === stroke && !c.getAttribute("stroke-dasharray"),
      );
    expect(solid("var(--muted-foreground)")).toBeGreaterThanOrEqual(0);
    expect(solid("var(--primary)")).toBeGreaterThan(solid("var(--muted-foreground)"));
    // ... and wider, so weight and not colour alone tells the two actuals apart.
    expect(curves[solid("var(--muted-foreground)")]).toHaveAttribute("stroke-width", "5");
    expect(curves[solid("var(--primary)")]).toHaveAttribute("stroke-width", "2");
  });

  it("is named by the pace sentence in both modes", async () => {
    await home(signedIn(dashboardOf()));
    const named = async () => within(await face(strings.chart.title)).getByRole("img");
    expect(await named()).toHaveAttribute("aria-label", "Rp910,000 surplus against the target");
    await goTo(strings.chart.title);
    await userEvent.setup().click(checkbox()!);
    expect(await named()).toHaveAttribute("aria-label", "Rp910,000 surplus against the target");
    expect(await lineTable()).toHaveAccessibleName(strings.chart.label);
  });

  it("is worded in Indonesian ticked", async () => {
    window.localStorage.setItem(KEY, "true");
    await home(signedIn(dashboardOf(), "id-ID"));
    const table = await screen.findByRole("table", { name: idID.dashboard.chart.label });
    expect(headersOf(table)).toEqual([
      idID.dashboard.chart.date,
      idID.dashboard.chart.target,
      idID.dashboard.dailySpending,
      idID.fields.monthlyBudget,
      idID.dashboard.totals.all,
    ]);
  });

  it("stays the two daily lines when the server sent no Monthly Budget to draw", async () => {
    window.localStorage.setItem(KEY, "true");
    await home(signedIn(dashboardOf({ periodTotal: false })));
    const table = await lineTable();
    expect(headersOf(table)).toEqual([
      strings.chart.date,
      strings.chart.target,
      strings.chart.actual,
    ]);
    expect(cellsOf(table)[2]).toEqual(["Rp200,000", "Rp40,000"]);
    expect(await drawnLines()).toHaveLength(3);
  });
});
