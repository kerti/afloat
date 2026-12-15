import { useState } from "react";
import { FunnelSimple } from "@phosphor-icons/react";
import { useTranslation } from "react-i18next";
import type { Category, DashboardPeriod, ExpenseFilter, Pocket } from "@/api/client";
import { Field, Form } from "@/components/Form";
import { periodLabel } from "@/lib/periodLabel";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger } from "@/components/ui/select";

// Radix's Select refuses an empty value, so "All" is a sentinel no id or
// `year_month` can be (Uruni TransactionFilterDialog's ALL).
const ALL = "__all__";

// The Expenses list's filter (#192, PRD E11), after Uruni's history filter
// dialog: one Select each for Category, Pocket and Period, every one starting at
// All. Nothing applies until Show; Clear shows the whole list. Inactive
// Categories and Pockets are offered too, marked, since their Expenses are still
// listed. Periods come newest first, labelled as Home's selector labels them.
// PROPOSAL pending the phone preview.
export function ExpenseFilterDialog({
  filter,
  categories,
  pockets,
  periods,
  apply,
  close,
}: {
  filter: ExpenseFilter;
  categories: Category[];
  pockets: Pocket[];
  periods: DashboardPeriod[];
  apply: (next: ExpenseFilter) => void;
  close: () => void;
}) {
  const { t, i18n } = useTranslation();
  const [category, setCategory] = useState(filter.category ?? ALL);
  const [pocket, setPocket] = useState(filter.pocket ?? ALL);
  const [period, setPeriod] = useState(filter.period ?? ALL);
  const pick = (v: string) => (v === ALL ? undefined : v);

  const select = (
    id: string,
    label: string,
    value: string,
    onChange: (v: string) => void,
    options: { value: string; label: string }[],
  ) => (
    <Field>
      <Label htmlFor={id}>{label}</Label>
      <Select value={value} onValueChange={onChange}>
        <SelectTrigger id={id} />
        <SelectContent>
          <SelectItem value={ALL}>{t("expenses.filter.all")}</SelectItem>
          {options.map((o) => (
            <SelectItem key={o.value} value={o.value}>
              {o.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </Field>
  );

  return (
    <Dialog open onOpenChange={(o) => !o && close()}>
      <DialogContent closeLabel={t("dialog.close")}>
        <Form
          onSubmit={(e) => {
            e.preventDefault();
            apply({ category: pick(category), pocket: pick(pocket), period: pick(period) });
          }}
        >
          <DialogHeader>
            <DialogTitle>{t("expenses.filter.title")}</DialogTitle>
          </DialogHeader>
          {select(
            "filter-category",
            t("expenses.filter.category"),
            category,
            setCategory,
            categories.map((c) => ({
              value: c.id,
              label: c.active
                ? c.category_display_name
                : t("expenses.inactiveOption", { name: c.category_display_name }),
            })),
          )}
          {select(
            "filter-pocket",
            t("expenses.filter.pocket"),
            pocket,
            setPocket,
            pockets.map((p) => ({
              value: p.id,
              label: p.active
                ? p.pocket_display_name
                : t("expenses.inactiveOption", { name: p.pocket_display_name }),
            })),
          )}
          {select(
            "filter-period",
            t("expenses.filter.period"),
            period,
            setPeriod,
            [...periods]
              .reverse()
              .map((p) => ({ value: p.year_month, label: periodLabel(p, t, i18n.language) })),
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => apply({})}>
              {t("expenses.filter.clear")}
            </Button>
            <Button type="submit">{t("expenses.filter.apply")}</Button>
          </DialogFooter>
        </Form>
      </DialogContent>
    </Dialog>
  );
}

// The filter in force, above the filtered list: what it names, then Change
// (reopens the dialog) and Clear (the whole list). PROPOSAL pending the phone
// preview, #192.
export function ExpenseFilterSummary({
  summary,
  onChange,
  onClear,
}: {
  summary: string;
  onChange: () => void;
  onClear: () => void;
}) {
  const { t } = useTranslation();
  return (
    <div className="flex flex-col gap-2 rounded-md border px-3 py-2">
      <span className="text-sm text-muted-foreground">{t("expenses.filter.showing")}</span>
      <span>{summary}</span>
      <div className="flex gap-2">
        <Button type="button" variant="outline" className="flex-1" onClick={onChange}>
          <FunnelSimple weight="regular" aria-hidden="true" />
          {t("expenses.filter.change")}
        </Button>
        <Button type="button" variant="outline" className="flex-1" onClick={onClear}>
          {t("expenses.filter.clear")}
        </Button>
      </div>
    </div>
  );
}
