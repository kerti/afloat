import { type ReactElement, useId } from "react";
import { useTranslation } from "react-i18next";
import {
  Bar,
  CartesianGrid,
  Cell,
  DefaultLegendContent,
  type DefaultLegendContentProps,
  ComposedChart,
  Legend,
  Line,
  LineChart,
  ReferenceDot,
  ReferenceLine,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
  type TooltipContentProps,
  type XAxisTickContentProps,
} from "recharts";
import type { ChartPoint } from "@/api/client";
import { type AllSpending, type DayBar, lineWords } from "@/components/chartSeries";
import { formatDate } from "@/lib/dates";
import { currencyDecimals, formatMoney, formatMoneyCompact } from "@/lib/money";

// The drawing of ChartCard, and the only file that imports Recharts: it is its
// own lazy chunk. It draws what `points` says and derives no figure. The numbers
// handed to Recharts are positions on a page, converted once from the wire's
// strings below; nothing on the screen is formatted from them except the Y
// axis's ticks, which are axis positions in compact words with the currency's
// symbol ("Rp2.4M"). The tooltip and the table show the server's strings.
//
// Line style, not colour, tells the lines apart (PRD §9, D9): the target is
// dashed and muted, the actual solid and primary, and Today's last stretch
// (the day that is not over) is dashed again, ending in an open dot. Ticked
// ("Include Commitments", #306) two lines join them: the Monthly Budget, flat
// and dotted in the muted colour, and All spending, solid in the muted colour
// with the actual's Today treatment. No red, no green, no fill. Axis text is 12px (the Badge's size). The keyboard layer is
// off (accessibilityLayer={false}): the card is a role="img" and a focusable
// SVG inside one is nested-interactive. A touch or hover still opens the
// tooltip. Colours are tokens, as SVG presentation attributes (CSSOM-safe under a
// style-src without 'unsafe-inline'; no <style> element is rendered, which is
// what Balances' shadcn ChartStyle does and this does not).
const TARGET_DASH = "6 4";
const TODAY_DASH = "2 3";
// All spending is a wide band under the 2px daily actual: weight, not colour,
// tells the two actuals apart, and where they coincide the daily line rides it.
const ALL_WIDTH = 5;

// Recharts draws every line's key 4 wide in a 32-unit box; All spending's is as
// much wider as its band is than the daily line (5 to 2), so the key matches the
// line.
// A component, not a bare <line>: Recharts clones the icon with the whole legend
// item as props, which a DOM element would reject.
function AllSpendingKey() {
  return (
    <line
      x1={0}
      y1={16}
      x2={32}
      y2={16}
      strokeWidth={(4 * ALL_WIDTH) / 2}
      stroke="var(--muted-foreground)"
      fill="none"
      className="recharts-legend-icon"
    />
  );
}
const ALL_LEGEND_ICON = (<AllSpendingKey />) as unknown as ReactElement<SVGElement>;

// The legend in rows, each a list of the series' dataKeys (ruled at the phone
// check, #306): Recharts' own items, so the keys look as they always have.
function legendRows(rows: string[][], lineKeys = false) {
  return function LegendRows(props: DefaultLegendContentProps) {
    // A Legend-wide iconType would outrank a custom icon, so a line chart's
    // style rides on each item (`lineKeys`) instead.
    const payload = (props.payload ?? []).map((p) =>
      p.dataKey === "allSettled"
        ? { ...p, type: undefined, legendIcon: ALL_LEGEND_ICON }
        : lineKeys
          ? { ...p, type: "plainline" as const }
          : p,
    );
    return (
      <div>
        {rows
          .map((keys) => payload.filter((p) => keys.includes(String(p.dataKey))))
          .filter((row) => row.length > 0)
          .map((row) => (
            <DefaultLegendContent
              key={row.map((p) => String(p.dataKey)).join()}
              {...props}
              iconType={undefined}
              payload={row}
            />
          ))}
      </div>
    );
  };
}
const BUDGET_DASH = "1 3";

type Row = {
  date: string;
  target: number;
  // One series per stroke style: the days that are over, and the last stretch
  // into Today. They share Today's neighbour so the two meet.
  settled: number | null;
  today: number | null;
  // Ticked: the flat Monthly Budget, and All spending in the same two strokes.
  budget: number | null;
  allSettled: number | null;
  allToday: number | null;
  point: ChartPoint;
};

// The plotted rows. `Number()` is for position only: no figure is shown from it.
function rowsOf(points: ChartPoint[], all?: AllSpending): Row[] {
  const todayAt = points.findIndex((p) => p.in_progress === true);
  return points.map((point, i) => {
    const actual = point.actual === undefined ? null : Number(point.actual);
    const allActual =
      all === undefined || point.actual_all === undefined ? null : Number(point.actual_all);
    const overDay = todayAt < 0 || i < todayAt;
    const lastStretch = todayAt >= 0 && (i === todayAt || i === todayAt - 1);
    return {
      date: point.date,
      target: Number(point.target),
      settled: overDay ? actual : null,
      today: lastStretch ? actual : null,
      budget: all === undefined ? null : Number(all.monthlyBudget),
      allSettled: overDay ? allActual : null,
      allToday: lastStretch ? allActual : null,
      point,
    };
  });
}

export default function ChartCardImpl({
  points,
  currency,
  locale,
  all,
}: {
  points: ChartPoint[];
  currency: string;
  locale: string;
  all?: AllSpending;
}) {
  const { t } = useTranslation();
  const words = lineWords(t, all !== undefined);
  const rows = rowsOf(points, all);
  const today = rows.find((r) => r.point.in_progress === true);
  const decimals = currencyDecimals(currency);
  const edges = [points[0]?.date, points[points.length - 1]?.date].filter(
    (d): d is string => d !== undefined,
  );

  return (
    <ResponsiveContainer width="100%" height={220} initialDimension={{ width: 320, height: 220 }}>
      <LineChart
        data={rows}
        accessibilityLayer={false}
        margin={{ top: 8, right: 8, bottom: 0, left: 0 }}
      >
        <CartesianGrid vertical={false} stroke="var(--border)" />
        <XAxis
          dataKey="date"
          ticks={edges}
          tickLine={false}
          axisLine={{ stroke: "var(--border)" }}
          tickMargin={8}
          tick={(props: XAxisTickContentProps) => (
            <text
              x={props.x}
              y={props.y}
              dy={12}
              fontSize={12}
              fill="var(--muted-foreground)"
              textAnchor={props.index === 0 ? "start" : "end"}
            >
              {formatDate(props.payload.value, locale, false)}
            </text>
          )}
        />
        <YAxis
          width="auto"
          tickLine={false}
          axisLine={false}
          tickMargin={8}
          tickCount={4}
          allowDecimals={decimals > 0}
          domain={[(min: number) => Math.min(0, min), "auto"]}
          tick={{ fontSize: 12, fill: "var(--muted-foreground)" }}
          tickFormatter={(v: number) => formatMoneyCompact(v, currency, locale)}
        />
        <Tooltip
          cursor={{ stroke: "var(--border)" }}
          content={(props) => (
            <ChartTooltip {...props} currency={currency} locale={locale} words={words} all={all} />
          )}
        />
        <Legend
          verticalAlign="bottom"
          align="left"
          itemSorter={null}
          content={legendRows(
            all === undefined
              ? [["target", "settled"]]
              : [
                  ["target", "budget"],
                  ["settled", "allSettled"],
                ],
            true,
          )}
          wrapperStyle={{ fontSize: 12, paddingTop: 8 }}
          formatter={(value: string) => <span className="text-foreground">{value}</span>}
        />
        <Line
          dataKey="target"
          name={words.target}
          type="linear"
          stroke="var(--muted-foreground)"
          strokeWidth={2}
          strokeDasharray={TARGET_DASH}
          dot={false}
          activeDot={false}
          isAnimationActive={false}
        />
        <Line
          dataKey="settled"
          name={words.actual}
          type="linear"
          stroke="var(--primary)"
          strokeWidth={2}
          dot={false}
          activeDot={{ r: 4, fill: "var(--primary)", stroke: "var(--card)" }}
          connectNulls={false}
          isAnimationActive={false}
        />
        <Line
          dataKey="today"
          legendType="none"
          type="linear"
          stroke="var(--primary)"
          strokeWidth={2}
          strokeDasharray={TODAY_DASH}
          dot={false}
          activeDot={false}
          connectNulls={false}
          isAnimationActive={false}
        />
        {all !== undefined && (
          <>
            <Line
              dataKey="budget"
              name={words.budget}
              type="linear"
              stroke="var(--muted-foreground)"
              strokeWidth={2}
              strokeDasharray={BUDGET_DASH}
              dot={false}
              activeDot={false}
              isAnimationActive={false}
            />
            {/* Under the daily actual (Line's default zIndex is 400), so the two
                coincide as the daily line while no Commitment is paid; the legend
                keeps its order. */}
            <Line
              dataKey="allSettled"
              zIndex={390}
              name={words.all}
              type="linear"
              stroke="var(--muted-foreground)"
              strokeWidth={ALL_WIDTH}
              dot={false}
              activeDot={{ r: 4, fill: "var(--muted-foreground)", stroke: "var(--card)" }}
              connectNulls={false}
              isAnimationActive={false}
            />
            <Line
              dataKey="allToday"
              zIndex={390}
              legendType="none"
              type="linear"
              stroke="var(--muted-foreground)"
              strokeWidth={ALL_WIDTH}
              strokeDasharray={TODAY_DASH}
              dot={false}
              activeDot={false}
              connectNulls={false}
              isAnimationActive={false}
            />
          </>
        )}
        {today && today.today !== null && (
          <ReferenceDot
            x={today.date}
            y={today.today}
            r={4}
            fill="var(--card)"
            stroke="var(--primary)"
            strokeWidth={2}
          />
        )}
        {all !== undefined && today && today.allToday !== null && (
          <ReferenceDot
            x={today.date}
            y={today.allToday}
            zIndex={590}
            r={4}
            fill="var(--card)"
            stroke="var(--muted-foreground)"
            strokeWidth={2}
          />
        )}
      </LineChart>
    </ResponsiveContainer>
  );
}

// What a touch or a hover says: the day, and the server's two figures for it.
function ChartTooltip({
  active,
  payload,
  currency,
  locale,
  words,
  all,
}: TooltipContentProps & {
  currency: string;
  locale: string;
  words: ReturnType<typeof lineWords>;
  all?: AllSpending;
}) {
  const { t } = useTranslation();
  const row = active ? (payload?.[0]?.payload as Row | undefined) : undefined;
  if (!row) return null;
  const { point } = row;
  return (
    <div className="rounded-md border bg-card px-3 py-2 text-sm text-card-foreground shadow-lg">
      <p className="font-medium">
        {formatDate(point.date, locale)}
        {point.in_progress ? `, ${t("dashboard.chart.inProgress")}` : ""}
      </p>
      <p className="tabular-nums">
        {words.target}: {formatMoney(point.target, currency, locale)}
      </p>
      {point.actual !== undefined && (
        <p className="tabular-nums">
          {words.actual}: {formatMoney(point.actual, currency, locale)}
        </p>
      )}
      {all !== undefined && (
        <p className="tabular-nums">
          {words.budget}: {formatMoney(all.monthlyBudget, currency, locale)}
        </p>
      )}
      {all !== undefined && point.actual_all !== undefined && (
        <p className="tabular-nums">
          {words.all}: {formatMoney(point.actual_all, currency, locale)}
        </p>
      )}
    </div>
  );
}

type BarRow = {
  date: string;
  daily: number;
  commitments: number | null;
  baseline: number | null;
  bar: DayBar;
};

// The bar face's drawing (#306): one bar for every Period Day up to Today, the
// day's own spend as the server stated it, in the line chart's tokens and axes.
// A negative day (refunds beat the spend) hangs below the zero line, unclamped.
// Ticked ("Include Commitments") each bar is stacked: the daily segment in the
// primary colour with the Commitments' segment, muted, on top of it, and a
// negative segment stacks below zero on its own (stackOffset "sign"), so the
// stack is the day's all spending. Today's bar, the one in progress, is marked
// as the line chart marks Today: open shapes (the card's fill), outlined in each
// segment's own colour and dashed as the last stretch is. The Baseline Daily
// Budget is a flat dashed muted line, as the target is; it is there only where
// the server's baseline is and the allowance mode shows one, ticked or not.
export function DayBarsImpl({
  bars,
  stacked,
  baseline,
  currency,
  locale,
}: {
  bars: DayBar[];
  stacked: boolean;
  baseline?: string;
  currency: string;
  locale: string;
}) {
  const { t } = useTranslation();
  const rows: BarRow[] = bars.map((bar) => ({
    date: bar.date,
    daily: Number(bar.daily),
    commitments: stacked && bar.commitments !== undefined ? Number(bar.commitments) : null,
    baseline: baseline === undefined ? null : Number(baseline),
    bar,
  }));
  const decimals = currencyDecimals(currency);
  const edges = [rows[0]?.date, rows[rows.length - 1]?.date].filter(
    (d): d is string => d !== undefined,
  );
  // The Commitments segment is striped, as an empty ShareBar's track is, so the
  // two segments differ by pattern and not by colour alone.
  const stripes = `commitments-${useId().replace(/:/g, "")}`;
  const open = (stroke: string, inProgress: boolean) =>
    inProgress ? { fill: "var(--card)", stroke, strokeWidth: 2, strokeDasharray: TODAY_DASH } : {};

  return (
    <ResponsiveContainer width="100%" height={220} initialDimension={{ width: 320, height: 220 }}>
      <ComposedChart
        data={rows}
        stackOffset="sign"
        accessibilityLayer={false}
        margin={{ top: 8, right: 8, bottom: 0, left: 0 }}
      >
        <defs>
          <pattern
            id={stripes}
            width={5}
            height={5}
            patternUnits="userSpaceOnUse"
            patternTransform="rotate(45)"
          >
            <rect width={1.5} height={5} fill="var(--muted-foreground)" />
          </pattern>
        </defs>
        <CartesianGrid vertical={false} stroke="var(--border)" />
        <XAxis
          dataKey="date"
          ticks={edges}
          tickLine={false}
          axisLine={{ stroke: "var(--border)" }}
          tickMargin={8}
          tick={(props: XAxisTickContentProps) => (
            <text
              x={props.x}
              y={props.y}
              dy={12}
              fontSize={12}
              fill="var(--muted-foreground)"
              textAnchor={props.index === 0 ? "start" : "end"}
            >
              {formatDate(props.payload.value, locale, false)}
            </text>
          )}
        />
        <YAxis
          width="auto"
          tickLine={false}
          axisLine={false}
          tickMargin={8}
          tickCount={4}
          allowDecimals={decimals > 0}
          domain={[(min: number) => Math.min(0, min), "auto"]}
          tick={{ fontSize: 12, fill: "var(--muted-foreground)" }}
          tickFormatter={(v: number) => formatMoneyCompact(v, currency, locale)}
        />
        <Tooltip
          cursor={{ fill: "var(--border)", fillOpacity: 0.4 }}
          content={(props) => (
            <BarTooltip {...props} currency={currency} locale={locale} stacked={stacked} />
          )}
        />
        <Legend
          verticalAlign="bottom"
          align="left"
          itemSorter={null}
          content={legendRows([["baseline"], ["daily", "commitments"]])}
          wrapperStyle={{ fontSize: 12, paddingTop: 8 }}
          formatter={(value: string) => <span className="text-foreground">{value}</span>}
        />
        <ReferenceLine y={0} stroke="var(--border)" />
        <Bar
          dataKey="daily"
          name={stacked ? t("dashboard.dailySpending") : t("dashboard.bars.title")}
          stackId="day"
          fill="var(--primary)"
          isAnimationActive={false}
          maxBarSize={24}
        >
          {rows.map((r) => (
            <Cell key={r.date} {...open("var(--primary)", r.bar.inProgress)} />
          ))}
        </Bar>
        {stacked && (
          <Bar
            dataKey="commitments"
            name={t("dashboard.commitments.title")}
            stackId="day"
            fill={`url(#${stripes})`}
            stroke="var(--muted-foreground)"
            strokeWidth={1}
            isAnimationActive={false}
            maxBarSize={24}
          >
            {rows.map((r) => (
              <Cell key={r.date} {...open("var(--muted-foreground)", r.bar.inProgress)} />
            ))}
          </Bar>
        )}
        {baseline !== undefined && (
          <Line
            dataKey="baseline"
            name={t("dashboard.baseline")}
            type="linear"
            stroke="var(--muted-foreground)"
            strokeWidth={2}
            strokeDasharray={TARGET_DASH}
            dot={false}
            activeDot={false}
            isAnimationActive={false}
          />
        )}
      </ComposedChart>
    </ResponsiveContainer>
  );
}

// What a touch or a hover says: the day, and the server's figures for it. Ticked
// that is the daily bucket's, the Commitments' and all spending's.
function BarTooltip({
  active,
  payload,
  currency,
  locale,
  stacked,
}: TooltipContentProps & { currency: string; locale: string; stacked: boolean }) {
  const { t } = useTranslation();
  const row = active ? (payload?.[0]?.payload as BarRow | undefined) : undefined;
  if (!row) return null;
  const { bar } = row;
  return (
    <div className="rounded-md border bg-card px-3 py-2 text-sm text-card-foreground shadow-lg">
      <p className="font-medium">
        {formatDate(row.date, locale)}
        {bar.inProgress ? `, ${t("dashboard.chart.inProgress")}` : ""}
      </p>
      {stacked ? (
        <>
          <p className="tabular-nums">
            {t("dashboard.dailySpending")}: {formatMoney(bar.daily, currency, locale)}
          </p>
          {bar.commitments !== undefined && (
            <p className="tabular-nums">
              {t("dashboard.commitments.title")}: {formatMoney(bar.commitments, currency, locale)}
            </p>
          )}
          {bar.all !== undefined && (
            <p className="tabular-nums">
              {t("dashboard.totals.all")}: {formatMoney(bar.all, currency, locale)}
            </p>
          )}
        </>
      ) : (
        <p className="tabular-nums">
          {t("dashboard.bars.spent")}: {formatMoney(bar.daily, currency, locale)}
        </p>
      )}
    </div>
  );
}
