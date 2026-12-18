import { useEffect, useState, type ReactNode } from "react";
import type { TFunction } from "i18next";
import { Trans, useTranslation } from "react-i18next";
import { useLocation, useNavigate, useSearchParams } from "react-router";
import {
  ApiError,
  type CategoryFigure,
  type Dashboard,
  type DashboardPeriod,
  type Me,
  type PocketFigure,
} from "@/api/client";
import { useDashboard } from "@/api/queries";
import { BarsCard, ChartCard } from "@/components/ChartCard";
import { Badge } from "@/components/Badge";
import { CheckboxRow } from "@/components/CheckboxRow";
import { FigureRow } from "@/components/FigureRow";
import { ShareBar } from "@/components/ShareBar";
import { Section } from "@/components/Form";
import { HeroDial, type DialRing, type HeroFace } from "@/components/HeroDial";
import { ListCard } from "@/components/List";
import { NoticeCard } from "@/components/NoticeCard";
import { PeriodSelector } from "@/components/PeriodSelector";
import { ErrorState, Loading } from "@/components/states";
import { BodyText, EmptyState, MutedText, PageTitle } from "@/components/Text";
import { TextLink } from "@/components/TextLink";
import { ButtonLink } from "@/components/ButtonLink";
import { compareMoney, formatAllowance, formatMoney, formatPercent, percentOf } from "@/lib/money";
import { paceDaysOf, paceOf } from "@/lib/pace";
import { useIncludeCommitments } from "@/lib/useIncludeCommitments";
import { useRetapCount } from "@/lib/retap";
import { periodParam, routes } from "@/lib/routes";

// What silent founding hands Home through router state (R2): the name of the
// Pocket it made. The Household and currency are read live from `me`.
export type FoundedState = { founded: true; pocket: string };

function foundedPocket(state: unknown): string | null {
  const s = state as Partial<FoundedState> | null;
  return s?.founded === true && typeof s.pocket === "string" ? s.pocket : null;
}

function withPeriod(prev: URLSearchParams, next: string | null): URLSearchParams {
  const params = new URLSearchParams(prev);
  if (next === null) params.delete(periodParam);
  else params.set(periodParam, next);
  return params;
}

// Home answers one question: how much is left to spend today. Every figure is
// the server's, shown and never derived (PRD N5a); the allowance figures are
// cut toward minus infinity at the currency's minor unit and the rest are
// half-up (#155 R11). Whether the allowance stands alone or beside the Baseline
// is `allowance_mode`, never a comparison of the amounts (R10). The hero's
// faces are the dial (the State as its boat), the figures (the pace a row) and
// the chart (D5: the server's points, with the pace sentence as its name), in
// a loop (ruled 29 Nov 2026); then Daily spending (R15), Commitments (R16, per
// Budget Period) and Pockets, daily spending first as what a Household looks
// for first (ruled 1 Dec 2026); each is there
// exactly when the server sent it. The Shell around it carries the app name.
//
// A past Period (#172) is named in the URL, `?period=YYYY-MM`, and absent means
// the current Period. Which Periods exist, and their dates, are the server's
// `periods`: nothing here works out a Period, and the label in the URL is only
// ever passed back. A past Period has no Today, so its hero is the final
// outcome (`outcome`), with the same chart and breakdowns; a gap says there
// was no Budget. Each links to that Period's Budget, where it is edited (#172).
export function HomePage({ me }: { me: Me }) {
  const { t, i18n } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const period = searchParams.get(periodParam);
  const dashboard = useDashboard(period);
  // The Periods of the last answer, kept while another Period loads or fails
  // to, so the selector stays where it is and the way back is never lost
  // (adjusting state while rendering, as React documents it).
  const [periods, setPeriods] = useState<DashboardPeriod[] | null>(null);
  if (dashboard.data && dashboard.data.periods !== periods) setPeriods(dashboard.data.periods);
  // A label the server refuses (malformed, in the future, before the first
  // Period) falls back to the current Period, in place, so back never returns
  // to it. So does a label that names the current Period: absent is current.
  const refused =
    period !== null &&
    dashboard.error instanceof ApiError &&
    dashboard.error.code === "VALIDATION" &&
    dashboard.error.args.field === periodParam;
  const stray = refused || (period !== null && dashboard.data?.period.is_current === true);
  useEffect(() => {
    if (stray) setSearchParams((prev) => withPeriod(prev, null), { replace: true });
  }, [stray, setSearchParams]);
  const selected = period ?? periods?.find((p) => p.is_current)?.year_month;
  // Home tapped again replays the hero as Home opening plays it: the dial,
  // its ring and the sea (ruled 1 Dec 2026), the sign a refetch is under way.
  const replay = useRetapCount(routes.home);
  const location = useLocation();
  const navigate = useNavigate();
  // Taken from the history entry once, then the entry is cleared: leaving Home,
  // coming back, or a refresh finds no notice. Nothing is stored (R2).
  const [pocket, setPocket] = useState(() => foundedPocket(location.state));

  useEffect(() => {
    if (foundedPocket(location.state) !== null) {
      void navigate(location.pathname + location.search, { replace: true, state: null });
    }
  }, [location, navigate]);

  return (
    <>
      {/* The Home tab is lit and the hero says what the screen is, so the
          title is there for screen readers only (ruled 27 Nov 2026). */}
      <PageTitle visuallyHidden>{t("home.title")}</PageTitle>
      {pocket !== null && (
        <NoticeCard dismissLabel={t("home.founded.dismiss")} onDismiss={() => setPocket(null)}>
          <BodyText>
            <Trans
              i18nKey="home.founded.named"
              values={{
                household: me.household.household_display_name,
                pocket,
                currency: me.household.reporting_currency,
              }}
              components={{ strong: <strong /> }}
            />
          </BodyText>
          <MutedText>{t("home.founded.hint")}</MutedText>
          <TextLink to={routes.settings}>{t("home.founded.settings")}</TextLink>
        </NoticeCard>
      )}
      {/* A link to a past Period holds the selector's row while the first answer
          loads, so the hero does not drop when the selector arrives. */}
      {periods === null && period !== null && <div aria-hidden="true" className="h-11" />}
      {periods !== null &&
        periods.length > 1 &&
        selected !== undefined &&
        periods.some((p) => p.year_month === selected) && (
          <PeriodSelector
            periods={periods}
            selected={selected}
            onSelect={(target) => {
              if (target.year_month === selected) return;
              setSearchParams((prev) =>
                withPeriod(prev, target.is_current ? null : target.year_month),
              );
            }}
          />
        )}
      {/* A failed refresh keeps the figures already shown; the error is for a
          Home with none yet (ruled 27 Nov 2026). */}
      {!dashboard.data ? (
        dashboard.error && !refused ? (
          <ErrorState error={dashboard.error} onRetry={() => void dashboard.refetch()} />
        ) : (
          <Loading />
        )
      ) : dashboard.data.outcome ? (
        <Outcome
          key={`${replay}-${dashboard.data.period.year_month}`}
          currency={dashboard.data.currency}
          locale={i18n.language}
          outcome={dashboard.data.outcome}
          period={dashboard.data.period.year_month}
          chart={dashboard.data.chart}
          commitments={dashboard.data.commitments}
          categories={dashboard.data.categories}
          dailyTotal={dashboard.data.daily_total}
          pockets={dashboard.data.pockets}
          periodTotal={dashboard.data.period_total}
        />
      ) : !dashboard.data.trajectory ? (
        dashboard.data.period.is_current ? (
          <>
            <EmptyState>{t("dashboard.noBudget")}</EmptyState>
            <TextLink to={routes.budget}>{t("dashboard.noBudgetLink")}</TextLink>
          </>
        ) : (
          <>
            <EmptyState>{t("dashboard.period.noBudget")}</EmptyState>
            <ButtonLink to={routes.budgetPeriod(dashboard.data.period.year_month)}>
              {t("dashboard.period.setBudget")}
            </ButtonLink>
          </>
        )
      ) : (
        <Figures
          key={`${replay}-${dashboard.data.period.year_month}`}
          currency={dashboard.data.currency}
          locale={i18n.language}
          mode={me.household.allowance_mode}
          period={dashboard.data.period.year_month}
          trajectory={dashboard.data.trajectory}
          chart={dashboard.data.chart}
          commitments={dashboard.data.commitments}
          categories={dashboard.data.categories}
          dailyTotal={dashboard.data.daily_total}
          pockets={dashboard.data.pockets}
          periodTotal={dashboard.data.period_total}
        />
      )}
    </>
  );
}

// The pace as words, from the server's Trajectory Variance and Buffer Days (a
// Trajectory's or a past Period's outcome's), each present only while the server
// has a pace to read (fully committed has none; day one has a State and no
// variance), so absence is never decided here. The sentence names the chart;
// the figure and the days are the Figures face's rows (ruled 29 Nov 2026,
// overruling #155 R7, for the days).
function paceWords(
  figures: { trajectory_variance?: string; buffer_days?: string },
  currency: string,
  locale: string,
  t: TFunction,
) {
  const pace =
    figures.trajectory_variance !== undefined
      ? paceOf(figures.trajectory_variance, currency, locale)
      : null;
  const paceSentence = pace
    ? pace.direction === "even"
      ? t("dashboard.pace.even")
      : t(`dashboard.pace.${pace.direction}`, { amount: pace.amount })
    : undefined;
  const paceFigure = pace
    ? pace.direction === "even"
      ? t("dashboard.pace.even")
      : t(`dashboard.pace.${pace.direction}By`, { amount: pace.amount })
    : undefined;
  const days = figures.buffer_days !== undefined ? paceDaysOf(figures.buffer_days, locale) : null;
  const daysFigure = days
    ? days.direction === "even"
      ? t("dashboard.pace.even")
      : t(`dashboard.pace.${days.direction}ByDays`, { days: days.days })
    : undefined;
  return { paceSentence, paceFigure, daysFigure };
}

function Figures({
  currency,
  locale,
  mode,
  period,
  trajectory,
  chart,
  commitments,
  categories,
  dailyTotal,
  pockets,
  periodTotal,
}: {
  currency: string;
  locale: string;
  mode: Me["household"]["allowance_mode"];
  period: string;
  trajectory: NonNullable<Dashboard["trajectory"]>;
  chart: Dashboard["chart"];
  commitments: Dashboard["commitments"];
  categories: Dashboard["categories"];
  dailyTotal: Dashboard["daily_total"];
  pockets: Dashboard["pockets"];
  periodTotal: Dashboard["period_total"];
}) {
  const { t } = useTranslation();
  const { paceSentence, paceFigure, daysFigure } = paceWords(trajectory, currency, locale, t);
  const [include, onInclude] = useIncludeCommitments();
  // Today's Allowance is what the hero is out of, so it sits under it, unless
  // it is zero or less: "of" nothing, or of a debt, says nothing. The Baseline
  // (adaptive only, and none while fully committed), the Remaining Daily Pool
  // and the pace are the hero's second face, the chart its third; Days
  // remaining is the ring's (ruled 29 Nov 2026). Fixed mode has no Baseline.
  const baseline = mode === "adaptive" ? trajectory.baseline_daily_budget : undefined;
  // A baseline with no variance is a Period's first day, nothing settled yet:
  // the pace rows hold their place and say when they fill. Fully committed
  // has no baseline and never a pace, so its rows stay away.
  const firstDay =
    trajectory.baseline_daily_budget !== undefined &&
    trajectory.trajectory_variance === undefined &&
    trajectory.buffer_days === undefined;
  const of =
    compareMoney(trajectory.todays_allowance, "0") === 1
      ? t("dashboard.heroOf", {
          amount: formatAllowance(trajectory.todays_allowance, currency, locale),
        })
      : undefined;
  return (
    <>
      <HeroDial
        label={t("dashboard.leftToSpendToday")}
        figure={formatAllowance(trajectory.left_to_spend_today, currency, locale)}
        of={of}
        state={trajectory.state}
        stateLabel={
          trajectory.state === undefined ? undefined : t(`dashboard.state.${trajectory.state}`)
        }
        ring={chart && ringOf(chart.points, trajectory, t, locale)}
        dialLabel={t("dashboard.faces.dial")}
        faces={[
          {
            label: t("dashboard.faces.figures"),
            content: (
              <ListCard bare>
                <FigureRow label={t("fields.allowanceMode")}>
                  {t(`settings.household.allowanceModes.${mode}`)}
                </FigureRow>
                {baseline !== undefined && (
                  <FigureRow label={t("dashboard.baseline")}>
                    {formatAllowance(baseline, currency, locale)}
                  </FigureRow>
                )}
                <FigureRow label={t("dashboard.remainingDailyPool")}>
                  {formatMoney(trajectory.remaining_daily_pool, currency, locale)}
                </FigureRow>
                {paceFigure !== undefined && (
                  <FigureRow label={t("dashboard.pace.label")}>{paceFigure}</FigureRow>
                )}
                {daysFigure !== undefined && (
                  <FigureRow label={t("dashboard.pace.daysLabel")}>{daysFigure}</FigureRow>
                )}
                {firstDay && (
                  <>
                    <FigureRow label={t("dashboard.pace.label")} muted>
                      {t("dashboard.pace.startsTomorrow")}
                    </FigureRow>
                    <FigureRow label={t("dashboard.pace.daysLabel")} muted>
                      {t("dashboard.pace.startsTomorrow")}
                    </FigureRow>
                  </>
                )}
              </ListCard>
            ),
          },
          ...chartFaces({
            chart,
            periodTotal,
            baseline,
            paceSentence,
            currency,
            locale,
            include,
            onInclude,
            t,
          }),
        ]}
      />
      <Breakdowns
        currency={currency}
        locale={locale}
        period={period}
        commitments={commitments}
        categories={categories}
        dailyTotal={dailyTotal}
        pockets={pockets}
        periodTotal={periodTotal}
      />
    </>
  );
}

// A past Period's hero (#172 rulings 6 and 7): how it came out. The dial reads
// what was spent of the Daily Pool, over the whole Period, and its State as it
// ended; there is no Today, so no allowance, no days left and no "left to
// spend". Absent exactly when the server sends none: a Period that was fully
// committed has no Baseline, pace or State, and only the two figures it
// always states. Everything else, the chart included, is the current Period's
// Figures, for that Period.
function Outcome({
  currency,
  locale,
  outcome,
  period,
  chart,
  commitments,
  categories,
  dailyTotal,
  pockets,
  periodTotal,
}: {
  currency: string;
  locale: string;
  outcome: NonNullable<Dashboard["outcome"]>;
  // The Period's `YYYY-MM` label, for the link to its Budget.
  period: string;
  chart: Dashboard["chart"];
  commitments: Dashboard["commitments"];
  categories: Dashboard["categories"];
  dailyTotal: Dashboard["daily_total"];
  pockets: Dashboard["pockets"];
  periodTotal: Dashboard["period_total"];
}) {
  const { t } = useTranslation();
  const { paceSentence, paceFigure, daysFigure } = paceWords(outcome, currency, locale, t);
  const [include, onInclude] = useIncludeCommitments();
  const poolOpen = compareMoney(outcome.daily_pool, "0") === 1;
  return (
    <>
      <HeroDial
        label={t("dashboard.outcome.spent")}
        figure={formatMoney(outcome.settled_spend, currency, locale)}
        of={
          poolOpen
            ? t("dashboard.heroOf", { amount: formatMoney(outcome.daily_pool, currency, locale) })
            : undefined
        }
        state={outcome.state}
        stateLabel={outcome.state === undefined ? undefined : t(`dashboard.state.${outcome.state}`)}
        ring={chart && outcomeRing(chart.points.length, outcome, t, locale)}
        dialLabel={t("dashboard.faces.outcome")}
        faces={[
          {
            label: t("dashboard.faces.figures"),
            content: (
              <ListCard>
                <FigureRow label={t("budget.dailyPool")}>
                  {formatMoney(outcome.daily_pool, currency, locale)}
                </FigureRow>
                <FigureRow label={t("dashboard.outcome.spent")}>
                  {formatMoney(outcome.settled_spend, currency, locale)}
                </FigureRow>
                {outcome.baseline_daily_budget !== undefined && (
                  <FigureRow label={t("dashboard.baseline")}>
                    {formatAllowance(outcome.baseline_daily_budget, currency, locale)}
                  </FigureRow>
                )}
                {paceFigure !== undefined && (
                  <FigureRow label={t("dashboard.pace.label")}>{paceFigure}</FigureRow>
                )}
                {daysFigure !== undefined && (
                  <FigureRow label={t("dashboard.pace.daysLabel")}>{daysFigure}</FigureRow>
                )}
              </ListCard>
            ),
          },
          ...chartFaces({
            chart,
            periodTotal,
            baseline: outcome.baseline_daily_budget,
            paceSentence,
            currency,
            locale,
            include,
            onInclude,
            t,
          }),
        ]}
      />
      <ButtonLink to={routes.budgetPeriod(period)}>{t("dashboard.period.editBudget")}</ButtonLink>
      <Breakdowns
        currency={currency}
        locale={locale}
        period={period}
        commitments={commitments}
        categories={categories}
        dailyTotal={dailyTotal}
        pockets={pockets}
        periodTotal={periodTotal}
      />
    </>
  );
}

// The hero's two chart faces and the one checkbox under them (#306): the line
// chart (D5) and the bars, each from the server's series. "Include Commitments"
// is a layer toggle and never takes the daily layer away: ticked, the line chart
// adds the flat Monthly Budget and All spending to the daily target and the daily
// actual, and the bars stack the Commitments' segment on the daily one; unticked,
// both are the daily bucket alone. The bars' Baseline Daily Budget line is there
// where the Figures show a Baseline (adaptive mode, not fully committed), ticked
// or not. The dial, the Figures and the State never read the choice. With no
// Monthly Budget to draw the flat line at, the line chart stays the two daily lines.
function chartFaces({
  chart,
  periodTotal,
  baseline,
  paceSentence,
  currency,
  locale,
  include,
  onInclude,
  t,
}: {
  chart: Dashboard["chart"];
  periodTotal: Dashboard["period_total"];
  baseline: string | undefined;
  paceSentence: string | undefined;
  currency: string;
  locale: string;
  include: boolean;
  onInclude: (include: boolean) => void;
  t: TFunction;
}): HeroFace[] {
  if (chart === undefined) return [];
  const extra = (
    <CheckboxRow checked={include} onChange={onInclude} className="justify-center">
      {t("dashboard.includeCommitments")}
    </CheckboxRow>
  );
  const allSpending =
    include && periodTotal !== undefined
      ? { monthlyBudget: periodTotal.monthly_budget }
      : undefined;
  return [
    {
      label: t("dashboard.chart.title"),
      extra,
      content: (
        <ChartCard
          points={chart.points}
          currency={currency}
          locale={locale}
          paceSentence={paceSentence}
          allSpending={allSpending}
        />
      ),
    },
    {
      label: t("dashboard.bars.title"),
      extra,
      content: (
        <BarsCard
          points={chart.points}
          currency={currency}
          locale={locale}
          allSpending={include}
          baseline={baseline}
        />
      ),
    },
  ];
}

// What the Period's spending went to: Daily spending, Commitments and Pockets,
// each there exactly when the server sent it. A past Period's are that
// Period's own (#172), read the same way.
function Breakdowns({
  currency,
  locale,
  period,
  commitments,
  categories,
  dailyTotal,
  pockets,
  periodTotal,
}: {
  currency: string;
  locale: string;
  period: string;
  commitments: Dashboard["commitments"];
  categories: Dashboard["categories"];
  dailyTotal: Dashboard["daily_total"];
  pockets: Dashboard["pockets"];
  periodTotal: Dashboard["period_total"];
}) {
  const { t } = useTranslation();
  // The rows shown: the Total that used to head the list is in Totals now, so a
  // list whose every Commitment is left out (shown) says what will appear.
  const listed = commitments?.items.filter(shown) ?? [];
  return (
    <>
      <Totals
        currency={currency}
        locale={locale}
        dailyTotal={dailyTotal}
        commitments={commitments}
        periodTotal={periodTotal}
      />
      <Section id="daily-spending" title={t("dashboard.dailySpending")}>
        <Rows empty={categories === undefined}>
          {categories?.map((c) => (
            <CategoryRow
              key={c.category_id ?? "uncategorised"}
              period={period}
              figure={c}
              currency={currency}
              locale={locale}
            />
          ))}
        </Rows>
      </Section>
      <Section id="commitments" title={t("dashboard.commitments.title")}>
        {listed.length === 0 ? (
          <EmptyState>{t("dashboard.commitments.empty")}</EmptyState>
        ) : (
          <ListCard>
            {listed.map((c) => (
              <CommitmentRow
                key={c.category_id}
                to={routes.expensesFiltered({ category: c.category_id, period })}
                label={c.category_display_name}
                inactive={!c.active}
                allocation={c.allocation}
                paid={c.paid}
                currency={currency}
                locale={locale}
              />
            ))}
          </ListCard>
        )}
      </Section>
      <Section id="pockets" title={t("dashboard.pockets")}>
        <Rows empty={pockets === undefined}>
          {pockets?.map((p) => (
            <PocketRow key={p.pocket_id} figure={p} currency={currency} locale={locale} />
          ))}
        </Rows>
      </Section>
    </>
  );
}

// What the Period's spending came to, in one card under the hero: Daily
// spending against the Daily Pool, the Commitments against their budget, and all
// spending against the Monthly Budget, each in the one figure form of a
// Commitment's row and none of them a link (ruled 18 Dec 2026, #332). Without
// Commitments there is no second figure to add up, so All spending stands
// alone. The server sends the totals with the Monthly Budget; without one the
// section is not there at all, as the lists below it are not.
function Totals({
  currency,
  locale,
  dailyTotal,
  commitments,
  periodTotal,
}: {
  currency: string;
  locale: string;
  dailyTotal: Dashboard["daily_total"];
  commitments: Dashboard["commitments"];
  periodTotal: Dashboard["period_total"];
}) {
  const { t } = useTranslation();
  if (dailyTotal === undefined && periodTotal === undefined) return null;
  return (
    <Section id="totals" title={t("dashboard.totals.title")}>
      <ListCard>
        {commitments !== undefined && dailyTotal !== undefined && (
          <CommitmentRow
            label={t("dashboard.dailySpending")}
            allocation={dailyTotal.daily_pool}
            paid={dailyTotal.spent}
            currency={currency}
            locale={locale}
          />
        )}
        {commitments !== undefined && (
          <CommitmentRow
            label={t("dashboard.commitments.title")}
            allocation={commitments.commitments_budget}
            paid={commitments.paid}
            currency={currency}
            locale={locale}
          />
        )}
        {periodTotal !== undefined && (
          <CommitmentRow
            label={t("dashboard.totals.all")}
            allocation={periodTotal.monthly_budget}
            paid={periodTotal.spent}
            currency={currency}
            locale={locale}
          />
        )}
      </ListCard>
    </Section>
  );
}

// The dial's ring, from the chart's points: the Period's length is theirs. The
// spent share is the server's (`spent_share`: whole, toward zero, signed, and
// absent when there is no Daily Pool to read against), and the arc is drawn
// from that same whole percent so the arc and its label never disagree. A
// negative share draws no arc. Today's elapsed share is the server's too.
function ringOf(
  points: NonNullable<Dashboard["chart"]>["points"],
  trajectory: NonNullable<Dashboard["trajectory"]>,
  t: TFunction,
  locale: string,
): DialRing {
  const daysRemaining = trajectory.days_remaining;
  const share = trajectory.spent_share;
  return {
    days: points.length,
    today: {
      daysRemaining,
      label: t("dashboard.dial.daysLeft", { count: daysRemaining }),
      elapsed: Number(trajectory.today_elapsed_share) / 100,
    },
    spent: share === undefined ? null : Number(share) / 100,
    spentLabel:
      share === undefined
        ? null
        : t("dashboard.dial.spent", { percent: formatPercent(Number(share), locale) }),
  };
}

// A past Period's ring: every day gone by and no marker, and the share of the
// Daily Pool spent over the whole of it, the server's `spent_share`. As ringOf,
// the arc is drawn from that whole percent; absent against a pool at or below
// zero.
function outcomeRing(
  days: number,
  outcome: NonNullable<Dashboard["outcome"]>,
  t: TFunction,
  locale: string,
): DialRing {
  const share = outcome.spent_share;
  return {
    days,
    today: null,
    spent: share === undefined ? null : Number(share) / 100,
    spentLabel:
      share === undefined
        ? null
        : t("dashboard.dial.spent", { percent: formatPercent(Number(share), locale) }),
  };
}

// What has gone against what was set aside, as "spent / allocation (pct)", and
// its bar: one form for a Commitment, a Totals row and a Category with
// an allocation (ruled 28 Nov 2026, replacing D6's still-due words and D7's
// "of <allocation>"). The percent is whole, toward zero, and absent against an
// allocation of zero. The figures are the wire's; nothing else is shown.
function Share({
  spent,
  allocation,
  currency,
  locale,
}: {
  spent: string;
  allocation: string;
  currency: string;
  locale: string;
}) {
  const { t } = useTranslation();
  const percent = percentOf(spent, allocation);
  const amounts = {
    spent: formatMoney(spent, currency, locale),
    allocation: formatMoney(allocation, currency, locale),
  };
  return percent === null
    ? t("dashboard.shareNoPercent", amounts)
    : t("dashboard.share", { ...amounts, percent: formatPercent(percent, locale) });
}

function CommitmentRow({
  to,
  label,
  inactive,
  allocation,
  paid,
  currency,
  locale,
}: {
  to?: string;
  label: string;
  inactive?: boolean;
  allocation: string;
  paid: string;
  currency: string;
  locale: string;
}) {
  const { t } = useTranslation();
  return (
    <FigureRow
      to={to}
      linkLabel={to && t("dashboard.openExpenses", { name: label })}
      label={label}
      labelMuted={inactive}
      badge={inactive && <Badge>{t("pockets.inactive")}</Badge>}
      bar={<ShareBar spent={paid} allocation={allocation} />}
      small
    >
      <Share spent={paid} allocation={allocation} currency={currency} locale={locale} />
    </FigureRow>
  );
}

// An inactive Commitment with nothing set aside and nothing paid says nothing,
// so it is left out, as /budget leaves out an inactive Category without an
// allocation (ruled 27 Nov 2026). The Commitments total still counts every row.
function shown(c: NonNullable<Dashboard["commitments"]>["items"][number]): boolean {
  return c.active || compareMoney(c.allocation, "0") !== 0 || compareMoney(c.paid, "0") !== 0;
}

// A section's rows, or the sentence that says what will appear (T12): the
// server omits a list that has no row, so absence is its answer, not a guess.
function Rows({ empty, children }: { empty: boolean; children: ReactNode }) {
  const { t } = useTranslation();
  return empty ? (
    <EmptyState>{t("dashboard.breakdownEmpty")}</EmptyState>
  ) : (
    <ListCard>{children}</ListCard>
  );
}

// Spent, or its Share where the Category has an allocation; no difference
// (R15). The rows come in the order the server sent. A row opens the Expenses
// list filtered to its Category and this Period (#192, E11). The row for
// spending with no Category has no id and no name, and is not a link: Home never
// prompts about it (E4, T11).
function CategoryRow({
  period,
  figure,
  currency,
  locale,
}: {
  period: string;
  figure: CategoryFigure;
  currency: string;
  locale: string;
}) {
  const { t } = useTranslation();
  const inactive = figure.active === false;
  return (
    <FigureRow
      to={
        figure.category_id === undefined
          ? undefined
          : routes.expensesFiltered({ category: figure.category_id, period })
      }
      linkLabel={
        figure.category_display_name &&
        t("dashboard.openExpenses", { name: figure.category_display_name })
      }
      label={figure.category_display_name ?? t("expenses.uncategorised")}
      labelMuted={inactive || figure.category_display_name === undefined}
      badge={inactive && <Badge>{t("pockets.inactive")}</Badge>}
      small={figure.allocation !== undefined}
      bar={<ShareBar spent={figure.spent} allocation={figure.allocation} />}
    >
      {figure.allocation === undefined ? (
        formatMoney(figure.spent, currency, locale)
      ) : (
        <Share
          spent={figure.spent}
          allocation={figure.allocation}
          currency={currency}
          locale={locale}
        />
      )}
    </FigureRow>
  );
}

function PocketRow({
  figure,
  currency,
  locale,
}: {
  figure: PocketFigure;
  currency: string;
  locale: string;
}) {
  const { t } = useTranslation();
  return (
    <FigureRow
      label={figure.pocket_display_name}
      labelMuted={!figure.active}
      badge={!figure.active && <Badge>{t("pockets.inactive")}</Badge>}
    >
      {formatMoney(figure.spent, currency, locale)}
    </FigureRow>
  );
}
