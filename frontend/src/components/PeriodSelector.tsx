import { CaretLeft, CaretRight } from "@phosphor-icons/react";
import type { TFunction } from "i18next";
import { useRef } from "react";
import { useTranslation } from "react-i18next";
import type { DashboardPeriod } from "@/api/client";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger } from "@/components/ui/select";
import { formatDateRange } from "@/lib/dates";

// A Period is named by its dates, the server's `starts_on` and `ends_on`, never
// by its `year_month`: that label is what the URL carries, and the month is not
// what a Period is (CONTEXT.md: a Period can start on the 25th).
// Abbreviated in the panel and its list so a Period fits one line (ruled
// 2 Dec 2026); the arrows' names keep the long form.
function periodLabel(p: DashboardPeriod, t: TFunction, locale: string, short = false): string {
  return t("budget.window", formatDateRange(p.starts_on, p.ends_on, locale, short));
}

/** Which Budget Period Home or the Budget screen shows: ‹ the previous Period, a themed picker
 * naming the one on screen, and the next Period ›. It reaches only the entries
 * the server listed, oldest first and the current Period last, so the first
 * disables ‹ and the current one disables ›. Nothing here works out a Period or
 * a date. `selected` is a `year_month` from `periods`; the caller shows
 * nothing when there is only one entry. One liquid-glass pill with the arrows
 * inside either end behind a hairline (ruled 2 Dec 2026, corners and hairlines 11 Dec 2026, docs/agents/ui-conventions.md). */
export function PeriodSelector({
  periods,
  selected,
  onSelect,
}: {
  periods: DashboardPeriod[];
  selected: string;
  onSelect: (period: DashboardPeriod) => void;
}) {
  const { t, i18n } = useTranslation();
  const at = periods.findIndex((p) => p.year_month === selected);
  const label = (p: DashboardPeriod) => periodLabel(p, t, i18n.language);
  const shown = (p: DashboardPeriod) => periodLabel(p, t, i18n.language, true);
  const previous = periods[at - 1];
  const next = periods[at + 1];
  const previousRef = useRef<HTMLButtonElement>(null);
  const nextRef = useRef<HTMLButtonElement>(null);

  // A disabled arrow has no Period to name, so it keeps the plain direction.
  // An arrow that reaches the end of the list is disabled under the keyboard's
  // focus, which would drop to the page; focus moves to the other arrow, the
  // way back.
  const arrow = (
    target: DashboardPeriod | undefined,
    name: { plain: string; named: string },
    Arrow: typeof CaretLeft,
    ref: React.RefObject<HTMLButtonElement | null>,
    other: React.RefObject<HTMLButtonElement | null>,
    atEnd: (target: DashboardPeriod) => boolean,
  ) => (
    <Button
      ref={ref}
      type="button"
      variant="ghost"
      className="w-11 shrink-0 rounded-lg px-0"
      aria-label={target ? t(name.named, { label: label(target) }) : t(name.plain)}
      disabled={target === undefined}
      onClick={() => {
        if (!target) return;
        onSelect(target);
        if (atEnd(target)) other.current?.focus();
      }}
    >
      <Arrow aria-hidden="true" className="size-4" weight="regular" />
    </Button>
  );

  const divider = <span aria-hidden="true" className="h-5 w-px shrink-0 bg-border" />;

  return (
    <div className="panel-glass flex items-center rounded-xl">
      {arrow(
        previous,
        { plain: "dashboard.period.previous", named: "dashboard.period.previousTo" },
        CaretLeft,
        previousRef,
        nextRef,
        (target) => target === periods[0],
      )}
      {divider}
      <Select
        value={selected}
        onValueChange={(value) => {
          const target = periods.find((p) => p.year_month === value);
          if (target) onSelect(target);
        }}
      >
        <SelectTrigger
          aria-label={t("dashboard.period.label")}
          className="h-11 min-w-0 flex-1 justify-center gap-1 border-0 bg-transparent shadow-none dark:bg-transparent [&>span]:min-w-0 [&>span]:truncate"
        />
        <SelectContent>
          {periods.map((p) => (
            <SelectItem key={p.year_month} value={p.year_month}>
              {shown(p)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {divider}
      {arrow(
        next,
        { plain: "dashboard.period.next", named: "dashboard.period.nextTo" },
        CaretRight,
        nextRef,
        previousRef,
        (target) => target === periods[periods.length - 1],
      )}
    </div>
  );
}
