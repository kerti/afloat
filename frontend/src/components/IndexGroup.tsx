import type { ReactNode } from "react";
import { Link } from "react-router";
import { listSurface, listText } from "@/components/List";
import { RowChevron } from "@/components/RowChevron";
import { MutedText, SectionTitle } from "@/components/Text";

// One group of an index screen (Settings, #339): a heading, one muted
// sentence, and the group's rows in one card divided by hairlines. PROPOSAL
// pending the phone preview: Uruni web/src/screens/Settings/index.tsx `Group`
// (ADR-054; joined card, kerti/uruni#969), in Afloat's own title, text and
// list-surface elements.
export function IndexGroup({
  id,
  heading,
  body,
  children,
}: {
  id: string;
  heading: string;
  body: string;
  children: ReactNode;
}) {
  return (
    <section aria-labelledby={`${id}-heading`} className="flex flex-col gap-3">
      <div className="flex flex-col gap-1">
        <SectionTitle id={`${id}-heading`}>{heading}</SectionTitle>
        <MutedText>{body}</MutedText>
      </div>
      <ul className={`${listText} ${listSurface} flex flex-col divide-y overflow-hidden`}>
        {children}
      </ul>
    </section>
  );
}

// A row of an index group: one link to a page, at least 44px, the name on the
// left (never wrapped) and a short state on the right (one line, cut with an
// ellipsis), then the chevron every row that opens a route ends in. A row with
// no `state` simply shows none. Uruni `IndexRow`, same file.
export function IndexRow({ to, label, state }: { to: string; label: string; state?: string }) {
  return (
    <li>
      <Link
        to={to}
        className="flex min-h-11 w-full items-center gap-3 px-3 py-2 transition-colors hover:bg-muted active:bg-muted focus-visible:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
      >
        <span className="shrink-0 whitespace-nowrap">{label}</span>
        {state ? (
          // The space keeps the link's name "Members 2 Members", not "Members2 Members".
          <>
            {" "}
            <span className="ml-auto min-w-0 truncate text-muted-foreground">{state}</span>
          </>
        ) : (
          <span className="ml-auto" />
        )}
        <RowChevron />
      </Link>
    </li>
  );
}
