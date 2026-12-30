# UI conventions

The frontend's house rules. Ratified by the maintainer on 22 November 2026
from a study of **Uruni** (primary) and **Balances** (secondary); each rule names its source so the
reasoning can be read there. `PRD.md` §9 (brand) and `CLAUDE.md` outrank this file; where they
disagree, they win and this file is out of date.

**How to use it.**

- **A choice this file covers** is already decided. Follow it.
- **Never invent an element.** Every visual element (a title, a section label, a card, a badge, a
  row, a link style, a spacing) comes from the catalogue below, as its shared component or class
  module. Only those carry looks; a page composes them and adds layout only, and never restyles one
  with its own type, colour, radius or padding classes. Changing an element is then one edit, and it
  changes everywhere. An element the catalogue lacks is **proposed to the maintainer first**, with
  its nearest Uruni (else Balances) precedent, before anyone builds it. That holds even when the
  precedent is obvious. This is stricter than the rule for other uncovered choices below, which may
  be built first and confirmed before the PR. (Uruni `cardClasses.ts`, `SectionLabel.tsx`,
  `Design-System.md` § Typography; ruled 22 Nov.)
- **A choice it doesn't cover** is a proposal until the maintainer confirms it:
  1. The builder takes the nearest [Uruni](https://github.com/kerti/uruni) precedent (`web/src`,
     `docs/Design-System.md`, `docs/ADR/`), else the nearest
     [Balances](https://github.com/kerti/balances-v2) one (`frontend/src`, `docs/`), and builds it.
  2. The builder lists it under **"UI precedents applied"** in the report, with the source.
  3. The orchestrator puts every such precedent to the maintainer before the PR opens. A builder
     never treats its own precedent as settled.
  4. Each confirmed decision is added to this file **in the same PR**, as a new rule with its source.
     A rejected one is reworked to the maintainer's answer and documented the same way.
- **The reviewer** fails a frontend diff that rests on an unconfirmed precedent, or that lacks the rule
  this file should have gained.

Uruni's design-system doc lags its code in places (its money-input line still says "on blur"). When
they disagree, the code is the precedent.

Already ruled for Afloat and not reopened here: the Undo toast (8 s, sonner, #121 R3/R9), inactive
items hidden behind "Show inactive … (N)" (R7), deactivate is immediate with Undo, no confirm (R3).

## Catalogue

Every element Afloat renders is one entry here: one shared component, or one class module where an
element can be several tags. **Pages carry layout classes only** (flex, grid, gap, margin, width,
order, min-height): never their own type size, weight, colour, radius, padding or border for a
catalogued element. A test fails a page that does (`components/pagesCarryLayoutOnly.test.ts`).
Components take a `className` for layout. Uruni's mechanism: one component per repeated element
(`web/src/components/SectionLabel.tsx`, `SubsectionLabel.tsx`, `Badge.tsx`), class constants where
the tag varies (`web/src/components/cardClasses.ts`, `segmented.ts`). Afloat's elements are always one
tag each, so it has components only. A missing element is proposed first (see How to use it).

**Text** (`components/Text.tsx`; roles in the table below)

- `PageTitle`: the screen's one `h1`. `visuallyHidden` keeps it for screen readers only, on Home
  (§ Layout and navigation, Screen title).
- `SectionTitle`: the `h2` that opens a section, led by a 16px Phosphor `CompassRose` (`fill`,
  `--primary`, `aria-hidden`, `gap-2`): Afloat's take on Uruni's `SectionLabel` dot, tied to the
  marine theme (ruled by the maintainer on the phone preview, 18 Dec 2026, over an outline `Compass`
  and Uruni's plain dot). The title's text stays foreground.
- `SubsectionLabel`: the `h3` that labels a stretch inside a section (Settings' Members page: "Pending
  invitations"). One step under `SectionTitle`: small, semibold, muted. `Section` renders it for
  its `subsection` prop. Confirmed on the phone preview, 24 Nov 2026. (Uruni `SubsectionLabel.tsx`;
  ruled 24 Nov 2026, #140 PR 1.)
- `SectionDescription`: the sentence under a section title saying what it is for.
- `FieldHint`: the sentence under a field saying what it takes. Also the small muted note below a
  form's submit ("Already have an account? Sign in").
- `FieldError`: a failure, under its field or above a form's footer. `role="alert"`, attention
  colour. Raised in a form only; with no form open it is a `toastError` (§ Feedback).
- `BodyText`: a plain body sentence (the founding notice's "We named your Household …").
- `WarningText`: a consequence to weigh before acting, at body size in the attention colour, with
  no role: nothing has gone wrong, so it is not an alert (a failure is a `FieldError`). The one use
  so far is the off-site Remove dialog's "nothing already there is deleted". (Uruni's
  attention-coloured remove warning, `web/src/screens/Settings/Offsite.tsx`; confirmed by the
  maintainer on the phone, 23 Dec 2026, #329.)
- `MutedText`: a muted body sentence: an intro, a status message (`role="status"`), a note.
- `EmptyState`: what a list says when it has nothing, naming what will appear.
- `TextLink` (`components/TextLink.tsx`): the body link, small and underlined, standalone (the Home
  links) or inside a sentence. **A title row with a trailing link**: `PageTitle` and a `TextLink`
  baseline-aligned, the link on the right, for a screen's one secondary destination (the Recycle
  Bin on `/expenses`). An arrangement of two catalogue elements, not a new one. (Confirmed by the
  maintainer, 26 Nov 2026, #140 PR 5.)
- `ButtonLink` (`components/ButtonLink.tsx`): a full-width outline `Button` that navigates, so it
  is a link: a past Period's way to its Budget on Home. (Ruled by the maintainer, 2 Dec 2026,
  #172 B-edit.)

**Layout and forms**

- `Shell` (`components/Shell.tsx`): top bar and the one column; § Layout and navigation. The top
  bar wears `header-bar` (`styles/index.css`), after Uruni's liquid glass: a bright 1px rim inside
  the edge facing the content and a soft glow falling from it, its colours the `--glass-rim`,
  `--glass-glow` and `--glass-shadow` tokens in `theme.css` (the light values Uruni's, the dark
  values faint, since Uruni has no dark mode; Uruni `index.css` `header-glass`, ruled 22 Nov). Its
  background is **opaque** `--header`, what the glass showed at rest (`--card` at 75% over
  `--background`), and the `theme-color` metas in `index.html` match it (ruled by the maintainer,
  11 Dec 2026): iOS 26 Safari tints the strip behind the notch from a fixed bar's background and
  passes over a see-through one, so the glass left that strip the page's grey.
- `AppVersion` (`components/AppVersion.tsx`): the running build, a muted 12px `tabular-nums` line under
  the "Afloat" link in the top bar: the release's `AFLOAT_VERSION`, else always "dev (abc1234)",
  never a tag read from git (ruled 11 Dec 2026), fixed at build time by `vite.config.ts`, since the SPA ships inside the binary it names.
  (Uruni `AppVersion.tsx`, which reads the stamped binary's `/healthz` instead; ruled 27 Nov 2026.)
  It also sits centred under `AuthCard`'s content, so the build can be read before signing in.
  **A dev build marks itself loudly** (version "dev" or "dev (…)", `lib/build.ts`; ruled by the
  maintainer, 11 Dec 2026, after nearly entering a real Expense on a dev instance): the line becomes
  a bold tag on `--dev` (a violet no State, action or warning uses; `--dev-foreground` white, 7.1:1
  light, 9.0:1 dark) holding the version alone, "dev (abc1234)": the "dev" in it says enough, so
  no "DEV BUILD" prefix (ruled 15 Dec 2026, #186) — wherever the line appears; and the tab
  title reads "[dev] Afloat". The top bar keeps its own colour (a violet bar was tried and ruled too
  much). A release never shows any of it. No Uruni or Balances precedent.
- `LogoMark` (`components/LogoMark.tsx`): the mark, `size-7`, left of the "Afloat" link in the top
  bar. It is a second way home for a thumb, but hidden from keyboards and screen readers, since the
  name link beside it already is that. (Uruni `Shell.tsx`, #356.)
- **The mark itself** is `public/icon.svg`, a **placeholder** until the brand session (PRD §9): a
  neutral disc above a waterline. One file serves the favicon, the PWA manifest and `LogoMark`, so a
  new mark changes all three.
- `AuthCard` (`components/AuthCard.tsx`): the `max-w-sm` frame outside the Shell.
- `BackLink` (`components/BackLink.tsx`): the sub-screen's way back.
- `Form`, `Field`, `Section` (`components/Form.tsx`): a `noValidate` form with its fields stacked
  (`gap-4`); one field with its label, control, hint and error stacked (`gap-2`); a screen section
  with an optional title and description, its content at `gap-4`; `subsection` makes its title an h3
  `SubsectionLabel` for a stretch inside another section; `labelledBy` names it by a heading
  elsewhere instead (a Settings page's `PageTitle`, #339). Sections stack at the Shell's `gap-6`.
- `TextSetting` (`components/TextSetting.tsx`): a typed setting with its own Save and inline error.
- `CheckboxRow` (`components/CheckboxRow.tsx`): a 20px checkbox in a 44px label ("Show inactive …").
  It takes a `className` for layout only: `justify-start` puts it left under a field (Capture's "This
  is a refund", directly under the amount) where it otherwise ends the row at the right.
  (Uruni direction toggle; ruled 25 Nov 2026, #140 PR 3b.) **"Show inactive (N)"** reads the same on
  every list, with no noun (ruled 15 Dec 2026, #186), and sits **under** the list it widens, just
  above its create button: on `/budget` under the two Category lists, not between the summary and
  the Commitments heading, where it read as part of the summary (27 Nov 2026); in Settings under the
  Pockets list, as on `/budget` (15 Dec 2026).
  **"Include Commitments"** (ruled by the maintainer 18 Dec 2026, #306) is the second named use: one
  per-device boolean in local storage (`afloat.includeCommitments`, no money, nothing sent), unticked
  by default, a **layer toggle** over both chart faces of the hero (§ Home's figures). It never changes
  the dial, the Figures or the State. A checkbox, never a switch, as "Show inactive" is.
- **The bottom bar** (`Shell`, `styles/index.css`): `bar-glass` (the page's `--card` at 75% over a
  blur, as the top bar's glass was before it went opaque), the Capture tab on a raised rounded square in `fab-glass`
  (`--fab-shadow-near`/`--fab-shadow-far` in `theme.css`). **Always visible**: it does not hide when
  the on-screen keyboard opens. Hiding it was tried and rejected as flaky, and Uruni's does not hide
  either. (Uruni `Shell.tsx`, `index.css`; ruled 25 Nov 2026, #140 PR 3b.)
- `DateField` (`components/DateField.tsx`): the date control. A full-width trigger reading the date
  long-style ("20 November 2026"), and "Today" while it is untouched or equals the server's `today`,
  that opens a `react-day-picker` calendar in a popover. Today is `me.today`, never the device's. An
  untouched field sends no date and the server dates the Expense. On the edit route the trigger reads
  the stored date in the list's day-heading words ("Today", "Yesterday", else weekday and date, the
  year only when it differs), from the server's `today`. (Uruni `web/src/components/DateField.tsx`;
  ruled 25 Nov 2026, #140 PR 3b; edit, #140 PR 4.)
- `TimeField` (`components/TimeField.tsx`): an optional time of day. Unset it is a quiet "Add time"
  link-style trigger; set it is a small box with a clock and "19:05" and a ✕ that clears it. A popover
  holds a 24-hour grid (4 by 6), then the minutes in 5-minute steps (4 by 3), in both locales. Never
  pre-filled on create; the edit route shows the stored time. No Uruni or Balances precedent. (Ruled
  25 Nov 2026, #140 PR 3b; edit, #140 PR 4.)
- `SearchField` (`components/SearchField.tsx`): a search box, the themed `Input` with
  `type="search"`, `autoComplete="off"` and `appearance-none` (iOS Safari's native search style
  otherwise ignores the left padding, and the text runs under the icon), a Phosphor `MagnifyingGlass`
  inside on the left, and a label read by screen readers only. Controlled; the page decides when the
  text becomes a search. (Uruni `web/src/screens/History/Transactions.tsx`; confirmed by the
  maintainer on the phone, 16 Dec 2026, #309.)
- `SearchSelect` (`components/ui/search-select.tsx`): a themed picker with a search box, for a list
  too long to scan: the currency and the time zone. A trigger like the Radix `Select`'s, and a popover
  of `h-11` rows; arrow keys, Enter and Esc work from the search field; it says when nothing matches.
  No Uruni or Balances precedent. (Ruled 25 Nov 2026, #140 PR 3b.)
- `MoneyInput` (`components/MoneyInput.tsx`): the one money field (§ Forms). The currency sits inside
  the field as a prefix that is not part of the value (`Rp`, else the ISO code), `aria-hidden` and
  read as the field's description; no hint under the field repeats it. Digits are `tabular-nums`.
  (Confirmed by the maintainer, 23 Nov 2026, for #130.)
- `MoneySetting` (`components/MoneySetting.tsx`): `TextSetting` for an amount, a `MoneyInput` with its
  own Save. Save is disabled while blank when the amount cannot be cleared. A stored amount loads
  rounded half-up to the currency's decimals, as `lib/money.ts` shows it. (Confirmed by the
  maintainer, 23 Nov 2026, for #130.) A `clearable` amount saves a blank as `null` (the field is
  cleared, not zeroed); a `hint` is a `FieldHint` under it; its `save` may resolve to a sentence that
  replaces the bare "Saved." toast. Several settings may stack in one `Section`, each with its own
  Save. (Confirmed by the maintainer, 24 Nov 2026, for #130 PR 5.)

**Home's figures** (Confirmed by the maintainer on the phone preview, 27 Nov 2026, for #155 PR 5, R18.)

- `HeroDial` (`components/HeroDial.tsx`): Home's hero, one card (`rounded-2xl bg-card hero-glass`, which carries the same 1px `--glass-rim`
  all round as `list-glass`, ruled 18 Dec 2026; the
  highlight at its upper left kept faint and short, white at 10% fading by half its 80% by 55% ellipse,
  so it does not wash into the dial, ruled 11 Dec 2026)
  holding a **dial** and the figures that support it (ruled by the maintainer at the phone preview,
  28 Nov 2026, replacing `HeroFigure`, `FigurePair` and the Days Remaining and Remaining Daily Pool
  rows). It is a `section` labelled by "Left to spend today", a labelled figure and not a live region.
  - **The ring** is the Budget Period on **32 fixed day slots**, whatever the Period's length, so
    it always divides into quarters and eighths: a tick a day from the top, clockwise, every fourth
    slot longer. The slots past the Period's last day (1 to 4, for 31 to 28 days) are hatched in
    `--marker` (45° stripes) from the tick ring in to the spent track's inner edge, with no ticks
    and no track, so the ring reads as not in use there rather than as a gap. A thin arc for the
    days gone by runs to a `--marker` triangle at Today, and a thick arc for the share of the Daily
    Pool spent in `--primary`, flat at both ends, whose part past
    the whole laps the ring again in `--attention`. Every arc is scaled to the Period, so the whole
    Period and the whole Daily Pool both end at the last day, not at the top. (32 slots and the
    sand hatching and the flat-ended spent arc are the maintainer's design, confirmed on the phone, 15 Dec 2026, #186 item 1;
    they replace a ring of one slot a day, every fifth longer, whose day-31 tick sat beside day
    1's.) Two labels curve
    along the outside of the ring, "<n> days left" at the marker in `--marker` and "<percent> spent"
    at the arc's end; each starts just clear of its own point and runs away from the other, so they
    never overlap, and both are read once more, plainly, to a screen reader. The "% spent" and
    its arc are the server's `spent_share` (whole, toward zero, signed, absent when there is no
    Daily Pool; a negative share draws no arc), so the arc and its label never disagree (#187).
    Today's share gone by (#295) is a solid arc on the
    days arc's radius, in `--muted-foreground` at 40% opacity (more muted than the days arc),
    from the marker into Today's slot, as long as the server's `today_elapsed_share` of one
    slot; it grows with the rest of the ring, is drawn settled under reduced motion, and a
    past Period has none (confirmed by the maintainer on the phone preview, 16 Dec 2026; no Uruni or Balances precedent).
  - **The disc**'s top three quarters hold the label (medium), the figure (the display role: bold,
    `tabular-nums`, neutral whatever its sign, never coloured or clamped) and "of <Today's
    allowance>" (muted), left out when the allowance is zero or less. Sizes are in `cqw`, shares of
    the dial's width, so the words shrink with it. **The figure's size steps down by the length of
    the formatted string** (`lib/heroSize.ts`), to fit the disc's chord at its line: 9.9cqw to 10
    characters, 8.2 to 13, 7 to 16, 5.6 to 19, 4.6 to 24 (the worst case and its negative), 4
    beyond; at a 304px dial 9.9cqw is 30px.
  - **The sea** holds the disc's bottom quarter (lowered from the bottom third, with the words, 29 Nov 2026) whatever the State; a boat (a small motor boat side on,
    the hull in `--marker`, the cabin and mast in `--foreground`) rides it at one of three fixed
    depths: the whole hull above the water when Afloat, the water nearly over the deck when Drifting,
    only the cabin and mast above it when Taking on water. The waves are a little rougher at each
    step. The sea and the boat settle as Home opens (about three seconds: the water arrives a little
    high and rough, bobs down and calms, the boat riding and rocking with it), then are still, so
    nothing moves behind the figure while it is read; under reduced motion they are drawn settled.
    The ring grows with it: the today arrow and the Period gone by sweep from the top to Today, and
    the spent gauge from zero to its share, in 1.6s eased out, toward their labels, which stand where the ends will be from the first frame (ruled
    by the maintainer, 1 Dec 2026); under reduced motion they are drawn where they end.
    The drawing is hidden from assistive technology and the State's name is read instead. No sea and
    no boat when the server sends no State.
  - **Four faces, in a loop** (ruled by the maintainer at the phone preview, 29 Nov 2026, the fourth
    added 18 Dec 2026, #306; neither
    Uruni nor Balances has a carousel): the dial; **Figures**, a `ListCard bare` of `FigureRow`s for the
    **Allowance mode** first ("Adaptive" / "Fixed", the Settings field's own label and values, since the
    mode decides the rows under it; ruled 1 Dec 2026), the Baseline (adaptive mode only, and not while
    fully committed), the Remaining Daily Pool and the **Pace** ("Rp420.000 deficit", "Even") and,
    under it, **Pace in days** ("2.3-day deficit", one decimal; no direction words, ruled by the
    maintainer 16 Dec 2026, #186); then the chart card (D5); then **Spending by day**, the bar face
    (below). **The rows
    hold their place from day to day** (ruled by the maintainer, 1 Dec 2026, so nothing shifts between
    a Period's first day and its second): on a Period's first day, when the server sends a Baseline but
    no variance, both pace rows show with the `muted` words "Starts tomorrow" where the amount stands,
    as "No allocation" does. This is a row's placeholder, not a fourth State (R13 is about the State).
    While fully committed there is no pace on any day, so both pace rows are left out, as the Baseline
    is. Each face is a `role="group"` named "Today", "Figures", "This Period" or "Spending by day",
    and all four stay in the accessibility tree. The faces share one grid cell and sit a width to the
    left or right of the one showing, so a swipe either way always has a face to bring; past the
    last comes the first, and the face that changes sides moves off screen with no transition.
    The swipe is pointer events (`touch-pan-y`, so a vertical drag still scrolls the page; 8px
    before a drag starts; a fifth of the width or a flick moves a face), no carousel library;
    300ms ease-out, none under reduced motion. Under the faces, a dot for each (8px, `bg-primary`
    for the face showing and `bg-border` for the rest, each a 24px `button` named for its face
    with `aria-current` on the one showing) picks the face. Home opens on the dial every visit.
    Nothing sits under the dots: the pace sentence and the figures row that were there are the
    Figures face now. **The card is one height on every face** (ruled 18 Dec 2026, #306): it is as
    tall as its tallest face (the dial), and the **Include Commitments** `CheckboxRow`
    (`justify-center`) shows only while a chart face does, at the foot of the faces area just above the
    dots, in room those faces leave for it (`HeroFace.extra`, `pb-14`). It sits outside the swiped
    faces, so it holds still between the two chart faces and no drag starts on it.
  (Uruni `web/src/screens/Home.tsx` hero card and its `heroSize`, stepped by length; the waterline is
  `VISION.md` §4's identity. Its colours are provisional until the brand session, PRD §9.)
- **The chart card (D5)** (R17 approved the card and `recharts`; its look, the "This Period" title,
  the error boundary and the flat target while fully committed confirmed by the maintainer on the
  phone preview, 27 Nov 2026, for #155 PR 8; moved into the hero as its second face, 29 Nov 2026.)
  `ChartCard` (`components/ChartCard.tsx`), the hero's "This Period" face, with no card surface of
  its own inside the hero's: the cumulative target line against the actual line for the Period, one point
  for every Period Day, from the server's `chart.points` and nothing else. **Drawing** (`components/ChartCardImpl.tsx`, Recharts, the only
  file that imports it): the target is `--muted-foreground`, dashed; the actual is `--primary`, solid;
  Today's last stretch (the day that is not over, the server's `in_progress`) is dashed again and ends
  in an open dot. **Line style tells the lines apart, never colour**: no red, no green, no fill, no
  gradient. A legend names the two lines. Axis text is 12px (the Badge's size). The Y axis reads in
  the currency's symbol and the locale's compact words ("Rp2.4m", "Rp2,4 jt"; `formatMoneyCompact`),
  so a tick reads at a glance (ruled by the maintainer, 27 Nov 2026, replacing the bare digits); the
  ticks are the chart's own round numbers, never a server figure, which keep the one formatter; the X
  axis shows the Period's first and last day through `lib/dates.ts`, from the date strings. A tap or
  hover opens a tooltip with the day and the server's two figures. No "day X of Y", no device clock, no
  client arithmetic. **Accessibility rule:** the card is **one `role="img"`** named by the pace
  sentence (or, with no pace to read, "Cumulative spending against the target for this Period"); a
  **visually hidden table** (`sr-only`, a sibling of the image and not inside it, since an image's
  children are presentational) lists the same `points`, one row for each day, an empty cell for an
  actual after Today and "today, in progress" on Today's row; **Recharts' keyboard layer is off**
  (`accessibilityLayer={false}`), because a focusable SVG inside a `role="img"` is nested-interactive,
  and the chart is supplementary: the hero, the State and the pace carry the reading. **Lazy:** the
  drawing is a separate chunk behind `React.lazy` and `Suspense` (the existing `Loading` while it
  arrives), so Home's first paint never waits for it, and Recharts is imported nowhere else
  (`components/chartIsLazy.test.ts`); a chunk that fails to load leaves one muted sentence and the table.
  Colours are tokens as SVG attributes; the shadcn `ChartStyle` (a `<style>` element) is not carried
  over, so a CSP without `'unsafe-inline'` for styles stays possible. (Precedent: Balances
  `components/ui/chart.tsx` and `components/charts/*Impl.tsx`, recharts 3, behind a lazy boundary; the
  card surface is Uruni's `cardClasses.ts` card. Uruni has no chart library.)
  **Include Commitments ticked** (ruled by the maintainer at the phone check, 18 Dec 2026, #306): the
  daily target and the daily actual stay, and two lines join them: the **Monthly Budget**, flat,
  dotted ("1 3"), `--muted-foreground`, at `period_total.monthly_budget`; and **All spending**
  (`actual_all`), a 5px `--muted-foreground` band drawn **under** the 2px daily actual (z-order, so
  where no Commitment is paid the daily line rides the band), with the same dashed last stretch and
  open dot on Today. Weight, not colour, tells the two actuals apart. With no `period_total` it stays
  the two daily lines. The card is still named by the pace sentence, which is daily in both modes;
  the hidden table gets the matching columns.
  **The legend is in rows, references above values** (ruled 18 Dec 2026): unticked, Target and Actual
  on one row; ticked, Target and Monthly Budget, then Daily spending and All spending. All spending's
  key is drawn as much wider as its band (5 to 2), so the key matches the line. Recharts' own legend
  items, grouped (`legendRows`), never an authored legend.
- **Spending by day, the bar face** (ruled by the maintainer 18 Dec 2026, #306): the hero's fourth
  face, `BarsCard` in `components/ChartCard.tsx`, drawn by `DayBarsImpl` in the same lazy chunk and
  tokens as the chart card. One bar for each Period Day up to Today, from the server's `day_spent`.
  A day refunds beat draws below the zero line, unclamped (`stackOffset="sign"`). Today's bar is open
  (`--card` fill), outlined and dashed ("2 3"), as the chart's last stretch and open dot are. A flat
  dashed `--muted-foreground` line at the Baseline Daily Budget is drawn wherever Figures shows a
  Baseline: never while fully committed, never in Fixed mode. **Ticked**, each bar is **stacked**: the
  daily segment solid `--primary`, the Commitments' (`day_spent_commitments`) **striped** on it (an
  SVG pattern of the empty `ShareBar`'s stripes, outlined `--muted-foreground`), so pattern and
  position, not colour alone, tell them apart; each segment stacks on its own side of zero; both are
  hollow and dashed on Today; the Baseline line stays. The legend's rows follow the chart card's:
  Baseline first (when there is one), then the bars ("Spending by day"; ticked, Daily spending and
  Commitments). The face is one `role="img"` named "Spending for each day of this Period" with a
  visually hidden table of the same days (ticked: Daily spending, Commitments, All spending), and the
  keyboard layer is off. No client arithmetic: every figure is the server's string.

- **The Period selector** (`components/PeriodSelector.tsx`; ruled 2 Dec 2026, #172 B-view frontend).
  One row directly above the hero card, in the page flow and outside the card so it holds still
  while another Period loads, fails or is a gap: a **liquid-glass panel** (`panel-glass`, the bottom bar's
  glass with its rim all round; `rounded-xl`, not a pill, ruled 11 Dec 2026) holding a ghost
  `Button` "‹" at one end, the themed Radix `Select` (borderless, transparent) naming the Period on
  screen, and a ghost `Button` "›" at the other, each arrow `rounded-lg` and set off from the
  picker by a `--border` hairline 20px tall (ruled 11 Dec 2026). It reaches only the Periods the server listed
  (`periods`: oldest first, the current Period last, gaps included); "‹" is disabled on the first and
  "›" on the current one, and it is not there when only one is listed. A Period is named by the
  server's dates through `budget.window` with the month **abbreviated** ("1 Nov to 30 Nov 2026", the
  shared year said once; the one exception to the long-style date rule, so a Period fits one line,
  in the panel and its list), never by its `YYYY-MM` label (that is the URL's, `?period=`) and never
  as a "month" or "closed". The arrows are 44px and
  named for the Period they lead to ("Previous Period: 1 October to 31 October 2026"; the plain
  direction when disabled), the picker is named "Budget Period". Choosing the current Period removes
  the parameter. The selector itself edits nothing. No
  Uruni or Balances precedent for a period selector as a whole was found; the arrows are the
  calendar header's month arrows (`DateField`, ruled 25 Nov 2026, #140 PR 3b) and the picker is
  the short-list `Select` (§ Forms, Pickers). An arrow that reaches the end of the list hands
  keyboard focus to the other arrow, and a link to a past Period holds the selector's row while
  it loads. The past Period's own hero, the **outcome**, is `HeroDial` with no Today: "Spent", the
  settled spend with "of <Daily Pool>", the ring whole with no marker and no "days left", the
  State's boat as it ended, and a face named "Outcome"; a **gap** is an `EmptyState` ("No Budget was set for this past
  Period.").
- **Editing a past Period's Budget** (ruled by the maintainer, 2 Dec 2026, #172 B-edit frontend).
  **Two ways in.** The Budget screen carries the same `PeriodSelector` as Home, directly below the
  page title: `?period=YYYY-MM` in the URL, absent is the current Period, choosing the current Period
  removes the param, and a param the server refuses (`VALIDATION {period}`) or that names the current
  Period is dropped in place. Its Periods are the server's `periods` from the dashboard, never worked
  out on the client, and it is not there when only one is listed. While the selector is there it
  names the Period, so the screen's window line ("1 November to 30 November 2026") is not; with no
  selector the window line stays. Home's past Period carries a **full-width outline button** "Edit this
  Period's Budget" (`ButtonLink`, `components/ButtonLink.tsx`: a link wearing the outline `Button`, since it navigates)
  directly under the outcome hero, and its gap `EmptyState` the same button "Set a Budget for this
  Period", both to `/budget?period=<label>`.
  **A past Period's Budget screen shows the Period's parts only**: the Monthly Budget (a
  `MoneySetting`, so a gap's is the existing "Set your Monthly Budget" empty state and saving it
  materialises the Period), the figures, the over-allocated note and each Category's allocation per
  Bucket, with the inactive-Category rule (R9) applied to that Period's allocations. The expected
  monthly income, "Add a Category" and "Show inactive" are the current Period's and are not
  there. **Its Category dialog is titled with the Category's name and holds the allocation field alone** (no name, Kind or Deactivate and
  Delete: those are the Category's, not the Period's) and sends `PATCH /budget?period=`. **No marker,
  warning or "edited" note**: the selector alone says which Period is on screen, and the copy never
  says "closed" or "month" (ruling 5). The current Period's screen is unchanged.

**Lists**

- `ListCard`, `ListRow` (`components/List.tsx`): the raised divided list, and its 44px tappable
  row that opens an edit dialog. **Every list's surface is `listSurface`** (`rounded-md list-glass`,
  `styles/index.css`): `--card`, a shade lighter than the page, with the bars' `--glass-rim` 1px all
  round, its `--glass-glow` falling from the top edge and a soft `--glass-shadow` lift, solid as the
  hero is; `ListCard`, `DayGroup` and `FilterRow` share it, and no list draws its own border (ruled by
  the maintainer on the phone preview, 18 Dec 2026, replacing the hairline `border`). **`ListCard bare`** drops the surface for rows on a surface that is
  already a card, so cards never nest: hairlines between rows only, the rows' inset pulled back so
  their text lines up with the card's (the hero's Figures face; Uruni `web/src/screens/Home.tsx`'s
  figure lines on its hero; confirmed by the maintainer on the phone preview, 16 Dec 2026, #186). The row (muted title when inactive, a trailing badge slot). A row may end in
  an amount, `trailing`, as `FigureRow` shows one: `tabular-nums`, medium. `trailingMuted` sets the
  words that stand where an amount would ("No allocation") in the muted colour at regular weight. A
  Category with no allocation reads "No allocation" there and is never shown as zero; with a badge,
  the badge sits beside the title and the amount ends the row. Category rows on `/budget` are
  `ListRow`s. (Confirmed by the maintainer, 23 Nov 2026, for #130 PR 3.) A row is named one of two
  ways, never both: `label` is its `aria-label`; `verb` is `sr-only` text read before the row's own
  text, with no `aria-label` (the Backups list; Uruni `Backup.tsx`; confirmed by the maintainer on the phone, 27 Dec 2026, #370).
- `Badge` (`components/Badge.tsx`): the "Inactive" pill. Neutral only.
- `DayGroup`, `ExpenseRow`, `FilterRow`, `LoadMore` (`components/ExpenseList.tsx`): the Expenses list. `DayGroup` is
  a `SubsectionLabel` h3 over a bordered divided list, one per day ("Today", "Yesterday", else the
  weekday and date, the year only when it differs from today's); `ExpenseRow` is a two-line
  `li` holding one full-width link, at least 44px with a hover tint and a focus ring: a title (the
  description, else the Category, else a muted "Uncategorised") over a muted detail line (Pocket,
  Category when not already the title, time; joined " · "), the amount in `tabular-nums` medium, then
  a `CaretRight` chevron, since it opens the edit route. Its accessible name is "Edit {title},
  {amount}" ("Edit Lunch, Rp45,000"). `FilterRow` is the one row above the list that narrows it, a
  bordered link ending in a chevron: "Needs a category (N)" on `/expenses`, shown only while N is
  above zero, with no badge, no colour and no prompt (#140 R8). It sets `?uncategorised=true`; that
  view is titled "Needs a category" (27 Nov 2026), and has a "← All Expenses" `BackLink`, a `MutedText` line ("Expenses with no Category."), the same
  day-grouped list, an `EmptyState` when nothing is left, and no `FilterRow`. (Confirmed by the maintainer, 25 Nov 2026, for #140 PR 4.) `LoadMore` is a full-width
  outline button that reads "Loading…" while it fetches. Never infinite scroll.
  **The filter** (#192, PRD E11; confirmed by the maintainer on the phone, 15 Dec 2026; Uruni
  `TransactionFilterDialog`): `?category=`, `?pocket=` and `?period=` (a `year_month` the server
  listed) filter the list on the server. Unfiltered, an icon-only outline Filter button
  (Phosphor `FunnelSimple`, `regular`, `aria-label` "Filter") sits beside the search field under the
  title (the icon-only form confirmed on the phone, 16 Dec 2026, #309: a labelled one leaves the field
  too narrow at 360 px); the Recycle Bin link stays in the title row. Filtered, `ExpenseFilterSummary` replaces it: a bordered card reading "Showing", then what the
  filter names joined " · " (a Period by its dates, as Home's selector names it), over two
  outline buttons, "Change" (reopens the dialog) and "Clear" (the whole list); the "Needs a
  category" `FilterRow` is hidden, and an empty result reads "No Expenses match this filter."
  `ExpenseFilterDialog` (`?filter=open`) holds one `Select` each for Category, Pocket and Period,
  every one starting at "All"; inactive Categories and Pockets are offered, marked "(inactive)";
  Periods come newest first. "Show" applies by replacing the dialog's history entry, so back
  returns to the list as it was; "Clear" in the footer shows the whole list. (Uruni `web/src/
screens/Home.tsx` purpose row, `web/src/components/LoadMore.tsx`; ruled 25 Nov 2026, #140 PR 3b; the link and the chevron, confirmed by the maintainer, 25 Nov 2026, for #140 PR 4.)
  **The search** (#309, PRD E12; confirmed by the maintainer on the phone, 16 Dec 2026; Uruni
  `web/src/screens/History/Transactions.tsx`): a `SearchField` fills the row under the title, the
  Filter button beside it, on the whole list and on the "Needs a category" view, never on the Recycle
  Bin. It searches on the server (`?q=`), never the rows already loaded. The text is local while
  typed and reaches the URL 300 ms after the last keystroke, replacing the history entry (one entry a
  search, not one a keystroke); a change from elsewhere (back, a link) replaces the field's text, and
  emptying the field drops `?q=`. A filter applied or cleared keeps the search; Home's links carry
  none. While searching, the "Needs a category" `FilterRow` is hidden, and an empty result reads
  "No Expenses match “{q}”." (id-ID "Tidak ada pengeluaran yang cocok dengan “{q}”."), with or
  without a filter; a failed search is the `ErrorState`, never that line. The placeholder names
  only what fits at 360 px ("Description, Category, Pocket"); no live region announces results.
- `FigureRow` (`components/FigureRow.tsx`): a read-only `li` for a `ListCard`, label left, amount
  right in `tabular-nums` medium; with `to` (and a `linkLabel`), the whole row is one link with a
  hover tint, a focus ring and a trailing `RowChevron` (#192). A negative figure is neutral, never coloured. A figure that cannot
  be computed yet is hidden, not shown as zero. An optional `badge` (the "Inactive" `Badge`) sits
  beside the label, and `muted` sets the words that stand where an amount would in the muted colour at
  regular weight. (Confirmed by the maintainer, 23 Nov 2026, for #130.) More options, `detail`,
  `labelMuted`, `bar` and `small`, belong to Home's D6 and D7 rows below.
- `CountTable` (`components/CountTable.tsx`): a small read-only `<table>` of whole-number counts,
  one row per kind (`th scope="row"`) and one column per measure (`th scope="col"`), with a
  `caption` naming it. `text-sm`, caption and headers `text-xs` muted, numbers right-aligned in
  `tabular-nums`, one hairline under the headers, never coloured. Afloat's first visible table, for
  the Restore preview (§ Settings > Backups). (Uruni's Dues `StatusGrid`; ruled by the maintainer on
  the phone preview, 23 Dec 2026, #326.)
- `IndexGroup`, `IndexRow` (`components/IndexGroup.tsx`): Settings' index (§ Layout and navigation):
  a group is a `SectionTitle`, a `MutedText` sentence and one `listSurface` card with `divide-y`; a row
  is an `li` holding one link, 44px, hover, press and inset focus fills, a name that never wraps, a
  muted state cut with an ellipsis, and a `RowChevron`. **Proposed, pending the maintainer's phone
  check** (Uruni `web/src/screens/Settings/index.tsx`, ADR-054; #339).
- `ShareBar` (`components/ShareBar.tsx`): how much of an allocation has gone, drawn under a
  `FigureRow` through its `bar` option, full row width under both lines. An 8px `bg-muted` track
  that runs to 125%, a thin tick at 100%, the fill in `--primary`, the share past 100% in
  `--attention`, and the fill stops at the track's end. Against an allocation of zero or none it is a still, **striped** track
  instead: thin -45° stripes of `--muted-foreground` at 45% opacity, no fill and no tick, as the dial
  hatches what is not in use (ruled by the maintainer on the phone preview, 18 Dec 2026, replacing
  "nothing"; a solid grey read the same as `--muted` and was dropped); a negative share draws empty. `aria-hidden`: the figures beside it say it. (Balances'
  `DashboardScreen` breakdown bar; ruled by the maintainer on the phone preview, 28 Nov 2026.)
- **Home's Daily spending and Pockets rows (D7)** (confirmed by the maintainer on the phone preview,
  27 Nov 2026, for #155 PR 7, R18.) Each section is a `Section` (a `SectionTitle` h2, "Daily spending"
  and "Pockets", retitled from "By Category" and "By Pocket" on 1 Dec 2026) holding a `ListCard` of
  `FigureRow`s. Home's order is the hero, **Totals, Daily spending, Commitments, Pockets**: daily spending
  is what a Household looks for first after the Totals (ruled by the maintainer, 1 Dec 2026, replacing Commitments
  first; Totals added 18 Dec 2026, #332). Where the Category has an allocation in force, the amount is the **share
  figure** "Rp40.000 / Rp1.500.000 (2%)", set `small` (the List small size, 12px, still `tabular-nums`
  medium) so the longer line sits beside its name, over a `ShareBar` (ruled 28 Nov 2026, replacing
  the 27 Nov `detail` line "of Rp1.500.000"). The percent is whole and toward zero, so 100% shows
  only once the whole is spent, grouped as the locale groups, and absent against an allocation of
  zero ("Rp0 / Rp0"), where the bar is the striped track. A Category without an allocation and the
  uncategorised row show the spent alone at the full List row size over the striped track (ruled 18 Dec
  2026, so every Daily spending row has one shape); a Pocket shows the spent alone with no bar; never "No allocation" or
  zero. `labelMuted` is the muted title of an inactive row, with the "Inactive" `Badge`
  beside it as every list row has. The amount is the row's spent, `tabular-nums` medium, formatted
  half-up like every figure but the allowances; a refund can make it negative and it stays neutral. The
  row for spending with no Category is titled "Uncategorised" in the muted title (as `ExpenseRow` titles
  it), is not a link and carries no badge: Home never prompts about a missing Category ("Needs a
  category" stays on `/expenses`). **Every other Daily spending row, and every Commitment row, is a link** (`FigureRow`'s `to`): the whole row opens `/expenses` filtered to its Category
  and the Period Home is showing, so its Expenses add up to the figure tapped, and it ends in a
  `RowChevron` as every row that opens a route does. Its accessible name is "{name}: see its
  Expenses". Pocket rows open nothing. (Ruled by the maintainer, 15 Dec 2026, #192.) Rows keep the order the server sent. A row whose spending nets to zero still shows, as "Rp0",
  and an allocation of zero reads "Rp5.000 / Rp0": both are shown as they are (confirmed by the maintainer,
  27 Nov 2026). There is no meter, difference or other colour, and no live region. A section with no row shows the sentence "Nothing recorded
  yet this Period." (the Empty rule) and keeps its heading.
- **Home's Commitments section (D6)** (confirmed by the maintainer on the phone preview, 27 Nov 2026,
  for #155 PR 9, per R16.) A `Section` ("Commitments") between Daily spending and Pockets, holding a
  `ListCard` of `FigureRow`s, one row per Commitment in the order the server
  sent (the Category list's order, which is by name); its Total moved to the Totals section (#332). Every row reads as D7's share
  figure, paid for spent: "Rp1.500.000 / Rp2.000.000 (75%)", `small`, over a `ShareBar` (ruled
  28 Nov 2026, retiring the status words "still due", "Paid" and "more than you set aside" and the
  "paid of" line; `still_due` stays on the wire, unshown). An inactive Commitment gets
  `labelMuted` and the "Inactive" `Badge`; one with an allocation of zero and nothing paid says nothing and
  is left out, as `/budget` leaves out an inactive Category without an allocation (the Totals'
  Commitments row still counts it; ruled by the maintainer, 27 Nov 2026; confirmed 15 Dec 2026, #186). A refund shows as it is ("-Rp50.000 / Rp0"), as
  D7 shows "Rp0" (confirmed by the maintainer, 27 Nov 2026). No meter, words about the figures or
  live region. With no Commitment, or every row left out, the
  section keeps its heading over "Your Commitments will appear here." (the Empty rule; every row left
  out confirmed by the maintainer, 18 Dec 2026, #332).
- **Home's Totals section (D7)** (confirmed by the maintainer on the phone preview, 18 Dec 2026,
  #332.) A `Section` ("Totals") directly under the hero, before Daily spending: one `ListCard` of up
  to three `FigureRow`s in the Commitment row form, the share figure "<spent> / <whole> (<percent>)",
  `small`, over a `ShareBar`, none a link. In order: **Daily spending** (against the Daily Pool,
  `daily_total`), **Commitments** (paid against the Commitments Budget, `commitments`) and **All
  spending** (against the Monthly Budget, `period_total`). Where Commitments are not shown, the card
  holds All spending alone. The section is not rendered while the Period has no Monthly Budget and
  has no empty state; with a Monthly Budget it shows zeros as they are. Each figure is on Home once:
  the Daily spending, Commitments and Pockets sections are plain lists with no total row. The server
  sends every figure; the client derives only the percent. The Totals are display lines: no pace, no
  tone beyond the share bar's attention colour past 100%, nothing in the hero.

**Notices**

- `NoticeCard` (`components/NoticeCard.tsx`): a one-time notice in the page flow. The card surface
  (`bg-card`, `border`, `rounded-lg`, `px-4 py-3`, `text-sm`, children at `gap-2`) with a 44px ghost
  dismiss "✕" at its top right (`aria-label` "Dismiss") and the right padding clear of it. Its body
  is catalogue text (`BodyText`, `MutedText`, `TextLink`); the names a notice reports (the
  Household, the Pocket, the currency) are a plain `<strong>` inside the sentence, the only bold
  inside running text. It sits under the `PageTitle`. Dismissing it moves focus nowhere: it is not
  sent to the title (the maintainer, 24 Nov 2026). (Uruni `cardClasses.ts` card; ruled 24 Nov 2026,
  #140 R2; confirmed on a phone mock.)

**States** (`components/states.tsx`): `Loading`, `ErrorState`. `UpdatePrompt`
(`components/UpdatePrompt.tsx`): the update banner, sitting where bottom toasts do (`clearOfTabBar`,
`lib/tabBar.ts`) and above the tab bar (`z-20`), so both its buttons can be tapped (#153).

**What floats over the page** (toasts and the update prompt) wears the `--raised` surface: the card's
white in light, where the shadow carries it; `--muted`'s #14354a in dark, where the card is 1.11:1
against the page and the floating surface blended in. (Uruni's update banner sits on its tinted
`--secondary`. Confirmed by the maintainer, 27 Nov 2026, for #153.)

**Toasts**: `lib/plainToast.ts` (`toastPlain`, `toastSaved`, and `toastError` for a failure with
no form open) and `lib/undoToast.ts` (`toastUndoable`, `toastWithAction`), all tap-to-dismiss (`lib/tapToDismiss.ts`)
and all through the one `Toaster` (`components/ui/sonner.tsx`). Toasts follow the person's chosen
appearance, not the OS. (Confirmed by the maintainer, 23 Nov 2026, for #124.)

**Dialog actions** (`components/DetailActions.tsx`)

- `DetailActions`: the record-level acts of an edit dialog (Deactivate or Reactivate, Delete), in a
  two-column grid of outline buttons below a hairline (`border-t`), above the footer. The destructive
  act comes last, in the destructive text colour; an odd one out spans both columns (`fullRow`). No
  icons in the buttons, save one an action is given as its `icon`, decorative, 16px and before the label:
  only a Backup's Restore has one. (Uruni `web/src/components/DetailActions.tsx`, #768; ruled 22 Nov;
  icons elsewhere: § Icons. The `icon` was confirmed by the maintainer on the phone, 27 Dec 2026, #370.)
- **The destructive tone**: `Button` `variant="destructive"` (tinted background, destructive text),
  and DetailActions' destructive act, an outline button with destructive text. For a Delete and
  nothing else. (Uruni `web/src/components/ui/button.tsx`, `DetailActions.tsx` `ActionButton`; ruled
  22 Nov.)

**Primitives** (`components/ui/`): `Button` (`default` / `outline` / `ghost` / `destructive`, sizes `default` and
`sm`, both `h-11`), `Input`, `Label` (the field label), the Radix `Select`
(`select.tsx`), `SearchSelect` (`search-select.tsx`), `Dialog` with `DialogContent`, `DialogHeader`, `DialogTitle`, `DialogFooter`
(`dialog.tsx`), `Toaster` (`sonner.tsx`).

## The invitee's page (`/join`)

**Confirmed by the maintainer on the phone preview (#205).** The page composes `AuthCard`, `PageTitle`, `MutedText`, `BodyText`, `Form`,
`Field`, `Label`, `Input`, `Button`, `FieldHint`, `FieldError`, `Loading`, `ErrorState` and `TextLink`, and adds no element.
(Nearest precedent: Balances' accept-invite screen; Uruni has none.)

- The link is `<origin>/join#<token>`. The token is read from the fragment, stays there until the
  account exists (so a reload works), and is sent only in a POST body: never in a path, a query, a
  link `href`, storage or a log. Success is `navigate(routes.home, { replace: true })`, so Back does not
  carry it. No toast and no `NoticeCard`.
- **States, checked in this order** (as `JoinPage` does): `/me` or `/auth/methods` failed
  (`ErrorState` with Try again, for whichever failed); either still loading; the join succeeded
  (Loading, until Home opens); **signed in** ("You already belong to a Household. An account belongs
  to one Household.", a link to Home, no form, no lookup request); **local sign-in off**
  (`register.unavailable`, a link to sign in); **dead link** (no token in the hash,
  `INVITATION_NO_LONGER_VALID`, or `VALIDATION` on `token`, from the lookup or from the submit
  alike: "This invitation is no longer valid. Ask the person who invited you for a new one.", a link
  to sign in, no form); a lookup failure other than the dead link (`ErrorState` with Try again);
  lookup loading; **an address that already has an account** (`EMAIL_TAKEN`, its own state, naming
  the address, a link to sign in, no retry); **valid**.
- **Valid:** the `PageTitle` names the Household; one muted sentence names the inviter; the address
  is a **read-only** `Input` (it is the invitation's, not the person's to change), muted:
  `Input` styles `read-only` with the muted background and text, so any read-only field looks
  this way; then a required
  name ("Your name", no "(optional)") and the password with register's hint; then, in one
  `BodyText` with no warning tone, the two facts (an account belongs to one Household for good;
  every member sees all of its spending); then "Join {{household}}", "Joining…" while pending.
- **Failures:** `WEAK_PASSWORD` under the password; `VALIDATION` on `user_display_name` under the
  name; `429` and everything else in the form above the button. A blank name shows "Enter your
  name." on blur once edited and on submit, and sends no request.
- The lookup does not retry (`retry: false`): a `409` is an answer. It does not refetch on focus or
  reconnect, so the form is never replaced mid-fill. The join mutation keeps nothing past the page
  (`gcTime: 0`), and a second submit while one is in flight is ignored.

## Settings > Members

**Confirmed by the maintainer on the phone preview (3 Dec 2026, #206).**
Precedents: Balances' Settings > Members (`invite.copyLink`, `members.revoke*`), `NoticeCard` and the
no-confirm rule (§ Feedback); Uruni has no members screen.

- **Members is a Settings page** (ruling D15, since #339 its own page at `/settings/members`, a row of
  the index's Household group): its title is the page's `PageTitle`; its "Pending invitations" is an
  `h3` `SubsectionLabel`.
- **A member row is not a control** (P7): `StaticRow` (`components/List.tsx`), a plain `li` at least
  44px, with nothing to open, no chevron and no hover. A User is listed by `user_display_name`; the
  caller is marked "(you)" as muted **text** beside the name, not a `Badge` (P3).
- **A pending invitation row** is a `StaticRow` with a trailing ghost "Revoke" `Button` (44px) named
  "Revoke the invitation for {{email}}". No per-row expiry (P4: an instant has no formatter, and the
  device clock is not used for it). Empty: "No pending invitations."
- **Revoke is immediate** (P2): no confirm, because a slip costs one new invitation, and no Undo,
  because a revoked link cannot come back. One plain toast naming the address. A `404` means it is
  already gone: the lists refetch and no error toast is raised. (No-confirm rule: § Feedback, R3.)
- **The invite dialog** is URL-driven (`?new=invitation`), one email `Field`, [Cancel | Invite], and
  closes on an outside tap (it is not a money dialog). It never changes mode. `EMAIL_TAKEN` and
  `VALIDATION` on `invited_email` show under the field. **No client id**: see the exemption in
  § Forms.
- **The one-time link card** (P1): on `201` the dialog closes and a `NoticeCard` opens in the Members
  page holding the address it is for, the link `<origin>` + `routes.join` + `#<token>` in a
  read-only selectable `Input` (the fallback when the clipboard is refused), a **Copy** outline
  `Button` that reads "Copied" once it has worked, and one `MutedText` sentence: shown once, works
  once, lasts 72 hours. It is component state only: gone when dismissed, on leaving Settings and on
  refresh, never stored, never in a URL, a log or the query cache (`gcTime: 0` on the create). The
  create ends in one plain toast, "Invitation created".
- **The card's place and focus:** the card is the first thing in the Members section, above the
  Users list, and sits outside the list and error states, so a failed list refetch does not hide
  it. After a create, focus lands on its Copy button, so it is in view and reachable on a phone. It
  goes away by itself when its invitation is revoked or is no longer pending (someone joined). The
  link field selects its whole text on focus, so a long press or a tap copies by hand.
- **While a Revoke is in flight** every Revoke is disabled. The invite dialog's submit reads
  "Inviting…" while pending and its field is disabled.
- **The "Invite someone" button** is the full-width default `Button` below the lists, as "Add a
  Pocket" is below Pockets (§ Editing surfaces, the create action).
- **Each list is named** for assistive technology: the Users list "Members", the pending list
  "Pending invitations" (`ListCard`'s `label`).
- **A failed list** shows the section's `ErrorState` with Retry and never blocks the page's title
  and way back. A one-User Household still shows the section.

## Settings > Mail

**Confirmed by the maintainer on the phone (25 Dec 2026, #378).** Precedents: the Backups page and
its Backup passphrase part (below); Settings save by control kind (§ Forms); ADR 0009 (Per-Member
settings, M6, M11, M20) and #378's rulings L1 to L6.

- **Its own Settings page** at `/settings/mail`, the Mail row of the You group: a Member's own
  mailbox, so it sits with You, not on the Household-wide Backups page. Shown only while mail is
  on; a deep link with mail off is one `MutedText` line and makes no request.
- **Backup alerts is a `CheckboxRow`** (a checkbox, never a switch), saving on change. Its hint says
  it covers only the off-site alert and its recovery, and that Restore and too-large alerts always
  go to every Member.
- **Backups by mail is a `Select`** (Off, Daily, Weekly; id *Mati*, *Harian*, *Mingguan*) saving on
  change. **Off to Daily or Weekly opens a URL-driven dialog** (`?mail=daily|weekly`): a body naming
  the address and the frequency, Your password, and [Turn on] (*Nyalakan*) alone in the footer, as
  the passphrase's Clear dialog; one toast. Daily to weekly and anything to Off save at once, with
  no dialog and no password (L2). A stale parameter is dropped.
- **With no Backup passphrase, Daily and Weekly are disabled** (on a positive "not set" only) with
  a hint saying why and a `TextLink` to Settings > Backups. **A disabled `SelectItem` is dimmed**
  (`data-[disabled]:opacity-50`, the shared component's rule).
- **Each control sends the other's value as shown**, so two quick changes, one to each, never undo
  each other.
- **"Last mailed to you: <time>."** and **the last failure** ("The last Backup mailed to you, at
  <time>, didn't go through: <reason>.") are `MutedText`, never `role=alert`, each absent when
  there is none; `formatInstant` as Backups. No promise of a retry in the copy.

**Send a Backup now: confirmed by the maintainer on the phone (26 Dec 2026, #380).** Precedents:
"Take a Backup now" (§ Settings > Backups) and the turn-on dialog above.

- **A full-width default `Button`, "Send a Backup now"** (*Kirim cadangan sekarang*), below the
  frequency `Select` and its hints, whatever the frequency is. **Disabled only on a positive "no
  passphrase"**, explained by the hint and link already there; every other state is left to the
  server's refusal.
- **It opens a URL-driven dialog** (`?mail=now`), shaped as the turn-on: a body naming the address
  and saying the Backup is encrypted with the Backup passphrase, Your password, and [Send] alone in
  the footer. A link with no passphrase set drops the parameter.
- **While sending** (it can take minutes) the button reads "Sending…", the dialog can't be closed,
  and a `MutedText` line under the body says it can take a few minutes, inside a `role="status"`
  region mounted before it is needed.
- **Success is one plain toast**, "Sent a Backup.", or "Sent the mail, but the Backup was too large
  to attach." A wrong password or `TOO_MANY_ATTEMPTS` shows under the field, every other refusal
  above the footer; `SEND_NOW_TOO_SOON` gives its wait in minutes, rounded up.
- **`SEND_NOW_NO_BACKUP` carries a `TextLink` to the Backups page** after its sentence, in the words
  of "Take a Backup now" (`backups.take`), so the way out is one tap; it replaces the dialog's history
  entry, so Back returns to the Mail page (ruled 26 Dec 2026; not yet seen on the phone).
- **Why a mail failed is worded once** (`mail.failure.reason`), mid-sentence, for both the
  last-failure line and `SEND_NOW_FAILED`; an unknown word reads as the general one.
- **The request runs even while the browser reports offline** (`networkMode: "always"`), as the
  other password-carrying requests, and is never retried.

## Settings > Backups

**Confirmed by the maintainer on the phone preview (23 Dec 2026, #326).**
Precedents: Uruni's Settings Backups card; Members and Pockets above; ADR 0007 (D1, D2, D5, D8, O4,
O5, O6).

- **Backups is a Settings page** at `/settings/backups`, the one row of the index's **Backups**
  group, placed after Household. The row's state is the count of listed Backups (pre-restore ones
  included), absent while the list loads or fails. Its title is the page's `PageTitle`; the muted
  sentence is the `Section` description.
- **The page, top to bottom** (confirmed by the maintainer on the phone, 27 Dec 2026, #370; Uruni ADR-057 § 8): "Take a Backup now"; the off-site press line
  (§ Off-site storage); the status; the failure, needs-attention and list-failed lines; "Undo last
  Restore" while offered; the list or its empty state; "Restore from a file"; the Backup passphrase
  part.
- **The status** (D8) is up to two `MutedText` lines, each its own, stacked above the list: "Last
  Backup: <time>", then "Off-site: <time>" only while off-site storage is set up. A line whose time is
  unknown is absent. Never a banner or a nag. (confirmed by the maintainer on the phone, 27 Dec 2026, #370.)
- **A Backup row** is a two-line `ListRow`, as an Expense row is: the time on line 1, then
  "<kind> · <where it lives>" as its muted `listSmallText` `detail` line ("Manual · On this
  server"; a pre-restore Backup reads "Before a Restore · Stays on this server"), both truncating,
  no chevron. (A trailing "<kind> · <where>" crowded the time on a phone; two lines ruled on the
  phone preview, 23 Dec 2026.) Its accessible name is its own text led by the `sr-only` verb "Open
  Backup details" (*Lihat rincian cadangan*), with no `aria-label` (confirmed by the maintainer on the phone, 27 Dec 2026, #370). It opens a URL-driven
  dialog (`?backup=`): a `ListCard` of `FigureRow`s, Taken, Kind, Kept (*Dibuat*, *Jenis*,
  *Disimpan*; never "Lokasi"), then `DetailActions` [Download | Restore], Restore with Phosphor
  `ArrowCounterClockwise` before its label (confirmed by the maintainer on the phone, 27 Dec 2026, #370).
- **Download and Restore stack on the row's dialog** as their own URL params (`?download=`,
  `?restore=`): Back returns to the row's dialog, which is hidden while either is open. After a
  success every dialog closes.
- **Download** asks for the password (D2); a wrong password shows under the field,
  `TOO_MANY_ATTEMPTS` with its wait. It ends in one toast, "Downloaded {name}."
- **Restore is one dialog** with the counts preview and the password field together and one
  [Restore] in the footer, disabled while the password is blank. It replaces the row's dialog, never
  stacks on it. Its sentence names the Household by its display name, "<Household> goes back to how it
  was at <time>. ..." (confirmed by the maintainer on the phone, 27 Dec 2026, #370). The preview is a `CountTable`
  (`components/CountTable.tsx`, Uruni's Dues `StatusGrid` shape): a real `<table>` captioned "What
  would change", one row per kind (Expenses with the Recycle Bin included, Pockets, Categories,
  Budget Periods, each a `th scope="row"`), columns Leave, Come back, Changed; zeros included,
  numbers right-aligned in tabular figures, `text-sm` with `text-xs` muted caption and headers, one
  hairline under the headers, no colour, no totals (D1). (Prose lines first; the table ruled on the
  phone preview, 23 Dec 2026.) An outside tap closes it until a password
  is typed; the X and Esc always close it; nothing closes it while the request runs. Success is one
  toast, every cached query but `/me` dropped and `/me` asked again. The Member stays signed in, on a
  new session, and everyone else is signed out (#406, which reverses D3); the last sentence of both this
  confirm and Undo's says so: "Everyone else in the Household is signed out, and so are your other
  devices." / "Semua anggota lain dan perangkat Anda yang lain akan keluar otomatis." (approved by the
  maintainer, 27 Dec 2026.) A `401` on another request while either runs does not end the session
  (`api/queryClient.ts`); the reload after it asks again.
- **A lost answer** (no answer, or one that is not Afloat's own error, #416; as Uruni) keeps the
  Restore or Undo dialog open with a `FieldError` saying that the outcome is not known. Typing does not
  clear it. Closing the dialog goes to the Backups page and loads everything afresh, as a success does.
  With the page already left, an error toast says it, without the sentence about closing. (confirmed by the
  maintainer on the phone, 28 Dec 2026.)
- **The buttons** are full width: "Take a Backup now", the default `Button`, at the top of the page
  (not below the list, where a create action goes), and "Restore from a file", an outline `Button` over a hidden file input, below
  the list. (confirmed by the maintainer on the phone, 27 Dec 2026, #370.) Take now on an unchanged Household says nothing is new (O6), in a toast: a press
  always gets an answer.
- **A file is checked before it is sent:** larger than `backup_file_max_bytes` (32 MiB less 64 KiB,
  because the upload cap counts multipart framing) says too large without uploading; the server's
  413 is only a backstop.
- **A failed list or offline** replaces the whole section with its `ErrorState`, as Pockets does,
  buttons included; offline reads the `NETWORK` copy and never "no Backups".
- **Times** are `formatInstant` (`lib/dates.ts`): the signed-in Member's `time_zone`, never the
  device clock, long date and 24 h time ("17 December 2026, 15:30", "17 Desember 2026, 15:30").

### Undo last Restore

**Confirmed by the maintainer on the phone (26 Dec 2026, #374 and #373).** Precedents: the Restore dialog
above; #374's rulings U4 and U5.

- **The button** "Undo last Restore" is a full-width outline `Button` right under the status and
  failure lines and above the list, shown to every Member only while the list carries the offer.
- **It opens a URL-driven dialog** (`?undo=restore`): one sentence naming the Household and the time
  of the data that comes back, Your password, and [Undo Restore]. No table of counts. It closes,
  waits and reports success as the Restore dialog does. A `?undo=` with no offer is dropped.
- **A refused undo** (`RESTORE_UNDO_UNAVAILABLE`, or `BACKUP_RESTORER_NOT_MEMBER` for a Member who
  joined after the Backup it goes back to, #373) closes the dialog, reads the list again and raises
  an error toast.

### Backup passphrase

**Confirmed by the maintainer on the phone (25 Dec 2026, #377).** Precedents: the off-site form's
passphrase fields it replaces (above, as confirmed 23 Dec 2026); ADR 0009 (Backup passphrase,
M14 to M17); #377's rulings R1 to R4.

- **A `Section subsection` at the foot of the Backups page**, below "Restore from a file", titled "Backup
  passphrase", with one sentence on what it is. Under it one `MutedText` status: "A passphrase is
  set." or "No passphrase is set. Off-site storage needs one." It never shows the passphrase (the
  API never returns it).
- **Buttons, full width:** none set, [Set a passphrase] (default); set, [Change passphrase]
  (default) then [Clear passphrase] (outline). **While off-site storage is set or failing, Clear is
  replaced by one `MutedText` saying off-site storage uses the passphrase, with a `TextLink` to
  Off-site storage** (R3), so `BACKUP_PASSPHRASE_USED_BY_OFFSITE` is never met by surprise. With
  the settings file needing attention, only off-site's needs-attention line shows; a failed read is
  one muted line and no buttons.
- **Set and change are one URL-driven dialog** (`?passphrase=set`), as the off-site form's
  passphrase fields were: Passphrase with its hint, **the repeat field appearing once something is
  typed** (cleared and hidden with it), the lost-passphrase warning as body text, then Your
  password. The passphrase is never trimmed; `new-password` on both fields, `current-password` on
  the password. First set and change have their own title and toast; **change adds one line that
  Backups already sent keep the old passphrase.** Client checks mirror the server's (12+
  characters, no leading or trailing space, the two match).
- **Clear is its own dialog** (`?passphrase=clear`): a `WarningText` that Backups already sent stay
  encrypted under it and can't be opened without it, Your password, and a refusal shown above the
  footer. One toast. A clear link with nothing to clear drops the parameter.

## Settings > Off-site storage

**Confirmed by the maintainer on the phone (23 Dec 2026, #329).** Precedents: Uruni's Pengaturan
off-site card (`web/src/screens/Settings/Offsite.tsx`, `Backup.tsx`, `RestoreDialog.tsx`; ADR-053),
which the maintainer wants generic off-site behaviour to match; Settings > Backups above; ADR 0007
(D5, D8, D9, O7, S1 to S8, T1 to T5).

- **Off-site storage is its own Settings page** at `/settings/offsite`, the second row of the
  **Backups** group after Backups. Its sentence says what it does. Set up, it shows a read-only
  `ListCard` of `FigureRow`s saying what is saved (Storage address, Storage name, Region, Path-style
  addresses, then the access key and secret key as only "Set" or "Not set"; the API never returns a
  secret), the lost-passphrase warning with a "Change the Backup passphrase" `TextLink` to
  Settings > Backups, then [Change settings] (default), [Test connection] and [Remove settings]
  (outline). Not set, one sentence and [Set up off-site storage]; **with no Backup passphrase set,
  in place of the button, one `MutedText` saying off-site storage needs one first and a `TextLink`
  to Settings > Backups** (#377, R4), so `BACKUP_PASSPHRASE_NOT_SET` is never met by surprise.
  (Uruni keeps its form inline on the card; Afloat's Settings rows each open a page, and the form
  is a dialog, as Members' and Pockets' edits are.)
- **Setup and change are one dialog** (`?offsite=setup`): Storage address, Bucket name, Region, a
  "Use path-style addresses" checkbox with its hint, Access key, Secret key, then Your password. The
  passphrase is not in this form: it is the Household's Backup passphrase, set apart (§ Settings >
  Backups, Backup passphrase; #377). **"Bucket name" is the one
  place S3's word appears**, with a muted line saying S3 calls it a bucket (but for the `id-ID`
  key-number refusal, "Bucket itu …", ruled 28 Dec 2026, #432); the read-only list says
  "Storage name". A saved secret starts blank with the hint "One is saved. Leave this blank to keep
  it." and the placeholder **"Saved"** ("Sudah tersimpan"), as Uruni's; blank keeps it.
  Access and secret keys, endpoint, bucket and region are trimmed before sending. Keys are
  `autoComplete="off"`, the password `current-password` (Uruni's marking). An outside tap is ignored once the password is
  typed, as the Restore dialog does. The client checks mirror the server's (§ Forms).
- **Test connection** answers under its button in a `role="status"` line: one sentence when all
  three steps pass, else one line each for Writing, Reading and Listing in the category's words. A
  request that fails outright is a `toastError`. The button is disabled while a test runs (#356
  keeps the cost question open).
- **Remove settings** is a plain outline button, not destructive: nothing is deleted. Its dialog
  says so in a `WarningText` ("Nothing already in your off-site storage is deleted"), asks the
  password, and ends in one toast. It also says the Backup passphrase stays (#377).
- **Off-site failures are worded by `reason`**, one `errors.BACKUP_OFFSITE_UNREACHABLE_*` string
  per category (Uruni's ten since #363).
- **Failing and needs-attention** are one muted line each, never an alert or a banner (D8); copy
  shows a plain time, never "failing for N days".

**On the Backups page (Settings > Backups):**

- **The off-site instant is its own status line**, "Off-site: <time>", under "Last Backup: <time>",
  absent while off-site storage is not set up or the time is unknown. It is `GET /offsite/status`'s
  `last_offsite_at` (#363). (confirmed by the maintainer on the phone, 27 Dec 2026, #370.)
- **A failure is one plain line under the status**, `MutedText`, never `role=alert`: what
  failed and when it was last tried, "The last upload to off-site storage, at <time>, didn't go
  through: <category>. Afloat will try again." A time, never "for N days". Without a failure to
  name it is the general sentence. The Off-site storage page shows the same line.
- **Take a Backup now answers off-site in a line under the button** and above the status (confirmed by the maintainer on the phone, 27 Dec 2026, #370),
  inside a `role=status` region mounted before it is needed, which adds no space while empty: "Sending to off-site storage…" while the press is pending (the page
  asks the status every second, and only then), then what the run found, as Uruni. The toast about
  this server stays beside it. **A failed press is said once**, by the failure line; the line
  under the button stays empty while that line shows. Confirmed on screenshots, 23 Dec 2026.
- **The ten categories are worded once** (`offsite.category`), mid-sentence and lower-case, and
  every surface that names one (a save or test refusal, the test's lines, the failure line, a
  press) uses those words.
- **Destination-only Backups are listed beside the local ones**, one row per name, newest first. A
  row only the destination holds reads "<kind> · In off-site storage", and its dialog offers
  Restore alone (the server has no route to download from the destination).
- **Where a Backup lives is also an icon**, trailing on the row in `ListRow`'s muted `trailing`
  slot: Phosphor `HardDrives` (on this server, pre-restore included), `CloudCheck` (on this server
  and off-site), `Cloud` (only off-site), at the app-wide duotone 24. It is `aria-hidden`; the
  words under the time stay the label, and it shows on every row so it always matches them. A
  table was rejected: the two-line row was ruled on the phone (#326), and a trailing column crowded
  the time.
- **Restore from the destination** tries the stored passphrase first. A Backup it does not open
  asks for its own passphrase in the same dialog, once refused, with the hint that it was uploaded
  under an earlier one; the field stays for retries and no "that passphrase" error shows until one
  is typed (Uruni's flow, U3). The code says which it is: `BACKUP_PASSPHRASE_REQUIRED` asks for
  one, `BACKUP_WRONG_PASSPHRASE` refuses the typed one (#365).
- **An encrypted `.age` file** opens its own passphrase dialog at `?unlock=file` before inspect; a
  plain file refused with `BACKUP_PASSPHRASE_REQUIRED` opens it too. The passphrase is sent in the same
  upload and kept nowhere.
- **The secret-carrying requests** (save, remove, both inspects) run even while the browser reports
  offline (`networkMode: "always"`), so no paused request holds a secret (U4).

## Typography and spacing

One font, Plus Jakarta Sans (`--font-ui`), Uruni's face; it replaced Figtree on 28 Nov 2026, whose figures read too rounded. Sizes and weights come from these roles, never per screen. (The
role table follows Uruni `docs/Design-System.md` § Typography.)

| Role                     | Size                                                      | Weight              | Colour                                | Used for                                                                                                                |
| ------------------------ | --------------------------------------------------------- | ------------------- | ------------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| Page title               | 20px (`text-xl`)                                          | semibold            | foreground                            | `PageTitle`; every screen, auth included                                                                                |
| Section and dialog title | 18px (`text-lg`)                                          | semibold            | foreground                            | `SectionTitle`, `DialogTitle`: one look (Uruni H2, 600; ruled 22 Nov)                                                   |
| Subsection label         | 14px (`text-sm`)                                          | semibold            | muted-foreground                      | `SubsectionLabel`: Uruni's grey semibold h3, one step under the section title (ruled 24 Nov 2026, #140 PR 1)            |
| Brand                    | 18px (`text-lg`)                                          | semibold            | foreground                            | the top bar's "Afloat" link                                                                                             |
| Hero figure              | 9.9cqw to 4.6cqw of the dial, stepped by length (4cqw past 24 characters) | bold | foreground, never coloured | `HeroDial`: Left to Spend Today (Uruni's Balance / display role, tabular). Ruled 28 Nov 2026 (the dial) |
| Body                     | 16px (base)                                               | regular             | foreground                            | `BodyText`, inputs, select values                                                                                        |
| Muted body               | 16px                                                      | regular             | muted-foreground                      | `MutedText`, `EmptyState`, `Loading`, `BackLink`, an inactive row's title                                               |
| List row                 | 14px (`text-sm`)                                          | regular; an amount medium | foreground                      | every list's rows: `listText` on the container of `ListCard`, `DayGroup` and `FilterRow`, inherited by its rows (ruled 18 Dec 2026, a step under Body for the information a row carries) |
| List small               | 12px (`text-xs`)                                          | regular; a figure medium | muted-foreground, or foreground for a figure | `listSmallText`: a row's second line (`ExpenseRow`, `FigureRow`'s `detail`) and `FigureRow`'s `small` share figure (ruled 18 Dec 2026) |
| Label                    | 14px (`text-sm`)                                          | medium              | foreground                            | `Label`, buttons                                                                                                        |
| Destructive label        | 14px                                                      | medium              | destructive                           | the `destructive` Button, DetailActions' Delete (ruled 22 Nov)                                                          |
| Hint                     | 14px                                                      | regular             | muted-foreground                      | `FieldHint`, `SectionDescription`, `CheckboxRow`                                                                        |
| Warning                  | 16px                                                      | regular             | attention                             | `WarningText`, never `role="alert"` |
| Error                    | 14px                                                      | regular             | attention                             | `FieldError`                                                                                                            |
| Load failure             | 16px                                                      | regular             | attention                             | `ErrorState`                                                                                                            |
| Link                     | 14px                                                      | regular, underlined | foreground                            | `TextLink`                                                                                                              |
| Badge                    | 12px (`text-xs`)                                          | regular             | muted-foreground on muted             | `Badge`                                                                                                                 |
| Tab label                | 11px / 16px line                                          | medium              | muted-foreground; primary when active | the bottom tab bar's labels (Uruni `Shell.tsx`)                                                                         |

- **Field borders** (`--input`) meet WCAG 3:1 non-text contrast against the surface they sit on:
  light `#658faa` (3.11:1 on the page, 3.46:1 on white), dark `#43708e` (3.05:1 on the page, 3.38:1
  on a card). Every field edge (inputs, `MoneyInput`, Select, SearchSelect, Date and Time triggers)
  uses `border-input`; `--border` stays the paler hairline of cards, lists and bars, which are not
  fields. (#140 PR 3b.)
- **Radius:** `rounded-md` for controls, the list card, the badge and the back link (`--radius` is
  0.625rem); `rounded-lg` for the dialog and the update banner; `rounded-sm` for a select item;
  `rounded-full` for the dialog's close button.
- **Spacing steps:** `gap-2` inside a field; `gap-4` inside a form or section, and a dialog's body;
  `gap-6` between a screen's sections (the Shell's column) and inside an auth card; `gap-1` between
  two lines of one block (the hero's label and figure); `gap-3` in a row. Row padding `px-3 py-2`;
  dialog padding `p-4`; the Shell's side gutters 1rem plus the safe-area inset.

## Layout and navigation

- **One Shell.** A **fixed** top bar and a **fixed** bottom tab bar (at most five tabs, derived from
  the URL). The active tab shows a top line **and** a primary-coloured icon and label, with
  `aria-current` (as Uruni). Fixed,
  not sticky: a sticky header rides iOS's overscroll bounce while a fixed footer stays put. Both bars
  pad for `env(safe-area-inset-*)`; `main` reserves their height. (Uruni `Shell.tsx`.)
  - **The tabs** (ruled 24 Nov 2026, from Uruni ADR-032): **Home** `/`, **Expenses** `/expenses`,
    **Capture** `/capture`, **Budget** `/budget`, **Settings** `/settings`, in that order, each an icon
    over a label. Home is first and matches only `/`; every other tab stays lit across its own
    sub-paths. Capture is raised and centred, the one verb tab, on a **rounded square**, not Uruni's
    circle (the maintainer, 24 Nov 2026). On Capture the line shows either side of the raised
    square and is Capture's active marker (Uruni the same). The bar is in the Shell: § Catalogue, "The bottom bar".
  - **The app opens on Home** (PRD Q-11, reversed 24 Nov 2026). **Capture is a full screen**, never
    a dialog, and returns to Home after a save. It is the only create without its noun's list; every
    other create lives on its own list. No floating button. (Uruni ADR-032, ADR-046.)
  - **Settings is an index of sub-pages** (the shape ruled by the maintainer, 19 Dec 2026, #339;
    Uruni ADR-054, which set aside its single stacked screen of ADR-032, kerti/uruni#966; the joined
    card, kerti/uruni#969; a page that edits one thing is its own form, ADR-055, kerti/uruni#973,
    which is why the You pages keep their forms inline). `/settings` is the index: **groups** in the
    order **You**, then **Household**, each a `SectionTitle` (h2), one `MutedText` sentence and
    **one card** (`listSurface`, `divide-y`) of rows. A **row** (`IndexRow`,
    `components/IndexGroup.tsx`) is an `li` holding one link, at least 44px, with a hover and press
    fill, an inset focus ring, the name on the left that **never wraps**, a short **state** on the
    right (muted, one line, cut with an ellipsis) and the `RowChevron`. The You group has up to three rows:
    **Profile** (name, language, appearance, time zone), **Sign-in** (email and password; id
    *Profil*, *Cara masuk*; the second only where local sign-in is on, shown on a positive answer as
    its forms were; Google sign-in's settings, if it brings any, join it there) and **Mail** (id
    *Email*; only while `GET /me` says `mail_enabled`, with no state text, § Settings > Mail, #378). The states: Profile
    your name, Sign-in the email signed in with, Household the Household's name, Members `n
    Members`, Pockets `n Pockets` (the active ones, as the Pockets page lists them by default;
    plural-aware, id-ID `n anggota`, `n kantong`). **A state whose read is loading or has failed is
    simply absent**: the row stays, and the index never blocks or shows an error for it. It reuses
    the sections' own queries, with no endpoint of its own. **One page for each thing** at
    `/settings/<thing>`: `/settings/profile`, `/settings/sign-in`, `/settings/household`,
    `/settings/members`, `/settings/pockets`, each today's section unchanged, its title the page's
    `PageTitle` (the section's old h2), a `BackLink` "← Settings" above it as the Recycle Bin's, and
    the Settings tab lit (`NavLink`, no `end`). Sign-in's two forms, Email and Password, are its
    `SectionTitle`s (h2) under the page's h1; Members' "Pending invitations" stays a
    `SubsectionLabel`. **Old paths are not kept**: the maintainer ruled, 19 Dec 2026, that no
    redirect is carried for an address from before the index (`/settings/user`, `/pockets`,
    `/settings?new=pocket`), and an unknown path goes Home as any other does. A later group
    (Backups, #326; off-site storage, #329) adds its row and its page to this pattern, and **no
    group or row stands in for one not built yet**. The group order and headings, the two group
    sentences, the row anatomy (`IndexRow`) and Members and Pockets as their own rows were confirmed
    on the phone preview, 19 Dec 2026. **Proposed, pending the maintainer's phone check:** the You
    group's split into Profile and Sign-in (asked for by the maintainer on that preview, over one
    "You" row; "Sign-in" over "Login" because CONTEXT and the UI say sign in), their names and
    states. Capture's empty state links to the Pockets page, "Go to Pockets" (ruled 19 Dec 2026).
    Budget and its Categories are an operation and keep their own tab (Uruni ADR-047: configuration
    in Settings, operations where the money is; Members ruled 3 Dec 2026, #206, § Settings >
    Members). The Email section opens with a `MutedText` naming the address in use ("Signed in as
    a@example.com"), above the change form (Uruni `Settings/User.tsx`; ruled 27 Nov 2026). The
    Pocket dialogs (`?new=pocket`, `?edit=pocket:<id>`) are URL-driven on `/settings/pockets`, and
    the invite dialog (`?new=invitation`) on `/settings/members`. This replaces the 24 Nov 2026 rule
    "one screen in sections, not a list of links" (which itself set aside #119's "no settings hub").
    Sign out is in the top bar, below.
  - **The Recycle Bin** is a sub-screen of Expenses (`/expenses/recycle-bin`, "← Expenses", Expenses
    lit). Neither Uruni nor Balances has one; the shape is Afloat's own. **Its entry point** is a
    `TextLink` on the right of the `/expenses` title row, with no count, so Load more never moves
    it; it is absent on the uncategorised view. The bin is a flat list in served order with no day
    headings; a row's detail line opens with its date in day-heading words. **A bin row** is a
    button (no chevron) that opens a **read-only dialog** ("Deleted Expense", `FigureRow`s, URL
    `?expense=<id>`) with one act, Put back, in `DetailActions`; an outside tap closes it. Put back
    ends in one plain toast, no Undo; a refusal follows the refusable-act rule. (Ruled by the
    maintainer, 26 Nov 2026, #140 R11, PR 5.)
  - A screen that becomes a tab loses its "← Home"; a sub-screen keeps its back link.
  - The top bar is 3.5rem plus the top safe-area inset, in `header-bar` (Catalogue, `Shell`).
    It holds the "Afloat" link home on the left with `AppVersion` under it, and Sign out on the right.
    (Uruni `Shell.tsx`, without its measured `--shell-header` and banner slot.)
  - **Sign out is the top bar's right-hand icon**: a 44px ghost button holding Phosphor `SignOut`
    (`regular`, a control glyph), named "Sign out" on the button, not a tooltip, with no confirm;
    a failed sign-out is an error toast. (Uruni `Shell.tsx`; ruled by the maintainer, 15 Dec 2026,
    #186, replacing 27 Nov's "Sign out ends Settings".)
  - **A new screen opens at its top**: a push or replace to another path scrolls to the top; back
    and forward leave the scroll alone, and a dialog opening on the same path is not a new screen.
    **Tapping the tab already showing** scrolls to its top and refetches every query on screen,
    without navigating (Uruni). A tab's sub-path or filter (`/expenses/:id`, `?uncategorised=true`)
    is not the tab itself: that tap navigates as usual. (Ruled by the maintainer, 27 Nov 2026.)
    **On Home that tap is also seen** (ruled by the maintainer, 1 Dec 2026, since a refetch that keeps
    the figures shows nothing): the hero comes back to the dial and replays what Home opening plays,
    the sea settling and the ring growing, as the sign the figures are being read again. The other
    tabs stay silent; under reduced motion nothing moves.
  - The session check's Loading and ErrorState render in the auth card, before the Shell, so Sign
    out is never offered on a screen about to redirect to login.
- **One column, set once in the Shell:** `max-w-xl` (576px), centred. Screens never set their own
  width. Auth screens (login, register, join, onboarding) are the exception: a `max-w-sm` card. (Uruni.)
- **Screen title:** one `h1`, 20px (`text-xl font-semibold`), sentence case, on every screen: the top
  bar's "Afloat" is a link, not a heading. (Uruni.) **Home's is visually hidden** ("Home",
  "Beranda", `PageTitle visuallyHidden`): the lit tab and the hero already say what the screen is,
  so it stays for screen readers only. (Ruled by the maintainer, 27 Nov 2026.)
- **Sub-screen back:** a quiet link, top-left above the title, naming its destination ("← Home"),
  at least 44px tall: a router `Link` with a Phosphor `ArrowLeft` (`regular`), never a button. (Uruni `BackLink`.)
- **Routes come from one builder module**, `lib/routes.ts`; no path literals in components (an ESLint
  rule fails a `to="/…"` or `navigate("/…")` literal). (Balances.)
- **Tabs, filters and an open dialog live in the URL** (search params), so a link and Android's back
  button both work. (Uruni ADR-032/046.)

## Editing surfaces

- **Editing one record is a dialog**, never an inline form. The dialog is URL-driven
  (`?edit=pocket:<id>`) so back closes it. Create uses the same form body (`mode: "create" | "edit"`)
  under its own parameter (`?new=pocket`). (Uruni ADR-032/046, Balances conventions.)
- **A dialog in the URL** (`lib/useDialogParam.ts`): opening pushes a history entry tagged as the
  dialog's. Closing goes back when that entry is the dialog's, and otherwise strips the parameter in
  place, so closing never stacks history. A link to a record that doesn't exist clears the parameter.
  (Uruni.)
- **A form that builds a big record or types an amount** (Expense capture) is a full route, not a
  dialog. No nested dialogs, no mode-switching dialogs, no unbounded list inside a dialog. (Uruni.)
- **An Expense is edited on a route**, `/expenses/:id`: the Capture form in edit mode (one shared form
  body), "← Expenses" above the title, footer [Save] alone, Expenses lit in the tab bar. Save sends
  only the fields that differ; a cleared Category, description or time goes as `null`. It ends in one
  "Saved." toast and **goes back in history** to where the person came from (the list, the
  uncategorised view, Home via the toast's Edit), or, with no in-app history (a direct link), replaces
  to `/expenses`. The fields start from the stored Expense: a stored negative shows as positive with
  the Refund box ticked, the time is pre-filled, and the date row reads in the list's day-heading
  words. An inactive Pocket or Category the Expense already holds stays in its picker as the
  selected option, worded "{name} (inactive)", while other inactive ones stay hidden (#140 R10); it is
  not sent unless changed. **Delete** on the edit route shares Save's row: fields, hairline, then
  `DetailActions` with Save as its `primary`, [Delete | Save], half width each, Save last. Delete alone
  full width directly above Save put it where a thumb reaching for Save lands (ruled by the
  maintainer, 27 Nov 2026, replacing #140 R11's "never on Save's row"; dialogs keep Save in their
  footer). The back link reads "← Needs a category" and leads there when the row was opened from that
  view (router state, `fromUncategorised` in `lib/routes.ts`), else "← Expenses". It is immediate, with no confirm:
  it replaces the route with `/expenses` and raises "Deleted Rp25.000." with an 8 s Undo that
  puts it back. A record already gone at Delete follows the gone-record rule below. (Ruled by the
  maintainer, 26 Nov 2026, #140 R11, PR 5.) A record gone at Save, or already gone when the route opens (NOT_FOUND
  on its read), follows the gone-record rule below and lands on `/expenses`; any other failed read
  keeps `ErrorState` with "Try again". (#140 R17; the "(inactive)" wording and gone on opening confirmed by the
  maintainer, 25 Nov 2026.)
- **Tapping a row opens its edit dialog** (an Expense's row opens its edit route instead, above). The row is one full-width button, at least 44px, with a
  hover tint and a focus ring; its badges (Inactive) sit inside it; its accessible name names the
  record ("Edit OVO"), and its figure when the row shows one ("Edit Rent, Rp3,000,000", "Edit Transport,
  No allocation"), then ", inactive" when it is. (Confirmed by the maintainer, 23 Nov 2026, for #130 PR 3.) No per-row pencil, trash or ⋮ menu. A row that navigates to another screen ends
  in a chevron, always `RowChevron` (`components/RowChevron.tsx`: `CaretRight`, 16px, muted); a row
  that opens a dialog does not, so the arrow keeps meaning "this goes somewhere". (Uruni
  `TransactionList`, list cards, and `components/RowChevron.tsx`; the shared element confirmed by the
  maintainer, 28 Nov 2026.)
- **The create action** is one full-width button below the list ("Add a Pocket"), the same button the
  empty state offers. No header "+" and no floating button. (Uruni Locations.)
- **An inactive Category on `/budget`** is listed only while it has a non-zero allocation in the
  current Period (#130 R9), so every figure's inputs are on screen; otherwise it is hidden, as an
  inactive Pocket is. It wears the "Inactive" `Badge`. (Confirmed by the maintainer, 23 Nov 2026,
  for #130.)
- **Record-level acts live in `DetailActions`**, not the footer: Deactivate or Reactivate, then
  Delete, in a two-column grid below a hairline and above the footer. A Deactivate or Delete that
  cannot be refused closes the dialog at once and raises the Undo toast, with no confirm (R3, P6).
  **A Delete or Deactivate the server can refuse waits for the answer with the dialog open** (a
  Category's Delete, `CATEGORY_IN_USE`; a Pocket's Delete and Deactivate, `LAST_POCKET`): on success
  it closes and raises the Undo toast; a refusal shows as a form-level `FieldError` (`role="alert"`)
  above `DetailActions`, and the dialog cannot be dismissed while the act is in flight (outside tap,
  Esc and the X are ignored only while it is pending). Reactivate is never refused and closes at
  once. A Pocket's Delete refuses the same way for `POCKET_IN_USE`.
  (Uruni #768; ruled 22 Nov. The refusable Delete: confirmed by the maintainer, 24 Nov 2026, for
  #130 PR 4; extended to Pockets and a refusable Deactivate, 24 Nov 2026, #140 R1.)
- **Footer:** holds only the dialog's decision. Create: [Cancel | Add]. Edit: [Save] alone, with no
  Cancel; the X, Esc, back and an outside tap close it. So the edit dialog reads: field, hairline,
  [Deactivate or Reactivate | Delete], footer [Save]. The Category edit dialog reads: name, Kind,
  allocation, DetailActions with [Deactivate or Reactivate | Delete], footer [Save]. (Confirmed by the maintainer, 23 Nov 2026, for #130 PR 3; Delete added, 24 Nov 2026, for #130 PR 4.) A screen with more than three buttons needs a
  reason. (Uruni `Locations.tsx`, `DetailActions.tsx`; ruled 22 Nov.)
- **A field that can still change** once the record exists (a Category's Kind, #312) is the create
  dialog's own control in the edit dialog, enabled, and saved with the dialog's other fields through the
  one Save, **which is one request** (name, Kind and the current Period's allocation land together or not
  at all, so a refusal leaves the dialog open over unchanged data), and its usual feedback: no confirmation dialog, no badge. A save that changed what other
  figures read says so in its toast, one sentence. **A field that is fixed** once the record exists is
  shown as the create dialog's own control, disabled, never as plain text or dropped. (The disabled
  rule was confirmed by the maintainer, 23 Nov 2026, for #130 PR 3, when the Kind was fixed; the
  enabled Kind and the toast sentence were confirmed by the maintainer on the phone preview, 16 Dec 2026,
  for #312.)
- **An inactive Category row** gets a muted title, as an inactive Pocket does. The "Show inactive
  (N)" count covers only the rows still hidden: an inactive Category holding a non-zero
  allocation is always listed (R9) and is not counted, and the checkbox is absent when N is 0. (Confirmed by the maintainer, 23 Nov 2026, for #130 PR 3.)
- **A record that is gone during an edit** (another member deleted it; the save answers NOT_FOUND, or
  for an allocation `VALIDATION {category_id, invalid}`) gets an error toast, a refetch of what it
  touches, and the dialog closes: with the record gone there is no form left to hold the message.
  (Confirmed by the maintainer, 23 Nov 2026, for #130 PR 3.)
- **Outside tap:** only a dialog that **records money** (an Expense, a payment: a fact that happened)
  ignores a tap outside it (`posts` on `DialogContent`); it closes by its X, Esc or its buttons. A
  dialog that sets a plan, such as a Category's allocation, is not a record of money and closes on an
  outside tap, like every other dialog, a Pocket's create and edit included. (Confirmed by the
  maintainer, 23 Nov 2026, for #130.) Uruni's reason: a money record dismissible by a stray tap is
  the wrong shape for the one thing the app must not get wrong. (Uruni ADR-046, `dialog.tsx` `posts`.)
- **Dialog chrome:** the card is inset 1rem from the screen edge, with a plain header, a muted footer
  strip and a 44px close button whose label the caller translates. On open, focus lands in the first
  field with the caret at the end and nothing selected. The dialog centres in the space the on-screen
  keyboard leaves (`lib/useKeyboardInset.ts`). Entrance: opacity and scale, 150ms ease-out; no exit
  animation (the dialog unmounts with its parameter); none under reduced motion. (Uruni `dialog.tsx`.)
- Edit-form state is initialised from the record (`useState(() => toForm(record))` plus
  `key={record.id}`), never reset in a `useEffect`. (Balances.)

## Forms

- Every form is the `Form` component, which is `noValidate`; Afloat renders its own errors.
- **Submit is disabled only while the write is in flight, or when nothing has changed.** Invalid input
  leaves it enabled: submitting shows why. Field errors appear on blur once the field has been
  edited and, all at once, on submit. A blur alone, such as the outside tap that closes a dialog,
  shows nothing. (Hybrid, ruled: Uruni's no-op rule, Balances' validation timing; "edited" confirmed
  by the maintainer, 23 Nov 2026, for #130, after the blur flashed an error as a dialog closed.)
- **Unchanged** compares trimmed text to the stored value, so a trailing space doesn't enable Save.
  The value is sent as typed; the server trims. (Uruni's no-op rule.)
- **Client checks mirror the server's**, with the server's code winning: a required field shows its
  own message ("Enter a Pocket name.") on blur once edited and on submit; typing clears a server
  error. (Balances validation timing.)
- **Pending:** the label changes ("Saving…", "Adding…") and the inputs are disabled.
- **A create keeps one client id per attempt**, in page state: closing and reopening the dialog after
  a failure resends the same UUIDv7, so a retry meets the `200` replay. Replaced only after a success
  or an `ID_TAKEN`. (#121 R5.)
  **Exemption (§ Settings > Members):** an Invitation's create has no client id, because
  the server mints it and the create is not replay-safe, so a retry is a fresh create.
- **The Ownership select** (confirmed by the maintainer on a scratch preview with two Users, 3 Dec 2026, #207). One Radix `Select`, full
  width, labelled "Ownership" ("Kepemilikan"), on Capture and the edit route directly after Category.
  Options: Joint ("Bersama") first, then each member by name, the caller marked "(you)" ("(Anda)") as
  text, never a badge. It defaults to Joint on create and shows the stored value on edit. It is
  **absent** unless `GET /users` lists more than one User or the Expense being edited is already
  `sole_owner`, so a one-person Household's Capture is unchanged; it loads beside the form and never
  blocks it. Its state starts from the stored Expense, never from the Users list. A stored owner
  missing from the list leaves the select with no selected option, and the form sends nothing about
  Ownership unless a person picks one. A refused owner (`VALIDATION {owner_user_id}`) shows under
  the field, "That person is no longer in your Household", and the Users refetch. If the refused
  owner is gone from the new list the select goes back, on Capture to Joint and on edit to the stored
  owner, and the message stays up until the next Add or Save, so the person is told before it saves;
  on edit that Save leaves Ownership untouched. When the list has
  shrunk to one User and the control has gone, the message stands in the form's footer instead. An
  owner not in the list is never resent. (One `Select` rather than Balances' two controls, a mode then an owner, for tap count;
  placement and the "(you)" marker follow the Pocket and Category selects and Settings > Members.)
- **Errors go where the user is looking.** A server code that belongs to a field shows under that
  field (one code→field map). Any other failure while a form is open shows inside the form, above the
  footer. With no form open (a failed Undo, deactivate from a toast) it is a toast. The wire's text is
  never shown; the copy comes from the code. Never a generic "Something went wrong" when a code came
  back. (Balances ADR-0058 §5, Uruni.)
- **Pickers:** every dropdown is themed; there is no native `<select>` anywhere, including the
  calendar header. The calendar header is a month-year label between ‹ › month arrows with « »
  year arrows outside them, all ghost `Button`s with 44px targets (ruled 25 Nov 2026, #140 PR 3b). A short list is the Radix
  `Select`, full width, `h-11`: the period start day (1 to 28), language, appearance, Pocket,
  Category. A long list, where scanning is slow, is `SearchSelect` with its search box: the currency
  and the time zone. The date is `DateField`, the time `TimeField`. This supersedes "long lists stay
  native". (Uruni, adapted; ruled 25 Nov 2026, #140 PR 3b.) A picker starts blank unless there is only
  one choice. The Appearance select lists System, Light, Dark, the default first. (Confirmed by the
  maintainer, 23 Nov 2026, for #124.)
- **Capture's Pocket is the one exception to "starts blank"**: it is preselected to the Pocket of the
  Household's last Expense (`default_pocket_id` on `GET /pockets`, #140 R3), else the only active
  Pocket, else blank. Capture is the screen opened most, so a remembered choice saves a tap. Uruni's
  counter-precedent, `web/src/lib/accountDefault.ts`, preselects only when there is exactly one
  account and otherwise leaves it blank; Afloat departs from it on purpose. A chosen Pocket that has
  gone inactive reads as blank, never as another Pocket the person did not pick. (Ruled 25 Nov 2026,
  #140 PR 3b.)
- **Capture's Category starts at "No Category"**, not blank: the Category is optional, and the edit
  route shows "No Category" for an Expense without one, so create and edit read alike. (Ruled by the
  maintainer, 28 Nov 2026.)
- **A popover uses the opaque card surface** (`bg-card`, `border`, `shadow-lg`): the date and time
  calendars, the `SearchSelect` list, the Radix `Select` list and the chart's touch tooltip alike. Never the glass of the bars,
  never transparent over the page. (Ruled 25 Nov 2026, #140 PR 3b.)
- **A Category's bucket field** is labelled "Kind" in en-GB ("Jenis" in id-ID), never "Type", and
  its options read Daily, then Commitment. (Confirmed by the maintainer, 23 Nov 2026, for #130.)
- **A name's length counts code points**, as the server does, not UTF-16 units: a name field has no
  `maxLength` attribute, its input is clamped with `lib/codePoints.ts` (`clampName`, 60), so an emoji
  name is not cut at 30. (Confirmed by the maintainer, 23 Nov 2026, for #130 PR 3.)
- **Money input** groups digits live, in the app locale, as the user types, and keeps the caret after
  the same digit when separators come and go (Uruni `AmountInput`, #749). A typed `.` or `,` is the
  decimal point; paste goes through a strict locale parser; the value on the wire is a canonical
  decimal string, never a float (Balances `NumericInput`, ADR-0056). `inputmode="decimal"`, or
  `numeric` for a zero-decimal currency.
  In a zero-decimal currency a typed `.` or `,` is dropped and the digits after it kept, so
  `1.250.000` typed with dots as group separators is Rp1,250,000. A dropped point, or a refused paste
  that has one, shows a muted `role="status"` line under the field, "Rp has no decimals.", tied to
  the field's description and gone at the next keystroke. The value saved does not change. (#234;
  confirmed by the maintainer on the phone, 15 Dec 2026.)
- **Settings save by control kind.** (Balances ADR-0058 §7.)
  - **A choice** (select, switch, appearance) saves on change. The new value shows at once
    (optimistic). Success is a "Saved." toast. A failure rolls the value back and raises an error
    toast, since no form is open. A language change applies before its toast, so the toast reads
    in the language just chosen.
  - **A typed value** is its own small form: the input with its Save beside it, enabled when
    changed. Enter saves and Esc reverts. Inputs are disabled while pending. A failure is inline on
    that field, and typing clears it. The settings name fields have no client-side blank check: the
    server's `VALIDATION` already shows inline.
  - **Email and password changes** are typed forms with an explicit submit. Each success is a toast
    in its own words ("Saved. Sign in with {{email}} from now on."), not a bare "Saved.".
  - **An optional setting** says so in its label ("Your name (optional)", "Expected monthly income
    (optional)"); its hint does not repeat it. (Confirmed by the maintainer, 24 Nov 2026, for #130
    PR 5.)
- **A save that makes something newly true says so in its own toast**, plainly, and proceeds:
  "Saved. Your Monthly Budget is now more than your expected monthly income." Only on the save that
  crosses; a save while it is already true gets "Saved.". No persistent line, nothing stored (PRD S6,
  #130 R17; confirmed by the maintainer, 24 Nov 2026).

## Feedback

- **Every write the user starts ends in exactly one toast.** Create: "Added OVO.". Edit: "Saved."
  **Every reversible act's toast names the object and carries Undo, both directions alike**:
  "Deactivated OVO." and "Reactivated OVO." each get the 8 s Undo, even though the reverse is one tap
  away in the dialog. Consistency wins over "it's cheap to redo". Failure with no form open: an error
  toast with the code's copy. (Balances ADR-0058 §4; Uruni "the one way to say saved"; ruled 22 Nov.)
- **Capture's toast** is one 8 s toast naming the object by its amount: "Added Rp25.000." A refund
  reads with its sign ("Added -Rp450.000."). It carries an **Edit** action that opens the Expense
  just saved on its edit route, and **no Undo**: the Undo of a create would be a delete into the
  Recycle Bin, so a slip is mended from the Expense itself. It is the action-toast kind (8 s, pauses
  on hover, countdown bar), raised by `toastWithAction` in `lib/undoToast.ts`, and its Edit works
  after Capture has unmounted. Capture then returns to Home. (#140 R16; ruled 25 Nov 2026, #140
  PR 3b; Edit added, confirmed by the maintainer, 25 Nov 2026, for #140 PR 4.)
- **Bottom toasts clear the tab bar**: the `Toaster` offsets them above the bar, its raised Capture
  square and `env(safe-area-inset-bottom)`, so a toast never covers a tab. (#140 PR 3b.)
- **A one-time notice is a `NoticeCard` in the page flow**, carried by router state and never
  stored: it is gone once dismissed or once the person leaves the page, and a refresh does not bring
  it back. (Ruled 24 Nov 2026, #140 R2.)
- **An error toast** is the card surface with attention-coloured text and border, never a solid
  red fill.
- **A tap on a toast hides it**, as Uruni's do (`web/src/components/toast/`: "the whole toast is the
  dismiss button"). sonner has no tap-to-dismiss, and a tap there only focuses the toast, which
  pauses it. So every toast carries an id (`lib/tapToDismiss.ts`), and the Toaster dismisses the
  one tapped. A tap on a button inside it (Undo) is the button's. **Toasts are raised only through
  the helpers** `toastPlain`, `toastSaved` and `toastError` (`lib/plainToast.ts`) and
  `toastUndoable` and `toastWithAction` (`lib/undoToast.ts`), never by importing sonner; a test enforces it
  (`lib/toastsThroughHelpers.test.ts`). Afloat keeps sonner (#121 R9) where Uruni hand-builds its
  provider. (Ruled 22 Nov.)
- **Durations:** 4 s plain, 8 s with an action; an action toast pauses on hover and shows the
  countdown bar. One `<Toaster>`, bottom-centre (a phone's thumb zone), mounted at the root so a
  toast survives navigation.
- Raise toasts from `mutateAsync().then(...)` or the hook's own `onSuccess`, **never** from
  `mutate`'s per-call `onSuccess`: TanStack drops per-call callbacks once the component unmounts.
- **Offline / update banners** share one slot. Offline says so honestly and is never shown as "no
  results". An update banner offers Reload and never reloads by itself. (Uruni, Balances.)
- **A write has a time limit, and a read has none** (as Uruni's web client; #435; ruled 28 Dec 2026,
  the texts and the 120 s list 30 Dec 2026). It is set in one place, `request` in `api/client.ts`:
  - **20 s** for a write.
  - **120 s** for Take a Backup now, every upload and inspect, a Restore and its undo, a download,
    the off-site connection test, and the saves that may first list a slow bucket or wait behind one
    that does (the Backup passphrase's set, change and clear; off-site save and remove).
  - **15 minutes** for Send a Backup now, longer than the server allows itself.
  - A download's limit is on the wait for the answer: a file still arriving is never cut off.
- **A lost answer is never called a failure** (the limit passed, the connection dropped, or an
  answer that is not Afloat's own error). Giving up does not stop the server. What the person reads
  (#425; the texts are in the locale files):
  - The Backup passphrase, off-site save and remove, and the mail settings: "so this change may or
    may not have gone through. Check before you try again." (`errors.TIMEOUT`).
  - Send a Backup now: the mail may or may not have been sent; check the inbox
    (`mail.send.unknown`).
  - Take a Backup now, **at its limit only**: the Backup may or may not have been taken; it's safe
    to try again (`backups.takeUnknown`). A dropped connection keeps the `NETWORK` copy.
  - Restore and Undo last Restore: their own texts (§ Settings > Backups).
  - **Every other write, at its limit:** `errors.TIMEOUT`. A dropped connection keeps the message it
    has. Sign-in, a look-up, an inspect, a download and the connection test change nothing, so they
    keep the `NETWORK` copy at their limit too.
- **After a lost answer the screen reads again what the write could have changed**, so "check" needs
  no reload (`meta.changes` on the mutation). Where the answer is shown in a dialog that goes with
  its record (a delete, a Put back), the read waits for the dialog to close
  (`lib/useRereadWhenClosed.ts`). While Afloat can't be reached the reads are only marked stale, so
  no error state replaces the form that is saying so.

## States

- **First paint** is a static splash in `index.html`, inside `#root` so React's mount replaces it:
  the app icon (`/icon.svg`, 88px) centred on the `--background` colour, light `#f0f3f5`, dark
  `#0c1820`, following the OS scheme and overridden by `data-appearance` as `theme.css` is. No
  spinner, no text. The manifest's `background_color` is the dark `--background` too. A change to
  `--background` updates both. (Confirmed by the maintainer on the phone, 15 Dec 2026. The icon
  itself is provisional, revisited before v1.0.0.)
- **Loading:** a small inline spinner plus text, `role="status"`. No skeletons. (Uruni `Loading.tsx`.)
  `components/states.tsx` holds `Loading` and `ErrorState`. The spinner is Phosphor `CircleNotch`
  (`regular`, an indicator) and the alert glyph `WarningCircle` (default duotone), both `aria-hidden`.
- **Empty:** a plain sentence naming what will appear here, plus the create action. A separate string
  when a filter hides everything ("No active Pockets. 3 inactive hidden…"). (Uruni, Balances.)
- **Load failure:** an alert in the attention colour with an icon, `role="alert"`, and a full-width
  Retry button in the primary (default) variant. (Uruni `ErrorState`.)
  On Home, a failed **refresh** keeps the figures already shown, with no alert: `ErrorState` is
  only for a Home with nothing to show yet, and the next focus or write refetches. (Confirmed by
  the maintainer, 27 Nov 2026, for #155 PR 5. Other screens still swap to `ErrorState`.)

## Icons

- **Phosphor** (`@phosphor-icons/react`), **duotone app-wide**, set once by an `IconContext.Provider`
  in `main.tsx` (weight `duotone`, size 24), as Uruni does. A page or component never sets a weight
  of its own except in the three cases below. Icons are `aria-hidden` unless they are the only label.
- **Icons only, no authored SVG.** Every icon is a Phosphor icon; no inline `<svg>` is written for
  an icon, and none is left in `frontend/src` (the 25 Nov 2026 rule, #140 PR 3b, which moved the last
  hand-drawn ones). The rule is about icons: **a data graphic is not an icon**, and the chart's SVG is
  drawn by Recharts, with no `<svg` authored for it (§ Home's figures, the chart card). (Recorded as
  icons-only, 27 Nov 2026, #155 PR 8, R17.)
- **A glyph on a filled background** is `bold`, so it holds against the fill: the Capture plus on its
  primary square.
- **A glyph that is itself a control** is `regular`, never duotone: the close ✕ (dialog, notice, the
  time clear) and the select chevrons (`X`, `CaretDown`).
- **The section mark** is `fill`: `SectionTitle`'s `CompassRose`, which at 16px blurs in duotone
  (ruled 18 Dec 2026).
  (Uruni `web/src/main.tsx`; ruled 25 Nov 2026, #140 PR 3b.)

## Colour and type

- **Errors and warnings use `--attention`, never red.** `--destructive` is reserved for a Delete
  (the `destructive` Button tone and DetailActions' last act); provisional, like `--attention`:
  light `#b4453c`, dark `#ec8b80`, until the brand session. Nothing is coloured good/bad red/green (PRD §9). The attention colour itself is the brand
  session's; until then `--attention` (`styles/theme.css`) holds a provisional terracotta, AA for text
  on the background, card and muted surfaces in both light and dark appearance. (Uruni.)
- **A negative Unallocated** (allocations above the Daily Pool) is information, not a fault: the
  figure stays neutral and a `MutedText` line under the figures says so ("Your Category allocations
  add up to more than your Daily Pool. That's fine; it's just information."). No attention colour.
  (#130 C15; confirmed by the maintainer, 23 Nov 2026.)
- **Raw Tailwind palette classes** (`text-red-500`, `bg-green-…`, `bg-white`, `bg-[#…]`) are banned in
  components; use the theme tokens. A test enforces it (`components/noRawColours.test.ts`). (Balances.)
- **Light and dark** both real (PRD §9), via the tokens in `theme.css`; the appearance picker is #124.
  The light page is `#f0f3f5` and its borders and input edges `#d0dde5`, the Shallows blue tint kept
  so a card still reads against the page. (Ruled 25 Nov 2026, #140 PR 3b.)
- **The dialog overlay** is `--scrim` (10% black) plus `backdrop-blur-xs` where supported, the same
  in light and dark. (Uruni `dialog.tsx`, Balances `dialog.tsx`: identical.)
- **Weight marks the figure, not the name:** a row's title is regular weight; its amount is
  `tabular-nums`, medium. Money is always `tabular-nums`. (Uruni.)
- **Motion** 150–250ms ease-out, and none under `prefers-reduced-motion`. (Uruni.)
- Body text is 16px. Labels, hints, errors and links are 14px, and the badge 12px (§ Typography and
  spacing); no running text is smaller than 14px.

## Copy

- **Sentence case everywhere**: titles, buttons, labels, nav. In **en-GB**, domain nouns from
  `CONTEXT.md` keep their capital when they mean the modelled thing (Pocket, Household, Expense). In
  **id-ID**, domain nouns are lowercase mid-sentence ("kantong", "periode anggaran", "rumah
  tangga") and capitalised only where the sentence or label starts. (Uruni copy: "amplop",
  "kategori"; ruled 22 Nov.)
- Plain, warm, specific; written for a household, not an engineer. A failure is described as what
  happened and what to do, never as an "error". (Uruni, Balances.)
- **Name the object** in confirms and in create and reversible-act toasts ("Added OVO.",
  "Deactivated OVO."). An edit's toast is just "Saved." (§ Feedback). Per-row accessible labels name
  it too, with any badge the row shows ("Edit OVO", "Edit OVO, inactive").
- Punctuation: "…" (one character) for pending; sentences end with a full stop, buttons and titles
  don't; **no em dash** in copy (a test enforces it). (Uruni, Balances.)
- **Plurals** use i18next `_one` / `_other` keys; `id-ID` needs only `_other`.
- Every string exists in `en-GB` and `id-ID` with the same keys; error copy is keyed by the backend
  code. A code may have a second wording where the first would be untrue: `BACKUP_WRITE_FAILED` says
  that the Backup couldn't be written, and in a Restore's preview, where no Backup is being made, that
  it couldn't be opened (`inspectErrorMessage`; confirmed by the maintainer, 28 Dec 2026, #418). The
  brand name "Afloat" is never translated.
- **Indonesian terms** come from the id-ID column of `CONTEXT.md`'s glossary. A term not there yet:
  add it in the same PR and list it in the report; never decide a translation only inside the JSON.

## Money and dates

- Money is formatted at the display edge only, by one formatter (`lib/money.ts`), hand-built rather
  than `Intl` currency style (browsers disagree). A bad input renders as given, never `NaN`. (Uruni,
  Balances.)
- **Amounts are compared on their wire strings, exactly** (`compareMoney` in `lib/money.ts`, BigInt
  over the digits), never as floats and never after display rounding: a Monthly Budget a fraction of
  a rupiah above the income counts as above it. (Confirmed by the maintainer, 24 Nov 2026, for #130
  PR 5.)
- Digit separators follow the **app locale**, not the currency (en-GB `1,234.50`, id-ID `1.234,50`).
  IDR is `Rp` with no space and no decimals (`Rp9.000.000`); any other currency is its ISO code, a
  no-break space and its own decimals (2, or 3 for BHD/KWD and the like, 0 for JPY and the like).
  Rounding is half-up, except the allowance figures below; a negative reads `-Rp500`. (Confirmed by
  the maintainer, 23 Nov 2026, for #130.)
- **The allowance figures round toward minus infinity** (confirmed by the maintainer on the phone
  preview, 27 Nov 2026, for #155 PR 5, R11): the hero, Today's allowance and the Baseline go through
  `formatAllowance` (`lib/money.ts`), which cuts at the currency's own minor unit (whole rupiah for IDR) on the digits,
  never a float: `203448.2758` reads `Rp203.448`, `-0.5` reads `-Rp1`, `0.9999` reads `Rp0`, and a
  zero never prints a sign (`-Rp0`). A negative grows away from zero, so no allowance ever reads as
  more than the Household can spend. **Every other figure stays half-up** (`formatMoney`), the
  Remaining Daily Pool included. There is no larger display unit: the Rp1.000 floor is dropped. The
  server floors at 4dp already (#73 R1) and applies no display unit; the client derives nothing
  (PRD N5a).
- A date range says a shared year once: "1 November to 30 November 2026", id-ID "sampai"; across a
  year end both years show. (Confirmed by the maintainer, 23 Nov 2026, for #130.)
- Dates are formatted by one module (`lib/dates.ts`), long style, the month never abbreviated
  ("3 September 2026"), except in the Period selector (ruled 2 Dec 2026).
- **Never `new Date("YYYY-MM-DD")`** (it parses as UTC and shifts the day), and **never the device
  clock for a business date**: Today and the Period Day come from the server (`CLAUDE.md` rule 5). A
  test enforces it. (Uruni.)

## Accessibility and touch

- **44px minimum tap target**, built into the primitives (`Button`, `Input`, icon sizes), not
  remembered per screen: `Button` (default and `sm`) and `Input` are `h-11` app-wide. A control drawn
  smaller than 44px (`TextLink`) gets its target from the `touch-target` utility (`styles/index.css`),
  an invisible 44px box centred on it, so its look and the layout don't change. (Uruni `index.css`
  `touch-target`, Balances; ruled 22 Nov.) **A list row's minimum is the row's, not a line's**: a
  single-line row is 44px (`min-h-11`); a row with a `ShareBar` is its text line, the 8px gap, the bar
  and 11px padding above and below (`py-[11px]`, 58px with List row text), with no 44px minimum on the
  line inside it (ruled by the maintainer on the phone preview, 18 Dec 2026: 52px read too dense).
- **Text contrast is AA (4.5:1) on every surface it sits on**, the muted badge included: the light
  `--muted-foreground` is `#566a78` (4.89:1 on `--muted`), a step darker than the Shallows study's
  `#5e7280`. (Ruled 22 Nov.)
- Colour is never the only signal; decorative icons are `aria-hidden`.
- **A data graphic is one `role="img"` with a name and a visually hidden table of the same data**
  (the table beside the image, not inside it); a library's keyboard layer is off beneath it. (The
  chart card, #155 PR 8, confirmed with it.)
- Radix owns focus trap and restore; a dialog's close button has a label; the dialog sits above the
  on-screen keyboard.
- Live regions are mounted before they are needed.
- A checkbox is 20px inside a label at least 44px tall; "Show inactive …" is a checkbox, never a
  switch. (Balances `ShowInactiveToggle`.)
- Focus order follows visual order.

## Testing

- Vitest + Testing Library + user-event + MSW, colocated `*.test.tsx`. Query by role and accessible
  name, using the locale strings, not literals.
- Toasts: `test/sonnerMock.ts`, asserting one toast per write, its duration and its action; fake
  timers where real sonner runs.
- **Meta-tests** guard the rules above: no em dash and no `...` in copy, and no catalogue key that
  nothing reads (`locales/locales.test.ts`); every `ErrorCode` in `contract/openapi.yaml` has copy in
  both locales (same file); no device clock and no `new Date("YYYY-MM-DD")` in src, with `lib/uuid.ts`
  allowed (`lib/noDeviceClock.test.ts`); no raw palette colour (`components/noRawColours.test.ts`); no type, colour, radius, padding or
  border utility in a page (`components/pagesCarryLayoutOnly.test.ts`).
- Later, with Playwright: one journey per screen and an axe scan (WCAG 2.1 A/AA, failing on serious
  and critical).
