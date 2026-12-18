import { useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { heroSize } from "@/lib/heroSize";
import { cn } from "@/lib/utils";

export type DialState = "afloat" | "drifting" | "taking_on_water";

/** The ring round the disc: the Budget Period as a bezel, one tick a day on a
 * fixed 32-slot ring, the slots past the Period's last day hatched. The
 * thin outer arc is the Period gone by (the today marker at its end), the thick
 * inner arc is how much of the Daily Pool is spent, and the part past all of it
 * laps the ring again in --attention, as a ShareBar does past 100%. A past
 * Period has no Today: `today` is null, the Period gone by is the whole ring
 * and there is no marker (#172). */
export type DialRing = {
  days: number;
  /** The days left and their label, together, and how much of Today's slot has
   * gone by (0 to 0.99, the server's); null for a past Period. */
  today: { daysRemaining: number; label: string; elapsed: number } | null;
  /** spent ÷ pool, for drawing only; null when there is no pool to read against */
  spent: number | null;
  spentLabel: string | null;
};

// The sea holds the bottom quarter of the disc whatever the State, so the top
// three quarters are the figure's. The State moves the boat, in three fixed steps,
// never a slider: a step is the State's and no figure's, so the picture cannot
// become a gauge (D9). `waterline` is where the sea meets the boat, in the
// boat's own units (its deck at -8, its cabin roof at -24): under the deck when
// Afloat, nearly over it when Drifting, and only the cabin and mast above it
// when Taking on water. `chop` is the wave height.
const SEA: Record<DialState, { chop: number; waterline: number }> = {
  afloat: { chop: 2, waterline: 0 },
  drifting: { chop: 3.5, waterline: -6 },
  taking_on_water: { chop: 5, waterline: -11 },
};

// Geometry in a 300-unit square.
const C = 150;
const DISC = 108;
const TICKS_OUT = 138;
const TIME_R = 130;
const SPENT_R = 119;
// The ring is 32 day slots, whatever the Period's length, so it always splits
// into quarters and eighths; a Period of 28 to 31 days leaves 1 to 4 slots
// before the top, hatched as not in use (#186). Every fourth slot is long.
const SLOTS = 32;
// The sea's surface at rest: the bottom quarter of the disc (ruled 29 Nov 2026,
// lowered from the bottom third, the words lowered with it).
const SEA_TOP = C + DISC - (2 * DISC) / 4;

const rad = (deg: number) => (deg * Math.PI) / 180;
const at = (r: number, deg: number) =>
  `${C + r * Math.cos(rad(deg))},${C + r * Math.sin(rad(deg))}`;
// A share of the ring as an angle, clockwise from the top.
const angleOf = (share: number) => -90 + 360 * share;

// How long the sea takes to settle as Home opens, then it is still, so nothing
// moves behind the figure while it is read.
const SETTLE_MS = 3200;
// How long the ring's arrow and gauge take to grow from zero as Home opens,
// inside the sea's settling, eased out (ruled 1 Dec 2026).
const GROW_MS = 1600;

// A swell is two sines of different lengths; each layer's pair runs at its own
// speeds, so the surface changes shape as it moves instead of sliding whole.
// `run` is how far each sine travels, in wavelengths, while the sea settles.
const SWELLS = {
  front: { lengths: [48, 29], weights: [1, 0.35], run: [1.1, 1.8] },
  back: { lengths: [62, 37], weights: [0.8, 0.3], run: [-0.8, -1.3] },
} as const;

// The surface at `p` (0 as Home opens, 1 settled): it arrives a little high
// and rough, bobs down to its level and calms; the waves slow to a stop.
type Swell = (typeof SWELLS)[keyof typeof SWELLS];

function heightAt(swell: Swell, y: number, chop: number, p: number, x: number): number {
  const left = 1 - (1 - p) ** 3;
  const amp = chop * (1 + 0.8 * (1 - left));
  const lift = -5 * Math.exp(-3.5 * p) * Math.cos(2.5 * Math.PI * p);
  let h = 0;
  for (let i = 0; i < 2; i++) {
    const phase = 2 * Math.PI * (x / swell.lengths[i]! - swell.run[i]! * (1 - left));
    h += swell.weights[i]! * Math.sin(phase);
  }
  return y + lift + amp * h;
}

function surface(swell: Swell, y: number, chop: number, p: number): string {
  let d = "";
  for (let x = 38; x <= 262; x += 2) {
    d += `${d ? " L" : "M"}${x} ${heightAt(swell, y, chop, p, x).toFixed(2)}`;
  }
  return d;
}

// The boat rides the front swell at the disc's centre: it sits at the
// surface's height there, its waterline on it, and leans with the surface's
// slope, eased so it rocks rather than tips.
const BOAT_SCALE = 1.25;

function boatAt(y: number, chop: number, waterline: number, p: number): string {
  const h = heightAt(SWELLS.front, y, chop, p, C);
  const slope =
    (heightAt(SWELLS.front, y, chop, p, C + 12) - heightAt(SWELLS.front, y, chop, p, C - 12)) / 24;
  const lean = ((Math.atan(slope) * 180) / Math.PI) * 0.35;
  const w = waterline * BOAT_SCALE;
  return `translate(${C} ${(h - w).toFixed(2)}) rotate(${lean.toFixed(2)} 0 ${w.toFixed(2)}) scale(${BOAT_SCALE})`;
}

/** A small motor boat side on, bow to the right, its waterline at y = 0 when
 * light: the hull in --marker, the cabin and mast in --foreground, the windows
 * the sky. Drawing only. */
function Boat() {
  return (
    <>
      <line x1={-3} y1={-24} x2={-3} y2={-30} stroke="var(--foreground)" strokeWidth={1.6} />
      <path d="M-3 -30 L5.5 -27.75 L-3 -25.5 Z" fill="var(--marker)" />
      <path d="M-16 -8 L-16 -21 Q-16 -24 -13 -24 L5 -24 L12 -8 Z" fill="var(--foreground)" />
      <path
        d="M-12 -20 L-6 -20 L-6 -14 L-12 -14 Z M-3 -20 L4 -20 L6.5 -14 L-3 -14 Z"
        fill="var(--sky)"
      />
      <path d="M-36 -9 L40 -11 L31 7 Q2 13 -29 9 Z" fill="var(--marker)" />
      <path
        d="M-35 -4 L38 -6"
        stroke="var(--sky)"
        strokeOpacity={0.6}
        strokeWidth={1.2}
        fill="none"
      />
    </>
  );
}

const filled = (line: string) => `${line} L262 300 L38 300 Z`;

function stillWanted(): boolean {
  return (
    typeof window.matchMedia !== "function" ||
    window.matchMedia("(prefers-reduced-motion: reduce)").matches
  );
}

/** 0 to 1 over GROW_MS from mount, eased out, re-rendering each frame; 1 at
 * once under reduced motion. */
function useGrowth(): number {
  const [p, setP] = useState(() => (stillWanted() ? 1 : 0));
  useLayoutEffect(() => {
    if (stillWanted()) return;
    let frame = 0;
    const start = performance.now();
    const tick = (now: number) => {
      const t = Math.min(Math.max((now - start) / GROW_MS, 0), 1);
      setP(1 - (1 - t) ** 3);
      if (t < 1) frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(frame);
  }, []);
  return p;
}

/** The sea in the disc: a back swell, the front water and its crest. Drawn
 * settled; as it mounts it plays the settling once, frame by frame, unless
 * reduced motion is asked for. Drawing only. */
function Sea({ y, chop, waterline }: { y: number; chop: number; waterline: number }) {
  const boat = useRef<SVGGElement>(null);
  const back = useRef<SVGPathElement>(null);
  const front = useRef<SVGPathElement>(null);
  const crest = useRef<SVGPathElement>(null);

  useLayoutEffect(() => {
    if (stillWanted()) return;
    const draw = (p: number) => {
      const b = surface(SWELLS.back, y - chop * 0.7, chop * 0.8, p);
      const f = surface(SWELLS.front, y, chop, p);
      back.current?.setAttribute("d", filled(b));
      front.current?.setAttribute("d", filled(f));
      crest.current?.setAttribute("d", f);
      boat.current?.setAttribute("transform", boatAt(y, chop, waterline, p));
    };
    let frame = 0;
    const start = performance.now();
    const tick = (now: number) => {
      const p = Math.min(Math.max((now - start) / SETTLE_MS, 0), 1);
      draw(p);
      if (p < 1) frame = requestAnimationFrame(tick);
    };
    draw(0);
    frame = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(frame);
  }, [y, chop, waterline]);

  const b = surface(SWELLS.back, y - chop * 0.7, chop * 0.8, 1);
  const f = surface(SWELLS.front, y, chop, 1);
  return (
    <>
      <path ref={back} d={filled(b)} fill="var(--sea-back)" fillOpacity={0.55} />
      <g ref={boat} transform={boatAt(y, chop, waterline, 1)}>
        <Boat />
      </g>
      <path ref={front} d={filled(f)} fill="var(--sea)" />
      <path
        ref={crest}
        d={f}
        fill="none"
        stroke="var(--sea-crest)"
        strokeOpacity={0.7}
        strokeWidth={1.5}
      />
    </>
  );
}

/** An annular sector from `from` (a share of the ring) round to the top. */
function band(from: number, rOut: number, rIn: number) {
  const a = angleOf(from);
  const b = angleOf(1);
  const large = 1 - from > 0.5 ? 1 : 0;
  return [
    `M${at(rOut, a)}`,
    `A${rOut} ${rOut} 0 ${large} 1 ${at(rOut, b)}`,
    `L${at(rIn, b)}`,
    `A${rIn} ${rIn} 0 ${large} 0 ${at(rIn, a)}`,
    "Z",
  ].join(" ");
}

/** The slots past the Period's last day, up to the top: hatched in --marker
 * from the tick ring in to the spent track's inner edge, so the ring reads as
 * not in use there rather than as a gap (#186). */
function Unused({ from, uid }: { from: number; uid: string }) {
  if (from >= 1) return null;
  return (
    <>
      <pattern
        id={`${uid}-unused`}
        patternUnits="userSpaceOnUse"
        width={4}
        height={4}
        patternTransform="rotate(45)"
      >
        <line x1={0} y1={0} x2={0} y2={4} stroke="var(--marker)" strokeWidth={1.2} />
      </pattern>
      <path
        data-testid="dial-unused"
        d={band(from, TICKS_OUT, SPENT_R - 4)}
        fill={`url(#${uid}-unused)`}
        fillOpacity={0.8}
      />
    </>
  );
}

function Arc({
  r,
  share,
  width,
  colour,
  cap = "round",
  from = 0,
  opacity,
  testId,
}: {
  r: number;
  share: number;
  width: number;
  colour: string;
  cap?: "round" | "butt";
  /** where the arc starts, as a share of the ring from the top */
  from?: number;
  opacity?: number;
  testId?: string;
}) {
  if (share <= 0) return null;
  const length = 2 * Math.PI * r;
  return (
    <circle
      data-testid={testId}
      cx={C}
      cy={C}
      r={r}
      fill="none"
      stroke={colour}
      strokeWidth={width}
      strokeLinecap={cap}
      strokeOpacity={opacity}
      strokeDasharray={`${length * Math.min(share, 1)} ${length}`}
      transform={`rotate(${angleOf(from)} ${C} ${C})`}
    />
  );
}

/** A label curved along the outside of the ring, starting just clear of
 * `deg` and running away from it on `side`. Upright in both halves: over the
 * top it runs clockwise, under the bottom anticlockwise. */
function RingLabel({
  id,
  deg,
  side,
  colour,
  children,
}: {
  id: string;
  deg: number;
  side: "cw" | "ccw";
  colour: string;
  children: string;
}) {
  const bottom = Math.sin(rad(deg)) > 0.15;
  const r = bottom ? 152 : 143;
  const sweep = bottom ? 0 : 1;
  const from = at(r, deg + 180);
  const through = at(r, deg);
  // The path runs from the opposite side through `deg` and round again, so
  // `deg` sits at half its length, and the text can run either way from it.
  const d = `M${from} A${r} ${r} 0 1 ${sweep} ${through} A${r} ${r} 0 1 ${sweep} ${from}`;
  const ahead = (side === "cw") === (sweep === 1);
  const half = Math.PI * r;
  return (
    <>
      <path id={id} d={d} fill="none" />
      <text fontSize={11.5} fontWeight={600} fill={colour} letterSpacing={0.3}>
        <textPath
          href={`#${id}`}
          startOffset={half + (ahead ? 7 : -7)}
          textAnchor={ahead ? "start" : "end"}
        >
          {children}
        </textPath>
      </text>
    </>
  );
}

/** The ring's arcs, its today arrow and their labels. The arcs and the arrow
 * grow from zero as the dial mounts (useGrowth), the Period gone by and the
 * share spent sweeping out together; the labels stand where the ends will be
 * from the first frame, so none hops sides or radius mid-sweep. */
function Ring({ ring, uid }: { ring: DialRing; uid: string }) {
  const grown = useGrowth();
  // The Period's share of the ring: every arc and end below is scaled to it,
  // so the whole Period and the whole Daily Pool both end where the last day does.
  const span = ring.days / SLOTS;
  const finalElapsed = ring.today === null ? 1 : (ring.days - ring.today.daysRemaining) / ring.days;
  const elapsed = finalElapsed * grown;
  const spent = ring.spent === null ? null : ring.spent * grown;
  // Where the spent arc ends, unwrapped (0 to 2), so the two labels can be
  // told apart even when one has lapped the ring.
  const spentEnd = ring.spent === null ? null : Math.min(Math.max(ring.spent, 0), 2);
  const todayFirst = spentEnd === null || finalElapsed <= spentEnd;

  return (
    <>
      <Arc r={TIME_R} share={elapsed * span} width={2} colour="var(--muted-foreground)" />
      {ring.today !== null && (
        <Arc
          r={TIME_R}
          from={elapsed * span}
          share={(ring.today.elapsed / SLOTS) * grown}
          width={2}
          colour="var(--muted-foreground)"
          opacity={0.4}
          cap="butt"
          testId="dial-today-elapsed"
        />
      )}
      {spent !== null && (
        <>
          <Arc
            r={SPENT_R}
            share={Math.min(spent, 1) * span}
            width={8}
            colour="var(--primary)"
            cap="butt"
          />
          <Arc
            r={SPENT_R}
            share={Math.min(spent - 1, 1) * span}
            width={8}
            colour="var(--attention)"
            cap="butt"
          />
        </>
      )}
      {ring.today !== null && (
        <>
          <polygon
            points={[
              at(TIME_R + 2, angleOf(elapsed * span)),
              at(TICKS_OUT + 3, angleOf(elapsed * span) - 2.9),
              at(TICKS_OUT + 3, angleOf(elapsed * span) + 2.9),
            ].join(" ")}
            fill="var(--marker)"
          />
          <RingLabel
            id={`${uid}-today`}
            deg={angleOf(finalElapsed * span)}
            side={todayFirst ? "ccw" : "cw"}
            colour="var(--marker)"
          >
            {ring.today.label}
          </RingLabel>
        </>
      )}
      {spentEnd !== null && ring.spentLabel !== null && (
        <RingLabel
          id={`${uid}-spent`}
          deg={angleOf(spentEnd * span)}
          side={todayFirst ? "cw" : "ccw"}
          colour={spentEnd > 1 ? "var(--attention)" : "var(--primary)"}
        >
          {ring.spentLabel}
        </RingLabel>
      )}
    </>
  );
}

/** A face after the dial. `extra` is what sits at the foot of the faces, above
 * the dots, while this face shows (the "Include Commitments" checkbox, under both
 * chart faces; #306), in room the face leaves for it so the card never grows. */
export type HeroFace = { label: string; content: ReactNode; extra?: ReactNode };

/** Home's hero: one card holding a dial and the figures that support it. The
 * disc's top three quarters carry the label, the figure in the display role and
 * what it is out of; its bottom quarter is the sea, with a boat riding it that
 * sits higher or lower by the State, in three steps. The State's name is for
 * screen readers; the eye reads the boat. The ring is the Period (DialRing).
 * The figures and the chart are further faces, swiped to (Faces, below).
 * Nothing drawn reaches the words: the boat's mast stays under the "of" line.
 * Ruled 28 Nov 2026, replacing the card with a disclosure. A labelled figure,
 * not a live region: a refetch announces nothing. `className` is for layout
 * only. */
export function HeroDial({
  label,
  figure,
  of,
  state,
  stateLabel,
  ring,
  dialLabel,
  faces = [],
  className,
}: {
  label: string;
  figure: string;
  of?: string;
  state?: DialState;
  stateLabel?: string;
  ring?: DialRing;
  // The dial's name as a face, for its dot and its group.
  dialLabel: string;
  // The faces swiped to after the dial, each named for its dot and its group.
  faces?: HeroFace[];
  className?: string;
}) {
  const labelId = useId();
  const uid = useId().replace(/[^a-zA-Z0-9]/g, "");
  const sea = state ? SEA[state] : undefined;

  const dial = (
    <div className="@container relative mx-auto aspect-square w-full max-w-[304px]">
      <svg viewBox="0 0 300 300" aria-hidden="true" className="absolute inset-0 overflow-visible">
        {ring &&
          Array.from({ length: ring.days }, (_, day) => {
            const deg = angleOf(day / SLOTS);
            const major = day % 4 === 0;
            return (
              <line
                key={day}
                x1={C + TICKS_OUT * Math.cos(rad(deg))}
                y1={C + TICKS_OUT * Math.sin(rad(deg))}
                x2={C + (TICKS_OUT - (major ? 7 : 4)) * Math.cos(rad(deg))}
                y2={C + (TICKS_OUT - (major ? 7 : 4)) * Math.sin(rad(deg))}
                stroke="var(--muted-foreground)"
                strokeOpacity={major ? 1 : 0.4}
                strokeWidth={major ? 1.6 : 1}
              />
            );
          })}
        {ring ? (
          <>
            <Unused from={ring.days / SLOTS} uid={uid} />
            <Arc
              r={SPENT_R}
              share={ring.days / SLOTS}
              width={8}
              colour="var(--border)"
              cap="butt"
            />
          </>
        ) : (
          <circle cx={C} cy={C} r={SPENT_R} fill="none" stroke="var(--border)" strokeWidth={8} />
        )}
        {ring && <Ring ring={ring} uid={uid} />}
        <clipPath id={`${uid}-disc`}>
          <circle cx={C} cy={C} r={DISC} />
        </clipPath>
        <g clipPath={`url(#${uid}-disc)`}>
          <rect width={300} height={300} fill="var(--sky)" />
          {sea && <Sea y={SEA_TOP} chop={sea.chop} waterline={sea.waterline} />}
        </g>
        <circle cx={C} cy={C} r={DISC} fill="none" stroke="var(--border)" strokeWidth={1.5} />
      </svg>
      <p
        id={labelId}
        className="absolute inset-x-0 top-[27%] text-center text-[4.3cqw] font-medium"
      >
        {label}
      </p>
      <p
        className={cn(
          "absolute inset-x-[15%] top-[33%] overflow-hidden text-center leading-tight font-bold whitespace-nowrap tabular-nums",
          heroSize(figure),
        )}
      >
        {figure}
      </p>
      {of !== undefined && (
        <p className="absolute inset-x-0 top-[46%] text-center text-[4.3cqw] text-muted-foreground tabular-nums">
          {of}
        </p>
      )}
      {stateLabel !== undefined && <p className="sr-only">{stateLabel}</p>}
      {ring && (
        <p className="sr-only">
          {[ring.today?.label ?? null, ring.spentLabel]
            .filter((label) => label !== null)
            .join(", ")}
        </p>
      )}
    </div>
  );

  return (
    <section
      aria-labelledby={labelId}
      className={cn(
        "relative flex flex-col rounded-2xl bg-card px-4 pt-3 pb-2 text-card-foreground hero-glass",
        className,
      )}
    >
      {faces.length === 0 ? (
        dial
      ) : (
        <Faces faces={[{ label: dialLabel, content: dial }, ...faces]} />
      )}
    </section>
  );
}

/** The hero's faces in a loop: one shows, a swipe or a dot brings the next, and
 * past the last comes the first again. Each face sits a width to the left or
 * right of the one showing, so its neighbours are always on hand both ways; the
 * one that changes sides does it off screen, without a transition. Every face
 * stays in the accessibility tree (none holds a control); the dots are the way
 * between them without a swipe. Home opens on the first. Ruled 29 Nov 2026. */
function Faces({ faces }: { faces: HeroFace[] }) {
  const n = faces.length;
  const [shown, setShown] = useState({ now: 0, before: 0 });
  const [drag, setDrag] = useState<number | null>(null);
  const box = useRef<HTMLDivElement>(null);
  const press = useRef<{ x: number; y: number; t: number; id: number } | null>(null);

  const go = (i: number) => setShown((s) => ({ now: ((i % n) + n) % n, before: s.now }));

  // Where face i sits, in widths from the one showing: 0, or one either side.
  // With two faces the other goes on the side the drag comes from.
  const place = (i: number, now: number, from: number) => {
    let at = (((i - now) % n) + n) % n;
    if (at > n / 2 || (n === 2 && at === 1 && from > 0)) at -= n;
    return at;
  };

  const onPointerDown = (e: React.PointerEvent) => {
    press.current = { x: e.clientX, y: e.clientY, t: e.timeStamp, id: e.pointerId };
  };
  const onPointerMove = (e: React.PointerEvent) => {
    const p = press.current;
    if (!p || p.id !== e.pointerId) return;
    const dx = e.clientX - p.x;
    if (drag === null) {
      if (Math.abs(dx) < 8 || Math.abs(dx) < Math.abs(e.clientY - p.y)) return;
      box.current?.setPointerCapture?.(e.pointerId);
    }
    setDrag(dx);
  };
  const onPointerUp = (e: React.PointerEvent) => {
    const p = press.current;
    press.current = null;
    if (!p || drag === null) return;
    const dx = e.clientX - p.x;
    const width = box.current?.clientWidth || 1;
    const speed = dx / Math.max(e.timeStamp - p.t, 1);
    if (dx < -width * 0.2 || speed < -0.3) go(shown.now + 1);
    else if (dx > width * 0.2 || speed > 0.3) go(shown.now - 1);
    setDrag(null);
  };
  const onPointerCancel = () => {
    press.current = null;
    setDrag(null);
  };

  const moving = !stillWanted();
  const extra = faces[shown.now]?.extra;
  return (
    <>
      {/* The card is as tall as its tallest face (the dial): `extra` sits in the
          room a shorter face leaves at the bottom of that area, outside the
          swiped faces (so it holds still between two faces that share it, and no
          drag starts on it), and the card keeps one height on every face. */}
      <div className="relative">
        <div
          ref={box}
          onPointerDown={onPointerDown}
          onPointerMove={onPointerMove}
          onPointerUp={onPointerUp}
          onPointerCancel={onPointerCancel}
          className="relative -mx-4 grid touch-pan-y overflow-hidden select-none"
        >
          {faces.map((f, i) => {
            const at = place(i, shown.now, drag ?? 0);
            const was = place(i, shown.before, drag ?? 0);
            const slide = moving && drag === null && Math.abs(at - was) <= 1;
            return (
              <div
                key={f.label}
                role="group"
                aria-label={f.label}
                style={{ transform: `translateX(calc(${at * 100}% + ${drag ?? 0}px))` }}
                className={cn(
                  "col-start-1 row-start-1 flex flex-col justify-center px-4 pt-3",
                  f.extra ? "pb-14" : "pb-3",
                  slide && "transition-transform duration-300 ease-out",
                )}
              >
                {f.content}
              </div>
            );
          })}
        </div>
        {extra && <div className="absolute inset-x-0 bottom-0 flex justify-center">{extra}</div>}
      </div>
      <div className="flex justify-center">
        {faces.map((f, i) => (
          <button
            key={f.label}
            type="button"
            aria-label={f.label}
            aria-current={shown.now === i ? "true" : undefined}
            onClick={() => go(i)}
            className="grid size-6 place-items-center"
          >
            <span
              className={cn(
                "size-2 rounded-full transition-colors",
                shown.now === i ? "bg-primary" : "bg-border",
              )}
            />
          </button>
        ))}
      </div>
    </>
  );
}
