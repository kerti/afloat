import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { ListCard, ListRow } from "@/components/List";

const noop = () => {};

describe("ListRow's accessible name", () => {
  it("is its aria-label where it is given one", () => {
    render(
      <ListCard>
        <ListRow label="Edit OVO" onClick={noop}>
          OVO
        </ListRow>
      </ListCard>,
    );
    expect(screen.getByRole("button", { name: "Edit OVO" })).toHaveAttribute(
      "aria-label",
      "Edit OVO",
    );
  });

  it("is otherwise its own text, led by an sr-only verb, with spaces between", () => {
    render(
      <ListCard>
        <ListRow
          verb="Open"
          onClick={noop}
          detail="Manual"
          trailing={<span aria-hidden="true">x</span>}
        >
          16 December
        </ListRow>
      </ListCard>,
    );
    const row = screen.getByRole("button", { name: "Open 16 December Manual" });
    expect(row).not.toHaveAttribute("aria-label");
    expect(row.firstElementChild).toHaveClass("sr-only");
    expect(row.firstElementChild).toHaveTextContent("Open");
  });
});
