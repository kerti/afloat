import { useEffect, useRef, useState } from "react";
import { FunnelSimple } from "@phosphor-icons/react";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router";
import type { ExpenseFilter, Me } from "@/api/client";
import { useCategories, useDashboard, useExpenses, usePockets } from "@/api/queries";
import { BackLink } from "@/components/BackLink";
import { ExpenseFilterDialog, ExpenseFilterSummary } from "@/components/ExpenseFilterDialog";
import { periodLabel } from "@/lib/periodLabel";
import { Button } from "@/components/ui/button";
import { DayGroup, ExpenseRow, FilterRow, LoadMore } from "@/components/ExpenseList";
import { ErrorState, Loading } from "@/components/states";
import { EmptyState, MutedText, PageTitle } from "@/components/Text";
import { SearchField } from "@/components/SearchField";
import { TextLink } from "@/components/TextLink";
import { formatMoney } from "@/lib/money";
import { expenseFilterParams, fromUncategorised, routes } from "@/lib/routes";
import { useDialogParam } from "@/lib/useDialogParam";
import { useDayHeading } from "@/lib/useDayHeading";

// The Household's Expenses, newest first, a page at a time behind a Load more
// button (never infinite scroll). Every day heading is worked out from the
// server's Today, never the device's (CLAUDE.md rule 5). `?uncategorised=true`
// narrows it to the Expenses with no Category (#140 R8); filters live in the URL.
// `?category=`, `?pocket=` and `?period=` filter it on the server (#192, PRD
// E11); Home's rows link here with a Category and the Period they show.
// `?q=` searches it on the server (#309): the field is local state while typed
// and reaches the URL, replacing the entry, after a pause.
const SEARCH_DEBOUNCE_MS = 300;

export function ExpensesPage({ me }: { me: Me }) {
  const { t, i18n } = useTranslation();
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const uncategorised = params.get("uncategorised") === "true";
  const urlQ = params.get(expenseFilterParams.q) ?? "";
  const [draft, setDraft] = useState(urlQ);
  // The last text this page wrote to the URL, so only a change from elsewhere
  // (Back, a link) overwrites what is being typed.
  const written = useRef(urlQ);
  useEffect(() => {
    if (urlQ !== written.current) {
      written.current = urlQ;
      setDraft(urlQ);
    }
  }, [urlQ]);
  useEffect(() => {
    const next = draft.trim();
    if (next === urlQ) return;
    const timer = setTimeout(() => {
      written.current = next;
      setParams(
        (prev) => {
          const out = new URLSearchParams(prev);
          if (next) out.set(expenseFilterParams.q, next);
          else out.delete(expenseFilterParams.q);
          return out;
        },
        { replace: true },
      );
    }, SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [draft, urlQ, setParams]);
  const searching = urlQ.trim() !== "";
  const q = searching ? urlQ.trim() : undefined;
  const filter: ExpenseFilter = uncategorised
    ? { q }
    : {
        q,
        category: params.get(expenseFilterParams.category) ?? undefined,
        pocket: params.get(expenseFilterParams.pocket) ?? undefined,
        period: params.get(expenseFilterParams.period) ?? undefined,
      };
  const filtered = Boolean(filter.category || filter.pocket || filter.period);
  const expenses = useExpenses(uncategorised, false, filter);
  // The Periods a filter can name are the dashboard's (already cached by Home).
  const dashboard = useDashboard();
  const filterDialog = useDialogParam("filter");
  const heading = useDayHeading(me.today);
  const pockets = usePockets();
  const categories = useCategories();

  // The same head in every state, so the title is not remounted when data lands.
  const head = (
    <>
      {uncategorised && <BackLink to={routes.expenses} label={t("expenses.allExpenses")} />}
      {uncategorised ? (
        <PageTitle>{t("expenses.needsCategoryTitle")}</PageTitle>
      ) : (
        <div className="flex items-baseline justify-between gap-4">
          <PageTitle>{t("expenses.title")}</PageTitle>
          <TextLink to={routes.recycleBin}>{t("expenses.recycleBin")}</TextLink>
        </div>
      )}
      <div className="flex gap-2">
        <SearchField
          className="flex-1"
          value={draft}
          onChange={setDraft}
          label={t("expenses.search.label")}
          placeholder={t("expenses.search.placeholder")}
        />
        {!uncategorised && !filtered && (
          <Button
            type="button"
            variant="outline"
            aria-label={t("expenses.filter.button")}
            onClick={() => filterDialog.open("open")}
          >
            <FunnelSimple weight="regular" aria-hidden="true" />
          </Button>
        )}
      </div>
    </>
  );

  // A failed refetch behind data already on screen keeps the screen.
  const failed =
    (!expenses.data && expenses.error) ||
    (!pockets.data && pockets.error) ||
    (!categories.data && categories.error) ||
    null;
  if (failed) {
    return (
      <>
        {head}
        <ErrorState
          error={failed}
          onRetry={() => {
            void expenses.refetch();
            void pockets.refetch();
            void categories.refetch();
          }}
        />
      </>
    );
  }
  if (!expenses.data || !pockets.data || !categories.data) {
    return (
      <>
        {head}
        <Loading />
      </>
    );
  }

  const pocketName = new Map(pockets.data.items.map((p) => [p.id, p.pocket_display_name]));
  const categoryName = new Map(categories.data.items.map((c) => [c.id, c.category_display_name]));
  const items = expenses.data.pages.flatMap((page) => page.items);
  // What the filter names, in words: an id that names nothing listed shows as
  // "Unknown" rather than a raw id.
  const shownPeriod = dashboard.data?.periods.find((p) => p.year_month === filter.period);
  const summary = [
    filter.category && (categoryName.get(filter.category) ?? t("expenses.filter.unknown")),
    filter.pocket && (pocketName.get(filter.pocket) ?? t("expenses.filter.unknown")),
    filter.period && (shownPeriod ? periodLabel(shownPeriod, t, i18n.language) : filter.period),
  ]
    .filter(Boolean)
    .join(" · ");

  // The list is ordered by day, so a day is one run of rows, across pages too.
  const days: { day: string; rows: typeof items }[] = [];
  for (const item of items) {
    const last = days[days.length - 1];
    if (last?.day === item.occurred_on) last.rows.push(item);
    else days.push({ day: item.occurred_on, rows: [item] });
  }

  return (
    <>
      {head}
      {uncategorised && <MutedText>{t("expenses.uncategorisedFilter")}</MutedText>}
      {filtered && (
        <ExpenseFilterSummary
          summary={summary}
          onChange={() => filterDialog.open("open")}
          onClear={() => navigate(routes.expensesFiltered({ q }))}
        />
      )}
      {filterDialog.value === "open" && (
        <ExpenseFilterDialog
          filter={filter}
          categories={categories.data.items}
          pockets={pockets.data.items}
          periods={dashboard.data?.periods ?? []}
          close={filterDialog.close}
          // Replaces the dialog's own entry, so back from the filtered list
          // returns to the list as it was.
          apply={(next) => navigate(routes.expensesFiltered({ ...next, q }), { replace: true })}
        />
      )}
      {!uncategorised &&
        !filtered &&
        !searching &&
        (expenses.data.pages[0]!.uncategorised_count ?? 0) > 0 && (
          <FilterRow to={routes.uncategorisedExpenses}>
            {t("expenses.needsCategory", {
              count: expenses.data.pages[0]!.uncategorised_count ?? 0,
            })}
          </FilterRow>
        )}
      {items.length === 0 && (
        <EmptyState>
          {searching
            ? t("expenses.search.empty", { q })
            : t(
                uncategorised
                  ? "expenses.uncategorisedEmpty"
                  : filtered
                    ? "expenses.filter.empty"
                    : "expenses.empty",
              )}
        </EmptyState>
      )}
      {days.map(({ day, rows }) => (
        <DayGroup key={day} heading={heading(day)}>
          {rows.map((e) => {
            const category = e.category_id ? categoryName.get(e.category_id) : undefined;
            const title = e.description ?? category;
            const detail = [
              pocketName.get(e.pocket_id),
              e.description !== undefined ? category : undefined,
              e.occurred_time,
            ]
              .filter((part): part is string => part !== undefined && part !== "")
              .join(" · ");
            const amount = formatMoney(e.amount, e.currency, i18n.language);
            const name = title ?? t("expenses.uncategorised");
            return (
              <ExpenseRow
                key={e.id}
                to={routes.expense(e.id)}
                state={uncategorised ? fromUncategorised : undefined}
                label={t("expenses.editRow", { name, amount })}
                title={name}
                muted={title === undefined}
                detail={detail}
                amount={amount}
              />
            );
          })}
        </DayGroup>
      ))}
      {expenses.isFetchNextPageError && expenses.error ? (
        <ErrorState error={expenses.error} onRetry={() => void expenses.fetchNextPage()} />
      ) : (
        expenses.hasNextPage && (
          <LoadMore
            loading={expenses.isFetchingNextPage}
            onClick={() => void expenses.fetchNextPage()}
          />
        )
      )}
    </>
  );
}
