import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { HeroDial } from "@/components/HeroDial";

// The hero's faces loop (ruled 29 Nov 2026): a swipe or a dot moves between
// them, and past the last comes the first again, both ways.
function renderHero(faces = ["Figures", "This Period"]) {
  render(
    <HeroDial
      label="Left to spend today"
      figure="Rp1"
      dialLabel="Today"
      faces={faces.map((label) => ({ label, content: <p>{label} face</p> }))}
    />,
  );
}

const showing = () =>
  screen
    .getAllByRole("button")
    .find((b) => b.getAttribute("aria-current") === "true")
    ?.getAttribute("aria-label");

const swipe = (dx: number) => {
  const track = screen.getByRole("group", { name: "Today" }).parentElement!;
  fireEvent.pointerDown(track, { pointerId: 1, clientX: 200, clientY: 100, timeStamp: 0 });
  fireEvent.pointerMove(track, { pointerId: 1, clientX: 200 + dx, clientY: 100, timeStamp: 50 });
  fireEvent.pointerUp(track, { pointerId: 1, clientX: 200 + dx, clientY: 100, timeStamp: 100 });
};

describe("HeroDial's faces", () => {
  it("opens on the dial, with a dot for each face", () => {
    renderHero();
    expect(screen.getAllByRole("button").map((b) => b.getAttribute("aria-label"))).toEqual([
      "Today",
      "Figures",
      "This Period",
    ]);
    expect(showing()).toBe("Today");
  });

  it("moves by its dots", async () => {
    renderHero();
    await userEvent.click(screen.getByRole("button", { name: "This Period" }));
    expect(showing()).toBe("This Period");
  });

  it("swipes left to the next face and, past the last, to the first", () => {
    renderHero();
    swipe(-120);
    expect(showing()).toBe("Figures");
    swipe(-120);
    expect(showing()).toBe("This Period");
    swipe(-120);
    expect(showing()).toBe("Today");
  });

  it("swipes right from the first face to the last", () => {
    renderHero();
    swipe(120);
    expect(showing()).toBe("This Period");
  });

  it("stays put for a nudge and for a vertical drag", () => {
    renderHero();
    swipe(-4);
    expect(showing()).toBe("Today");
    const track = screen.getByRole("group", { name: "Today" }).parentElement!;
    fireEvent.pointerDown(track, { pointerId: 1, clientX: 200, clientY: 100 });
    fireEvent.pointerMove(track, { pointerId: 1, clientX: 180, clientY: 260 });
    fireEvent.pointerUp(track, { pointerId: 1, clientX: 180, clientY: 260 });
    expect(showing()).toBe("Today");
  });

  it("is the dial alone, with no dots, when there are no other faces", () => {
    renderHero([]);
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(screen.queryByRole("group")).not.toBeInTheDocument();
  });
});

// A past Period has no Today (#172): the whole ring is the Period gone by, and
// there is no marker and no "days left" to say.
describe("HeroDial's ring with no Today", () => {
  const ring = {
    days: 31,
    today: null,
    spent: 0.75,
    spentLabel: "75% spent",
  };

  it("draws no today marker and says no days left, only what is spent", () => {
    const { container } = render(
      <HeroDial label="Spent" figure="Rp1" dialLabel="Outcome" ring={ring} />,
    );
    expect(container.querySelector("polygon")).toBeNull();
    expect(container.querySelectorAll("textPath")).toHaveLength(1);
    expect(screen.getAllByText("75% spent")).toHaveLength(2);
  });

  it("keeps the marker and both labels while there is a Today", () => {
    const { container } = render(
      <HeroDial
        label="Left"
        figure="Rp1"
        dialLabel="Today"
        ring={{ ...ring, today: { daysRemaining: 10, label: "10 days left", elapsed: 0.25 } }}
      />,
    );
    expect(container.querySelector("polygon")).not.toBeNull();
    expect(container.querySelectorAll("textPath")).toHaveLength(2);
  });
});

// The ring is 32 fixed slots (#186): a Period of 28 to 31 days leaves 1 to 4
// hatched before the top, every fourth tick is long, and the arcs end where
// the Period's last day does, not at the top.
describe("HeroDial's 32-slot ring", () => {
  // Reduced motion draws the arcs at their final length from the first frame.
  beforeEach(() => {
    vi.stubGlobal("matchMedia", (query: string) => ({ matches: true, media: query }));
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });
  const ring = (days: number) => ({ days, today: null, spent: 1, spentLabel: "100% spent" });
  const draw = (days: number) =>
    render(<HeroDial label="Spent" figure="Rp1" dialLabel="Outcome" ring={ring(days)} />).container;

  it.each([28, 29, 30, 31])("draws %i ticks, every fourth long, and the rest hatched", (days) => {
    const svg = draw(days);
    const ticks = svg.querySelectorAll("line[stroke='var(--muted-foreground)']");
    expect(ticks).toHaveLength(days);
    const long = [...ticks].filter((t) => t.getAttribute("stroke-width") === "1.6");
    expect(long).toHaveLength(Math.ceil(days / 4));
    expect(svg.querySelectorAll("[data-testid=dial-unused]")).toHaveLength(1);
  });

  it("ends the Period gone by and a fully spent pool at the last day, not the top", () => {
    const svg = draw(28);
    const dash = (r: number) =>
      [...svg.querySelectorAll(`circle[r='${r}']`)]
        .map((c) => c.getAttribute("stroke-dasharray"))
        .filter(Boolean)
        .map((d) => Number(d!.split(" ")[0]));
    const share = 28 / 32;
    expect(dash(130)[0]).toBeCloseTo(2 * Math.PI * 130 * share, 3);
    // The spent arc and the track under it both stop at 28 of 32 slots.
    for (const len of dash(119)) expect(len).toBeCloseTo(2 * Math.PI * 119 * share, 3);
  });

  it("hatches nothing without a ring", () => {
    const { container } = render(<HeroDial label="Spent" figure="Rp1" dialLabel="Outcome" />);
    expect(container.querySelector("[data-testid=dial-unused]")).toBeNull();
  });
});

// Today's share gone by (#295): a muted arc on the days arc's radius, from the
// marker into Today's slot, as long as that fraction of one slot.
describe("HeroDial's Today elapsed arc", () => {
  beforeEach(() => {
    vi.stubGlobal("matchMedia", (query: string) => ({ matches: true, media: query }));
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  const ring = { days: 30, spent: 0.5, spentLabel: "50% spent" };
  const today = (elapsed: number) => ({ daysRemaining: 10, label: "10 days left", elapsed });
  const arc = (container: HTMLElement) =>
    container.querySelector<SVGCircleElement>("[data-testid='dial-today-elapsed']");

  it("is a fraction of one slot long, starting at the marker", () => {
    const { container } = render(
      <HeroDial
        label="Left"
        figure="Rp1"
        dialLabel="Today"
        ring={{ ...ring, today: today(0.5) }}
      />,
    );
    const circle = arc(container)!;
    const length = 2 * Math.PI * 130;
    expect(circle.getAttribute("stroke-dasharray")).toBe(`${length * (0.5 / 32)} ${length}`);
    // 20 of 30 days gone by, on a 32-slot ring: 20/32 of the turn from the top
    expect(circle.getAttribute("transform")).toBe(`rotate(${-90 + 360 * (20 / 32)} 150 150)`);
    expect(circle).toHaveAttribute("stroke", "var(--muted-foreground)");
    expect(circle.closest("svg")).toHaveAttribute("aria-hidden", "true");
  });

  it("is left out when none of Today has gone by, and for a past Period", () => {
    const first = render(
      <HeroDial label="Left" figure="Rp1" dialLabel="Today" ring={{ ...ring, today: today(0) }} />,
    );
    expect(arc(first.container)).toBeNull();
    first.unmount();
    const past = render(
      <HeroDial label="Spent" figure="Rp1" dialLabel="Outcome" ring={{ ...ring, today: null }} />,
    );
    expect(arc(past.container)).toBeNull();
  });
});
