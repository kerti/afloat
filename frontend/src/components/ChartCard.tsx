import { Component, lazy, Suspense, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { ChartPoint } from "@/api/client";
import { Loading } from "@/components/states";
import { MutedText } from "@/components/Text";
import { formatDate } from "@/lib/dates";
import { formatMoney } from "@/lib/money";
import { barSeries, lineWords, type AllSpending, type DayBar } from "@/components/chartSeries";

// The Period's cumulative target line against its actual line (PRD D5, #155 T8).
// Everything here is `points` from the server, shown and never derived: the
// drawing (ChartCardImpl) and the visually hidden table below both read the one
// `points` prop, so what a screen reader is told is what the picture is made of.
//
// The drawing is a lazy chunk: Recharts is imported by ChartCardImpl.tsx alone
// (a test holds that), so Home's first paint never waits for it and its entry
// chunk does not grow. The card is the one `role="img"` and carries the pace
// sentence as its name, or a neutral one when there is no pace. The table is
// its sibling, not its child: an image's children are presentational, and a
// table inside one would be read by no one. Recharts' keyboard layer is off in
// the Impl, because a focusable SVG inside an image is nested-interactive; the
// chart is supplementary, and the hero, the State and the pace carry the reading.
//
// Confirmed on the phone preview, #155 PR 8 (R17 approved the card and
// recharts): NoticeCard's card surface, rounded-lg border bg-card, at p-3 (Uruni cardClasses.ts card), the
// Impl's lines and legend as ChartCardImpl says. Precedent for the shape:
// Balances components/ui/chart.tsx and components/charts/*Impl.tsx.
const ChartCardImpl = lazy(() => import("./ChartCardImpl"));
// The bar face's drawing is in the same chunk, so the library is fetched once
// for both faces and imported nowhere else (chartIsLazy.test.ts).
const DayBarsImpl = lazy(() => import("./ChartCardImpl").then((m) => ({ default: m.DayBarsImpl })));

export type ChartCardProps = {
  points: ChartPoint[];
  currency: string;
  locale: string;
  // The pace sentence when there is one; the card names itself otherwise.
  paceSentence?: string;
  // "Include Commitments" ticked (#306): the Monthly Budget as a flat line and
  // All spending as a line, beside the daily target and the daily actual, which
  // stay. Absent, the daily bucket's line against the target line, as ever.
  allSpending?: AllSpending;
};

export function ChartCard({ points, currency, locale, paceSentence, allSpending }: ChartCardProps) {
  const { t } = useTranslation();
  const words = lineWords(t, allSpending !== undefined);
  return (
    <>
      <div
        role="img"
        aria-label={paceSentence ?? words.label}
        className="flex h-full flex-col justify-center"
      >
        <ChartBoundary>
          <Suspense fallback={<Loading />}>
            <ChartCardImpl points={points} currency={currency} locale={locale} all={allSpending} />
          </Suspense>
        </ChartBoundary>
      </div>
      <ChartTable points={points} currency={currency} locale={locale} all={allSpending} />
    </>
  );
}

// The same points as a table, for anyone the picture does not reach. Visually
// hidden, never display:none, so it stays in the accessibility tree. An absent
// actual (a day after Today) is an empty cell; Today's row says it is in progress.
// Ticked it has the two more columns the two more lines are: the Monthly Budget
// and All spending.
// The hiding is on a wrapping div, never on the table: a table ignores the 1px
// width and hidden overflow, so it keeps its full width (with sr-only's nowrap,
// wider than a phone) and the page scrolls sideways.
function ChartTable({
  points,
  currency,
  locale,
  all,
}: Omit<ChartCardProps, "allSpending" | "paceSentence"> & { all?: AllSpending }) {
  const { t } = useTranslation();
  const words = lineWords(t, all !== undefined);
  const money = (m: string | undefined) =>
    m === undefined ? "" : formatMoney(m, currency, locale);
  return (
    <div className="sr-only">
      <table>
        <caption>{words.label}</caption>
        <thead>
          <tr>
            <th scope="col">{t("dashboard.chart.date")}</th>
            <th scope="col">{words.target}</th>
            <th scope="col">{words.actual}</th>
            {all && <th scope="col">{words.budget}</th>}
            {all && <th scope="col">{words.all}</th>}
          </tr>
        </thead>
        <tbody>
          {points.map((p) => (
            <tr key={p.date}>
              <th scope="row">
                {formatDate(p.date, locale)}
                {p.in_progress ? `, ${t("dashboard.chart.inProgress")}` : ""}
              </th>
              <td>{money(p.target)}</td>
              <td>{money(p.actual)}</td>
              {all && <td>{money(all.monthlyBudget)}</td>}
              {all && <td>{money(p.actual_all)}</td>}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export type BarsCardProps = {
  points: ChartPoint[];
  currency: string;
  locale: string;
  // Ticked, every bar is stacked: the daily segment and the Commitments' on it.
  allSpending: boolean;
  // The Baseline Daily Budget the flat reference line is drawn at; absent while
  // fully committed and in Fixed allowance mode, ticked or not.
  baseline?: string;
};

// The hero's bar face (#306): one bar for every Period Day up to Today, the
// day's own spend as the server sent it. As the chart card: one `role="img"`
// and a visually hidden table of the same bars beside it. (Line comments, not a
// block: chartIsLazy.test.ts strips comments naively and the one above that
// names "charts/*Impl.tsx" would open a block comment for it.)
export function BarsCard({ points, currency, locale, allSpending, baseline }: BarsCardProps) {
  const { t } = useTranslation();
  const bars = barSeries(points);
  return (
    <>
      <div
        role="img"
        aria-label={t("dashboard.bars.label")}
        className="flex h-full flex-col justify-center"
      >
        <ChartBoundary>
          <Suspense fallback={<Loading />}>
            <DayBarsImpl
              bars={bars}
              stacked={allSpending}
              baseline={baseline}
              currency={currency}
              locale={locale}
            />
          </Suspense>
        </ChartBoundary>
      </div>
      <BarsTable bars={bars} stacked={allSpending} currency={currency} locale={locale} />
    </>
  );
}

function BarsTable({
  bars,
  stacked,
  currency,
  locale,
}: {
  bars: DayBar[];
  stacked: boolean;
  currency: string;
  locale: string;
}) {
  const { t } = useTranslation();
  const money = (m: string | undefined) =>
    m === undefined ? "" : formatMoney(m, currency, locale);
  return (
    <div className="sr-only">
      <table>
        <caption>{t("dashboard.bars.label")}</caption>
        <thead>
          <tr>
            <th scope="col">{t("dashboard.chart.date")}</th>
            {stacked ? (
              <>
                <th scope="col">{t("dashboard.dailySpending")}</th>
                <th scope="col">{t("dashboard.commitments.title")}</th>
                <th scope="col">{t("dashboard.totals.all")}</th>
              </>
            ) : (
              <th scope="col">{t("dashboard.bars.spent")}</th>
            )}
          </tr>
        </thead>
        <tbody>
          {bars.map((b) => (
            <tr key={b.date}>
              <th scope="row">
                {formatDate(b.date, locale)}
                {b.inProgress ? `, ${t("dashboard.chart.inProgress")}` : ""}
              </th>
              <td>{money(b.daily)}</td>
              {stacked && <td>{money(b.commitments)}</td>}
              {stacked && <td>{money(b.all)}</td>}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

// A chunk that fails to load (offline on a first visit, a deploy that retired the
// file the page asks for) must not take Home with it: React rethrows a rejected
// lazy import to the nearest boundary, and the app has none. The table still
// says everything the picture would.
class ChartBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  render() {
    return this.state.failed ? <ChartUnavailable /> : this.props.children;
  }
}

function ChartUnavailable() {
  const { t } = useTranslation();
  return <MutedText>{t("dashboard.chart.unavailable")}</MutedText>;
}
