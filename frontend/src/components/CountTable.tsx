import type { ReactNode } from "react";

export type CountTableRow = { key: string; label: ReactNode; counts: number[] };

// A small read-only grid of whole-number counts: one row per kind, one column
// per measure. Uruni's Dues StatusGrid shape. Smaller type than body text, by
// the maintainer's ruling (23 Dec 2026, #326); nothing coloured or scored.
export function CountTable({
  caption,
  columns,
  rows,
}: {
  caption: ReactNode;
  columns: ReactNode[];
  rows: CountTableRow[];
}) {
  return (
    <table className="w-full table-fixed border-collapse text-sm">
      <caption className="pb-1 text-left text-xs font-semibold text-muted-foreground">
        {caption}
      </caption>
      <thead>
        <tr className="border-b">
          <td className="w-2/5" />
          {columns.map((c, i) => (
            <th
              key={i}
              scope="col"
              className="py-1 pl-2 text-right text-xs font-medium text-muted-foreground"
            >
              {c}
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {rows.map((r) => (
          <tr key={r.key}>
            <th scope="row" className="py-1 text-left font-normal">
              {r.label}
            </th>
            {r.counts.map((n, i) => (
              <td key={i} className="py-1 pl-2 text-right tabular-nums">
                {n}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  );
}
