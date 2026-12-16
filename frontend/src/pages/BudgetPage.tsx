import { useEffect, useState } from "react";
import { useSearchParams } from "react-router";
import { useTranslation } from "react-i18next";
import { useQueryClient } from "@tanstack/react-query";
import {
  putBackCategory,
  updateCategory,
  ApiError,
  type Category,
  type DashboardPeriod,
  type Me,
} from "@/api/client";
import {
  budgetKey,
  categoriesKey,
  dashboardKey,
  useBudget,
  useCategories,
  useDashboard,
  useDeleteCategory,
  useUpdateHousehold,
  useUpdateBudget,
  useUpdateCategory,
} from "@/api/queries";
import { errorMessage } from "@/api/errors";
import { CategoryEditDialog } from "@/components/CategoryEditDialog";
import { CheckboxRow } from "@/components/CheckboxRow";
import { CategoryCreateDialog } from "@/components/CategoryCreateDialog";
import { FigureRow } from "@/components/FigureRow";
import { Section } from "@/components/Form";
import { Badge } from "@/components/Badge";
import { ListCard, ListRow } from "@/components/List";
import { MoneySetting } from "@/components/MoneySetting";
import { PeriodSelector } from "@/components/PeriodSelector";
import { ErrorState, Loading } from "@/components/states";
import { EmptyState, MutedText, PageTitle } from "@/components/Text";
import { Button } from "@/components/ui/button";
import { formatDateRange } from "@/lib/dates";
import { compareMoney, formatMoney } from "@/lib/money";
import { toastError } from "@/lib/plainToast";
import { useDialogParam } from "@/lib/useDialogParam";
import { toastUndoable } from "@/lib/undoToast";
import { uuidv7 } from "@/lib/uuid";

// The Budget screen. Every figure is the server's answer; the client adds none
// and derives no date (CLAUDE.md rule 5, PRD N5a). A Category's allocation is
// the Budget's, joined to the Category by id.
// An allocation of zero is still an allocation; only a non-zero one keeps an
// inactive Category on screen (#130 R9). Tested on the digits, never parsed.
const EDIT_PREFIX = "category:";
const nonZero = (amount: string) => /[1-9]/.test(amount);

// A past Period (#172) is named in the URL, `?period=YYYY-MM`, as on Home, and
// absent means the current Period. Which Periods exist is the dashboard's
// `periods`; nothing here works one out.
const periodParam = "period";

function withPeriod(prev: URLSearchParams, next: string | null): URLSearchParams {
  const params = new URLSearchParams(prev);
  if (next === null) params.delete(periodParam);
  else params.set(periodParam, next);
  return params;
}

export function BudgetPage({ me }: { me: Me }) {
  const { t, i18n } = useTranslation();
  const [searchParams, setSearchParams] = useSearchParams();
  const period = searchParams.get(periodParam);
  const budget = useBudget(period);
  // The current Period's dashboard is where the server lists the Periods. Kept
  // while another Period loads or fails, so the selector holds still.
  const dashboard = useDashboard();
  const [periods, setPeriods] = useState<DashboardPeriod[] | null>(null);
  if (dashboard.data && dashboard.data.periods !== periods) setPeriods(dashboard.data.periods);
  // A label the server refuses, or one that names the current Period, drops
  // the parameter in place: absent is current.
  const refused =
    period !== null &&
    budget.error instanceof ApiError &&
    budget.error.code === "VALIDATION" &&
    budget.error.args.field === periodParam;
  const stray =
    refused || (period !== null && periods?.find((p) => p.year_month === period)?.is_current);
  useEffect(() => {
    if (stray) setSearchParams((prev) => withPeriod(prev, null), { replace: true });
  }, [stray, setSearchParams]);
  // A past Period edits its own parts only: the Monthly Budget and the
  // allocations. The Household's income and the Category list are today's.
  const past = period !== null && !stray;
  const selected = period ?? periods?.find((p) => p.is_current)?.year_month;
  const showSelector =
    periods !== null &&
    periods.length > 1 &&
    selected !== undefined &&
    periods.some((p) => p.year_month === selected);
  const categories = useCategories();
  const newParam = useDialogParam("new");
  const editParam = useDialogParam("edit");
  const qc = useQueryClient();
  const toggle = useUpdateCategory();
  const remove = useDeleteCategory();
  // Page state, not stored: unticked again on every visit (R7).
  const [showInactive, setShowInactive] = useState(false);
  // One id per create attempt, kept here so closing and reopening the dialog
  // after a failure still resends it.
  const [attemptId, setAttemptId] = useState(uuidv7);
  const update = useUpdateBudget(past ? period : null);
  // A failed or pending save belongs to the Period it was made on: switching
  // Periods drops it, or the next Period's field would show it.
  const resetUpdate = update.reset;
  useEffect(() => resetUpdate(), [period, resetUpdate]);
  const updateIncome = useUpdateHousehold();
  const income = me.household.expected_monthly_income;
  const currency = me.household.reporting_currency;
  const data = budget.data;
  const money = (v: string) => formatMoney(v, currency, i18n.language);
  const allocationOf = new Map(data?.allocations.map((a) => [a.category_id, a.allocation]));
  // An inactive Category holding a non-zero allocation is always listed (R9);
  // the others wait behind "Show inactive Categories (N)", N counting only
  // those still hidden.
  const held = (c: Category) => c.active || nonZero(allocationOf.get(c.id) ?? "0");
  const hiddenCount = past ? 0 : (categories.data?.items.filter((c) => !held(c)).length ?? 0);
  const listed = categories.data?.items.filter((c) => held(c) || (showInactive && !past));
  const editing =
    categories.data && data && editParam.value?.startsWith(EDIT_PREFIX)
      ? categories.data.items.find((c) => c.id === editParam.value!.slice(EDIT_PREFIX.length))
      : undefined;
  // A link to a Category that is not there drops the param rather than showing
  // an empty dialog.
  const staleEdit = categories.data && data && editParam.value !== null && !editing;
  const clearEdit = editParam.clear;
  useEffect(() => {
    if (staleEdit) clearEdit();
  }, [staleEdit, clearEdit]);

  // Deactivating and reactivating are immediate, with no confirmation: the dialog
  // closes at once and the Undo toast is the way back. Toasts come from
  // mutateAsync().then, never mutate's per-call onSuccess. With the dialog
  // closed, a failure is a toast too.
  function onToggle(c: Category) {
    if (toggle.isPending) return;
    const name = c.category_display_name;
    editParam.close();
    toggle
      .mutateAsync({ id: c.id, body: { active: !c.active } })
      .then(() => {
        toastUndoable({
          message: t(c.active ? "toast.deactivated" : "toast.reactivated", { name }),
          undo: () =>
            updateCategory(c.id, { active: c.active }).then((r) =>
              Promise.all([
                qc.invalidateQueries({ queryKey: budgetKey }),
                qc.invalidateQueries({ queryKey: dashboardKey }),
              ]).then(() => r),
            ),
          qc,
          invalidate: categoriesKey,
        });
      })
      .catch((e: ApiError) => {
        toastError(errorMessage(t, e));
      });
  }
  // Delete is immediate, with no confirmation, and its Undo puts back. Unlike
  // Deactivate it waits for the answer with the dialog open, because it can be
  // refused (CATEGORY_IN_USE): the dialog shows that, so errors rethrow to it.
  // mutateAsync, so the toast outlives the dialog.
  async function onDelete(c: Category) {
    const name = c.category_display_name;
    await remove.mutateAsync(c.id);
    editParam.close();
    toastUndoable({
      message: t("toast.deleted", { name }),
      undo: () =>
        putBackCategory(c.id).then((r) =>
          Promise.all([
            qc.invalidateQueries({ queryKey: budgetKey }),
            qc.invalidateQueries({ queryKey: dashboardKey }),
          ]).then(() => r),
        ),
      qc,
      invalidate: categoriesKey,
    });
  }
  // S6, R17: said once, in the toast of the save that makes it true. Exact
  // decimal comparison on the wire strings, never a float.
  const exceeds = (budgetAmount: string | undefined, incomeAmount: string | undefined) =>
    budgetAmount !== undefined &&
    incomeAmount !== undefined &&
    (compareMoney(budgetAmount, incomeAmount) ?? 0) > 0;
  const crossedMessage = (nextBudget: string | undefined, nextIncome: string | undefined) =>
    exceeds(nextBudget, nextIncome) && !exceeds(data?.monthly_budget, income)
      ? t("budget.exceedsIncomeSaved")
      : undefined;
  const buckets = [
    { bucket: "commitment", id: "commitments", empty: "categories.commitmentsEmpty" },
    { bucket: "daily", id: "daily", empty: "categories.dailyEmpty" },
  ] as const;

  return (
    <>
      <PageTitle>{t("budget.title")}</PageTitle>
      {/* A link to a past Period holds the selector's row while the first answer
          loads, so the figures do not drop when the selector arrives. */}
      {periods === null && period !== null && <div aria-hidden="true" className="h-11" />}
      {showSelector && (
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
      {budget.error && !refused ? (
        <ErrorState error={budget.error} onRetry={() => void budget.refetch()} />
      ) : !data ? (
        <Loading />
      ) : (
        <>
          {/* The selector names the Period on screen; the window line only
              stands in when there is no selector. */}
          {!showSelector && (
            <MutedText>
              {t(
                "budget.window",
                formatDateRange(data.period.starts_on, data.period.ends_on, i18n.language),
              )}
            </MutedText>
          )}
          <Section key={period ?? "current"}>
            <MoneySetting
              id="monthly-budget"
              label={t("fields.monthlyBudget")}
              currency={currency}
              stored={data.monthly_budget}
              save={(next) =>
                update
                  .mutateAsync({ monthly_budget: next! })
                  .then(() => (past ? undefined : crossedMessage(next!, income)))
              }
              pending={update.isPending}
              error={update.error}
              clearError={update.reset}
            />
            {!past && (
              <MoneySetting
                id="expected-monthly-income"
                label={t("fields.expectedMonthlyIncome")}
                hint={t("budget.incomeHint")}
                currency={currency}
                stored={income}
                clearable
                save={(next) =>
                  updateIncome
                    .mutateAsync({ expected_monthly_income: next })
                    .then(() => crossedMessage(data.monthly_budget, next ?? undefined))
                }
                pending={updateIncome.isPending}
                error={updateIncome.error}
                clearError={updateIncome.reset}
              />
            )}
          </Section>
          {data.daily_pool === undefined || data.unallocated === undefined ? (
            <EmptyState>{t("budget.empty")}</EmptyState>
          ) : (
            <ListCard>
              <FigureRow label={t("budget.commitmentsBudget")}>
                {money(data.commitments_budget)}
              </FigureRow>
              <FigureRow label={t("budget.dailyPool")}>{money(data.daily_pool)}</FigureRow>
              <FigureRow label={t("budget.unallocated")}>{money(data.unallocated)}</FigureRow>
            </ListCard>
          )}
          {data.unallocated?.startsWith("-") && <MutedText>{t("budget.overAllocated")}</MutedText>}
          {categories.error ? (
            <ErrorState error={categories.error} onRetry={() => void categories.refetch()} />
          ) : !listed ? (
            <Loading />
          ) : (
            buckets.map(({ bucket, id, empty }) => {
              const rows = listed.filter((c) => c.bucket === bucket);
              return (
                <Section key={bucket} id={id} title={t(`categories.${id}Heading`)}>
                  {rows.length === 0 ? (
                    <EmptyState>{t(empty)}</EmptyState>
                  ) : (
                    <ListCard>
                      {rows.map((c) => {
                        const amount = allocationOf.get(c.id);
                        return (
                          <ListRow
                            key={c.id}
                            label={t(
                              c.active ? "categories.editFor" : "categories.editForInactive",
                              {
                                name: c.category_display_name,
                                amount:
                                  amount === undefined
                                    ? t("categories.noAllocation")
                                    : money(amount),
                              },
                            )}
                            onClick={() => editParam.open(EDIT_PREFIX + c.id)}
                            muted={!c.active}
                            badge={c.active ? undefined : <Badge>{t("pockets.inactive")}</Badge>}
                            trailing={
                              amount === undefined ? t("categories.noAllocation") : money(amount)
                            }
                            trailingMuted={amount === undefined}
                          >
                            {c.category_display_name}
                          </ListRow>
                        );
                      })}
                    </ListCard>
                  )}
                </Section>
              );
            })
          )}
          {/* Under the lists it widens, beside the create action that also
              changes them, not floating above the Commitments heading. */}
          {hiddenCount > 0 && (
            <CheckboxRow checked={showInactive} onChange={setShowInactive}>
              {t("categories.showInactive", { count: hiddenCount })}
            </CheckboxRow>
          )}
          {!past && (
            <Button className="w-full" onClick={() => newParam.open("category")}>
              {t("categories.addHeading")}
            </Button>
          )}
        </>
      )}
      {editing && (
        <CategoryEditDialog
          key={`${editing.id}:${period ?? "current"}`}
          category={editing}
          period={past ? period : null}
          stored={allocationOf.get(editing.id)}
          currency={currency}
          close={editParam.close}
          onToggle={onToggle}
          onDelete={onDelete}
        />
      )}
      {newParam.value === "category" && !past && (
        <CategoryCreateDialog
          currency={currency}
          attemptId={attemptId}
          newAttemptId={() => setAttemptId(uuidv7())}
          close={newParam.close}
        />
      )}
    </>
  );
}
