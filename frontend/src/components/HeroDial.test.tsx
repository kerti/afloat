import { describe, expect, it } from "vitest";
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
