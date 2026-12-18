import type { TFunction } from "i18next";
import type { ChartPoint } from "@/api/client";

// Which of the server's series the chart faces draw (#306). Every value here is a
// string the server sent, picked and never worked out: a day's spend is the
// server's `day_spent`, `day_spent_commitments` or `day_spent_all`, the flat
// Monthly Budget line is the figure the dashboard already carries. Nothing is
// added, subtracted or compared.

/** "Include Commitments" ticked on the line chart: two more lines, the flat
 * Monthly Budget (`period_total.monthly_budget`) and the all-spending actual
 * (`actual_all` of each point). The daily target and the daily actual stay. */
export type AllSpending = { monthlyBudget: string };

/** The line chart's words: its name is the pace sentence's neighbour in both
 * modes (the daily lines are drawn ticked too); only the lines' names change. */
export function lineWords(t: TFunction, all: boolean) {
  return {
    label: t("dashboard.chart.label"),
    target: t("dashboard.chart.target"),
    actual: all ? t("dashboard.dailySpending") : t("dashboard.chart.actual"),
    budget: t("fields.monthlyBudget"),
    all: t("dashboard.totals.all"),
  };
}

/** One bar: a Period Day's own spend as the server stated it, the daily bucket's,
 * the Commitments' and all spending's, and whether it is Today's, the day that
 * is not over. */
export type DayBar = {
  date: string;
  daily: string;
  commitments?: string;
  all?: string;
  inProgress: boolean;
};

/** One bar for every Period Day up to Today (the days that have a spend). */
export function barSeries(points: ChartPoint[]): DayBar[] {
  return points.flatMap((p) =>
    p.day_spent === undefined
      ? []
      : [
          {
            date: p.date,
            daily: p.day_spent,
            commitments: p.day_spent_commitments,
            all: p.day_spent_all,
            inProgress: p.in_progress === true,
          },
        ],
  );
}
