import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

// The List row type role (docs/agents/ui-conventions.md, Typography): set once on
// every list's container so its rows inherit it, a step under Body; a row's
// second line or smaller figure is `listSmallText`. Ruled 18 Dec 2026.
export const listText = "text-sm";
export const listSmallText = "text-xs";
// Every list's raised surface: the card colour with the glass rim and a soft
// lift (styles/index.css `list-glass`). Ruled 18 Dec 2026.
export const listSurface = "rounded-md list-glass";

// A divided list of tappable rows. Tapping a row opens its edit dialog, so a
// row has no chevron (docs/agents/ui-conventions.md, Editing surfaces).

export function ListCard({
  label,
  bare,
  children,
}: {
  label?: string;
  bare?: boolean;
  children: ReactNode;
}) {
  // Bare: rows straight on a surface that is already a card (the hero), with
  // hairlines between them and no border of their own, so cards never nest.
  // The rows' own inset is pulled back so their text lines up with the card's.
  return (
    <ul
      aria-label={label}
      className={cn(
        listText,
        bare ? "-mx-3 flex flex-col divide-y" : cn(listSurface, "flex flex-col divide-y"),
      )}
    >
      {children}
    </ul>
  );
}

/** One full-width button, at least 44px, naming its record. Its title is
 * regular weight (muted when the record is inactive); a badge sits inside it.
 * `trailing` is an amount at the row's end, as FigureRow shows one: tabular-nums
 * and medium, or, with `trailingMuted`, the words that stand where an amount
 * would, muted and regular. PROPOSAL pending the phone preview, #130 PR 3.
 * `detail` is a muted `listSmallText` second line under the title, as
 * ExpenseRow's (Backups, ruled 23 Dec 2026).
 * A row is named one of two ways: `label` is its aria-label, or `verb` is read
 * before its own text, with no aria-label (Backups, #370). */
export function ListRow({
  label,
  verb,
  onClick,
  muted,
  badge,
  trailing,
  trailingMuted,
  detail,
  children,
}: {
  onClick: () => void;
  muted?: boolean;
  badge?: ReactNode;
  trailing?: ReactNode;
  trailingMuted?: boolean;
  detail?: ReactNode;
  children: ReactNode;
} & ({ label: string; verb?: never } | { label?: never; verb: string })) {
  const hasTrailing = trailing !== undefined;
  return (
    <li>
      <button
        type="button"
        aria-label={label}
        onClick={onClick}
        className="flex min-h-11 w-full items-center gap-3 px-3 py-2 text-left hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {verb !== undefined && (
          <>
            <span className="sr-only">{verb}</span>{" "}
          </>
        )}
        {detail !== undefined ? (
          <span className={cn("flex min-w-0 flex-col", !(hasTrailing && badge) && "mr-auto")}>
            <span className={cn("truncate", muted && "text-muted-foreground")}>{children}</span>{" "}
            <span className={cn(listSmallText, "truncate text-muted-foreground")}>{detail}</span>
          </span>
        ) : (
          <span
            className={cn(muted && "text-muted-foreground", !(hasTrailing && badge) && "mr-auto")}
          >
            {children}
          </span>
        )}
        {hasTrailing && badge ? <span className="mr-auto">{badge}</span> : badge}
        {hasTrailing && (
          <span className={trailingMuted ? "text-muted-foreground" : "font-medium tabular-nums"}>
            {trailing}
          </span>
        )}
      </button>
    </li>
  );
}

/** A row that is not a control: nothing opens. Its text, then an optional
 * muted `note` beside it, and an optional `action` button at the end (a
 * Revoke), so a row is at least 44px as a tappable one is. PROPOSAL pending the
 * phone preview, #206 (P7: Balances' Settings > Members rows; Uruni has no
 * non-interactive list row). */
export function StaticRow({
  note,
  action,
  children,
}: {
  note?: ReactNode;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <li className="flex min-h-11 items-center gap-3 px-3 py-2">
      <span className="mr-auto min-w-0 break-words">
        {children}
        {note && (
          <>
            {" "}
            <span className="text-muted-foreground">{note}</span>
          </>
        )}
      </span>
      {action}
    </li>
  );
}
