import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate, useParams } from "react-router";
import { useQueryClient } from "@tanstack/react-query";
import { ApiError, putBackExpense, type Me } from "@/api/client";
import {
  dashboardKey,
  expensesKey,
  pocketsKey,
  useCategories,
  useDeleteExpense,
  useExpense,
  usePockets,
  useUpdateExpense,
  useUsers,
  usersKey,
} from "@/api/queries";
import { errorMessage } from "@/api/errors";
import { BackLink } from "@/components/BackLink";
import { ExpenseForm } from "@/components/ExpenseForm";
import { amountUntouched, expenseDiff, type ExpenseValues } from "@/lib/expenseValues";
import { ErrorState, Loading } from "@/components/states";
import { FieldError, PageTitle } from "@/components/Text";
import { formatMoney } from "@/lib/money";
import { toastError, toastSaved } from "@/lib/plainToast";
import { cameFromUncategorised, routes } from "@/lib/routes";
import { toastUndoable } from "@/lib/undoToast";

// An Expense is edited on a route, the Capture form in edit mode (#140 R17).
// Save sends only the fields that differ from the stored Expense, then goes back
// to where the person came from; a direct link has no in-app history behind it,
// so it lands on the list.
export function EditExpensePage({ me }: { me: Me }) {
  const { t, i18n } = useTranslation();
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const location = useLocation();
  const qc = useQueryClient();
  const expense = useExpense(id);
  const pockets = usePockets();
  const categories = useCategories();
  const users = useUsers();
  const update = useUpdateExpense();
  const remove = useDeleteExpense();
  const [deleteErr, setDeleteErr] = useState<ApiError | null>(null);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  // Gone before the screen could show it (deleted, or a stale link): there is
  // nothing to retry, so it is what a Save that finds it gone does: a toast, a
  // refetch of the lists and the list. Any other failure keeps ErrorState.
  const goneError =
    !expense.data && expense.error instanceof ApiError && expense.error.code === "NOT_FOUND"
      ? expense.error
      : null;
  const gone = goneError !== null;
  const goneHandled = useRef(false);
  useEffect(() => {
    if (!goneError || goneHandled.current) return;
    goneHandled.current = true;
    toastError(errorMessage(t, goneError));
    void qc.invalidateQueries({ queryKey: expensesKey });
    void navigate(routes.expenses, { replace: true });
  }, [goneError, navigate, qc, t]);

  const head = (
    <>
      {cameFromUncategorised(location.state) ? (
        <BackLink to={routes.uncategorisedExpenses} label={t("expenses.needsCategoryTitle")} />
      ) : (
        <BackLink to={routes.expenses} label={t("expenses.title")} />
      )}
      <PageTitle>{t("expenses.editTitle")}</PageTitle>
    </>
  );

  // A failed refetch behind data already on screen keeps the screen.
  if (!expense.data || !pockets.data || !categories.data) {
    const failed =
      (!expense.data && expense.error) ||
      (!pockets.data && pockets.error) ||
      (!categories.data && categories.error) ||
      null;
    return (
      <>
        {head}
        {failed && !gone ? (
          <ErrorState
            error={failed}
            onRetry={() => {
              void expense.refetch();
              void pockets.refetch();
              void categories.refetch();
            }}
          />
        ) : (
          <Loading />
        )}
      </>
    );
  }

  const stored = expense.data;

  // "Back" is history back when the person came from inside the app, else the list.
  function leave() {
    if (!mounted.current) return;
    if (location.key !== "default") void navigate(-1);
    else void navigate(routes.expenses, { replace: true });
  }

  function onSubmit(values: ExpenseValues) {
    const diff = expenseDiff(stored, values);
    if (amountUntouched(stored, values)) delete diff.amount;
    const write =
      Object.keys(diff).length === 0
        ? Promise.resolve()
        : update.mutateAsync({ id: stored.id, body: diff });
    write
      .then(() => {
        toastSaved();
        leave();
      })
      .catch((e: unknown) => {
        // Gone while editing (another member deleted it): no form is left to
        // hold the message, so it is a toast, a refetch and back to the list.
        if (e instanceof ApiError && e.code === "NOT_FOUND") {
          toastError(errorMessage(t, e));
          void qc.invalidateQueries({ queryKey: expensesKey });
          if (mounted.current) void navigate(routes.expenses, { replace: true });
        } else if (
          e instanceof ApiError &&
          e.code === "VALIDATION" &&
          e.args.field === "owner_user_id"
        ) {
          // A User no longer in the Household: the list is stale.
          void qc.invalidateQueries({ queryKey: usersKey });
        }
      });
  }

  // Delete is immediate, with no confirm: the Expense goes to the Recycle Bin
  // and an 8 s Undo puts it back (#140 R11). The toast outlives this screen.
  function onDelete() {
    if (remove.isPending) return;
    setDeleteErr(null);
    remove
      .mutateAsync(stored.id)
      .then(() => {
        const amount = formatMoney(stored.amount, stored.currency, i18n.language);
        if (mounted.current) void navigate(routes.expenses, { replace: true });
        toastUndoable({
          message: t("toast.deleted", { name: amount }),
          undo: () =>
            putBackExpense(stored.id).then(() =>
              Promise.all([
                qc.invalidateQueries({ queryKey: pocketsKey }),
                qc.invalidateQueries({ queryKey: dashboardKey }),
              ]),
            ),
          qc,
          invalidate: expensesKey,
        });
      })
      .catch((e: unknown) => {
        const err = e instanceof ApiError ? e : new ApiError(0, "UNKNOWN");
        // Already gone (another member deleted it): as a Save that finds it so.
        if (err.code === "NOT_FOUND") {
          toastError(errorMessage(t, err));
          if (mounted.current) void navigate(routes.expenses, { replace: true });
        } else if (mounted.current) {
          setDeleteErr(err);
        }
      });
  }

  return (
    <>
      {head}
      <ExpenseForm
        key={stored.id}
        me={me}
        mode="edit"
        expense={stored}
        pockets={pockets.data}
        categories={categories.data}
        users={users.data}
        pending={update.isPending || remove.isPending}
        error={update.error}
        onClearError={() => {
          if (update.error) update.reset();
        }}
        onSubmit={onSubmit}
        recordError={deleteErr && <FieldError>{errorMessage(t, deleteErr)}</FieldError>}
        recordActions={[
          {
            key: "delete",
            label: t("expenses.delete"),
            tone: "destructive",
            disabled: remove.isPending || update.isPending,
            onClick: onDelete,
          },
        ]}
      />
    </>
  );
}
