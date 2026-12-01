import { useEffect, useState, type ReactNode } from "react";
import type { TFunction } from "i18next";
import { Trans, useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router";
import type { CategoryFigure, Dashboard, Me, PocketFigure } from "@/api/client";
import { useDashboard } from "@/api/queries";
import { ChartCard } from "@/components/ChartCard";
import { Badge } from "@/components/Badge";
import { FigureRow } from "@/components/FigureRow";
import { ShareBar } from "@/components/ShareBar";
import { Section } from "@/components/Form";
import { HeroDial, type DialRing } from "@/components/HeroDial";
import { ListCard } from "@/components/List";
import { NoticeCard } from "@/components/NoticeCard";
import { ErrorState, Loading } from "@/components/states";
import { BodyText, EmptyState, MutedText, PageTitle } from "@/components/Text";
import { TextLink } from "@/components/TextLink";
import { compareMoney, formatAllowance, formatMoney, formatPercent, percentOf } from "@/lib/money";
import { paceDaysOf, paceOf } from "@/lib/pace";
import { useRetapCount } from "@/lib/retap";
import { routes } from "@/lib/routes";

// What silent founding hands Home through router state (R2): the name of the
// Pocket it made. The Household and currency are read live from `me`.
export type FoundedState = { founded: true; pocket: string };

function foundedPocket(state: unknown): string | null {
  const s = state as Partial<FoundedState> | null;
  return s?.founded === true && typeof s.pocket === "string" ? s.pocket : null;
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
export function HomePage({ me }: { me: Me }) {
  const { t, i18n } = useTranslation();
  const dashboard = useDashboard();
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
      {/* A failed refresh keeps the figures already shown; the error is for a
          Home with none yet (ruled 27 Nov 2026). */}
      {!dashboard.data ? (
        dashboard.error ? (
          <ErrorState error={dashboard.error} onRetry={() => void dashboard.refetch()} />
        ) : (
          <Loading />
        )
      ) : !dashboard.data.trajectory ? (
        <>
          <EmptyState>{t("dashboard.noBudget")}</EmptyState>
          <TextLink to={routes.budget}>{t("dashboard.noBudgetLink")}</TextLink>
        </>
      ) : (
        <Figures
          key={replay}
          currency={dashboard.data.currency}
          locale={i18n.language}
          mode={me.household.allowance_mode}
          trajectory={dashboard.data.trajectory}
          chart={dashboard.data.chart}
          commitments={dashboard.data.commitments}
          categories={dashboard.data.categories}
          pockets={dashboard.data.pockets}
        />
      )}
    </>
  );
}

function Figures({
  currency,
  locale,
  mode,
  trajectory,
  chart,
  commitments,
  categories,
  pockets,
}: {
  currency: string;
  locale: string;
  mode: Me["household"]["allowance_mode"];
  trajectory: NonNullable<Dashboard["trajectory"]>;
  chart: Dashboard["chart"];
  commitments: Dashboard["commitments"];
  categories: Dashboard["categories"];
  pockets: Dashboard["pockets"];
}) {
  const { t } = useTranslation();
  // Present only while the server has a pace to read (fully committed has none;
  // day one has a State and no variance), so absence is never decided here.
  const pace =
    trajectory.trajectory_variance !== undefined
      ? paceOf(trajectory.trajectory_variance, currency, locale)
      : null;
  const paceSentence = pace
    ? pace.direction === "on"
      ? t("dashboard.pace.on")
      : t(`dashboard.pace.${pace.direction}`, { amount: pace.amount })
    : undefined;
  // Today's Allowance is what the hero is out of, so it sits under it, unless
  // it is zero or less: "of" nothing, or of a debt, says nothing. The Baseline
  // (adaptive only, and none while fully committed), the Remaining Daily Pool
  // and the pace are the hero's second face, the chart its third; Days
  // remaining is the ring's (ruled 29 Nov 2026). Fixed mode has no Baseline.
  const baseline = mode === "adaptive" ? trajectory.baseline_daily_budget : undefined;
  const paceFigure = pace
    ? pace.direction === "on"
      ? t("dashboard.pace.on")
      : t(`dashboard.pace.${pace.direction}By`, { amount: pace.amount })
    : undefined;
  // The same pace in days, the server's Buffer Days, under it (ruled 29 Nov
  // 2026, overruling #155 R7); absent exactly when the server sends none.
  const days =
    trajectory.buffer_days !== undefined ? paceDaysOf(trajectory.buffer_days, locale) : null;
  const daysFigure = days
    ? days.direction === "on"
      ? t("dashboard.pace.on")
      : t(`dashboard.pace.${days.direction}ByDays`, { days: days.days })
    : undefined;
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
        ring={chart && ringOf(chart.points, trajectory.days_remaining, t, locale)}
        dialLabel={t("dashboard.faces.dial")}
        faces={[
          {
            label: t("dashboard.faces.figures"),
            content: (
              <ListCard>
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
          ...(chart
            ? [
                {
                  label: t("dashboard.chart.title"),
                  content: (
                    <ChartCard
                      points={chart.points}
                      currency={currency}
                      locale={locale}
                      paceSentence={paceSentence}
                    />
                  ),
                },
              ]
            : []),
        ]}
      />
      <Section id="daily-spending" title={t("dashboard.dailySpending")}>
        <Rows empty={categories === undefined}>
          {categories?.map((c) => (
            <CategoryRow
              key={c.category_id ?? "uncategorised"}
              figure={c}
              currency={currency}
              locale={locale}
            />
          ))}
        </Rows>
      </Section>
      <Section id="commitments" title={t("dashboard.commitments.title")}>
        {commitments === undefined ? (
          <EmptyState>{t("dashboard.commitments.empty")}</EmptyState>
        ) : (
          <ListCard>
            <CommitmentRow
              label={t("dashboard.commitments.total")}
              allocation={commitments.commitments_budget}
              paid={commitments.paid}
              currency={currency}
              locale={locale}
            />
            {commitments.items.filter(shown).map((c) => (
              <CommitmentRow
                key={c.category_id}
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

// The dial's ring, from the chart's points: the Period's length is theirs, the
// pool is the target line's end and what is spent is Today's actual, so the
// share is the Daily Pool's, Commitments apart. Worked out here for now; the
// maintainer means to move it to the server (28 Nov 2026). The percent is
// whole, toward zero, as a Share's; the arc's length is for drawing only.
function ringOf(
  points: NonNullable<Dashboard["chart"]>["points"],
  daysRemaining: number,
  t: TFunction,
  locale: string,
): DialRing {
  const pool = points[points.length - 1]!.target;
  const actual = points.find((p) => p.in_progress)?.actual;
  const percent = actual === undefined ? null : percentOf(actual, pool);
  return {
    days: points.length,
    daysRemaining,
    spent: percent === null ? null : Number(actual) / Number(pool),
    daysLeftLabel: t("dashboard.dial.daysLeft", { count: daysRemaining }),
    spentLabel:
      percent === null
        ? null
        : t("dashboard.dial.spent", { percent: formatPercent(percent, locale) }),
  };
}

// What has gone against what was set aside, as "spent / allocation (pct)", and
// its bar: one form for a Commitment, the Commitments Total and a Category with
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
  label,
  inactive,
  allocation,
  paid,
  currency,
  locale,
}: {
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
// allocation (ruled 27 Nov 2026). The Total still counts every row.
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
// (R15). The rows come in the order the server sent. The row for spending with no Category has no id and
// no name, and is not a link: Home never prompts about it (E4, T11).
function CategoryRow({
  figure,
  currency,
  locale,
}: {
  figure: CategoryFigure;
  currency: string;
  locale: string;
}) {
  const { t } = useTranslation();
  const inactive = figure.active === false;
  return (
    <FigureRow
      label={figure.category_display_name ?? t("expenses.uncategorised")}
      labelMuted={inactive || figure.category_display_name === undefined}
      badge={inactive && <Badge>{t("pockets.inactive")}</Badge>}
      small={figure.allocation !== undefined}
      bar={
        figure.allocation !== undefined && (
          <ShareBar spent={figure.spent} allocation={figure.allocation} />
        )
      }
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
