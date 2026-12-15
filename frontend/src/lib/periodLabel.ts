import type { TFunction } from "i18next";
import type { DashboardPeriod } from "@/api/client";
import { formatDateRange } from "@/lib/dates";

// A Period is named by its dates, the server's `starts_on` and `ends_on`, never
// by its `year_month`: that label is what the URL carries, and the month is not
// what a Period is (CONTEXT.md: a Period can start on the 25th).
// Abbreviated in the panel and its list so a Period fits one line (ruled
// 2 Dec 2026); the arrows' names keep the long form.
export function periodLabel(
  p: DashboardPeriod,
  t: TFunction,
  locale: string,
  short = false,
): string {
  return t("budget.window", formatDateRange(p.starts_on, p.ends_on, locale, short));
}
