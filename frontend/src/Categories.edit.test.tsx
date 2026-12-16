import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toast } from "sonner";
import { http, HttpResponse } from "msw";
import { alice, defaultHandlers, emptyBudget, envelope, server, type State } from "@/test/server";
import { renderApp } from "@/test/render";
import { dashboardKey } from "@/api/queries";
import enGB from "@/locales/en-GB.json";

vi.mock("sonner", async () => (await import("@/test/sonnerMock")).sonnerMock());
const toastMock = vi.mocked(toast);
beforeEach(() => {
  vi.clearAllMocks();
});

const c = enGB.categories;
const cat = (id: string, name: string, bucket: "daily" | "commitment", active = true) => ({
  id,
  category_display_name: name,
  bucket,
  active,
});
const planned = {
  ...emptyBudget,
  monthly_budget: "9000000.0000",
  daily_pool: "6000000.0000",
  unallocated: "6000000.0000",
  commitments_budget: "3000000.0000",
};
const rentAndGroceries = (extra: Partial<State> = {}): State => ({
  signedIn: true,
  me: alice,
  categories: [cat("a", "Rent", "commitment"), cat("b", "Groceries", "daily")],
  budget: {
    ...planned,
    allocations: [
      { category_id: "a", allocation: "3000000.0000" },
      { category_id: "b", allocation: "1500000.0000" },
    ],
  },
  ...extra,
});
const nameField = () => screen.getByLabelText(enGB.fields.categoryDisplayName);
const allocationField = () => screen.getByLabelText(enGB.fields.allocation);
const save = () => screen.getByRole("button", { name: c.save });

async function openEdit(user: ReturnType<typeof userEvent.setup>, name: string) {
  const inactive = name.endsWith(", inactive");
  const base = name.replace(", inactive", "");
  const accessible = new RegExp(`^Edit ${base}, ${inactive ? ".*, inactive$" : ""}`);
  await user.click(await screen.findByRole("button", { name: accessible }));
  return screen.findByRole("dialog", { name: c.editHeading });
}

describe("editing a Category", () => {
  it("names each row with its figure, 'No allocation' when it has none, and 'inactive' when it is", async () => {
    server.use(
      ...defaultHandlers(
        rentAndGroceries({
          categories: [
            cat("a", "Rent", "commitment"),
            cat("c", "Transport", "daily"),
            cat("z", "Old rent", "commitment", false),
          ],
          budget: {
            ...planned,
            allocations: [
              { category_id: "a", allocation: "3000000.0000" },
              { category_id: "z", allocation: "500000.0000" },
            ],
          },
        }),
      ),
    );
    renderApp("/budget");
    expect(await screen.findByRole("button", { name: "Edit Rent, Rp3,000,000" })).toBeVisible();
    expect(screen.getByRole("button", { name: "Edit Transport, No allocation" })).toBeVisible();
    expect(
      screen.getByRole("button", { name: "Edit Old rent, Rp500,000, inactive" }),
    ).toBeVisible();
  });

  it("treats a Category deleted meanwhile, answered NOT_FOUND on a save that carries an allocation, as gone: a toast, a refetch and a close", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    state.categories = [cat("a", "Rent", "commitment")];
    await user.clear(allocationField());
    await user.type(allocationField(), "5");
    await user.click(save());
    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(enGB.errors.NOT_FOUND);
    expect(state.categoryPatches).toHaveLength(1);
    expect(state.budgetPatches).toBeUndefined();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /^Edit Groceries, / })).not.toBeInTheDocument(),
    );
  });

  it("counts a name in code points, so an emoji name is not cut at 30", async () => {
    server.use(...defaultHandlers(rentAndGroceries()));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    await user.clear(nameField());
    await user.click(nameField());
    await user.paste("😀".repeat(70));
    expect(Array.from((nameField() as HTMLInputElement).value)).toHaveLength(60);
  });

  it("opens on a tap of the row with its name, Kind and allocation, and Save is disabled until something changes", async () => {
    server.use(...defaultHandlers(rentAndGroceries()));
    const user = userEvent.setup();
    const view = renderApp("/budget");
    await openEdit(user, "Rent");
    expect(view.param("edit")).toBe("category:a");
    expect(nameField()).toHaveValue("Rent");
    expect(allocationField()).toHaveValue("3,000,000");
    expect(screen.getByRole("combobox", { name: enGB.fields.categoryBucket })).toBeEnabled();
    expect(screen.getByRole("combobox", { name: enGB.fields.categoryBucket })).toHaveTextContent(
      c.kindCommitment,
    );
    expect(save()).toBeDisabled();
    await userEvent.type(nameField(), " ");
    expect(save()).toBeDisabled();
  });

  it("renames with one PATCH /categories and no budget PATCH, toasting Saved once", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Rent");
    await user.clear(nameField());
    await user.type(nameField(), "Housing");
    await user.click(save());

    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(toastMock).toHaveBeenCalledWith("Saved.", expect.objectContaining({ duration: 4000 }));
    expect(state.categoryPatches).toEqual([
      { id: "a", body: { category_display_name: "Housing" } },
    ]);
    expect(state.budgetPatches).toBeUndefined();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(await screen.findByRole("button", { name: /^Edit Housing, / })).toBeInTheDocument();
  });

  it("changes an allocation with one PATCH /categories, sends the string, refreshes the figures and not the name", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    await user.clear(allocationField());
    await user.type(allocationField(), "2000000");
    await user.click(save());

    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(state.categoryPatches).toEqual([{ id: "b", body: { allocation: "2000000" } }]);
    expect(state.budgetPatches).toBeUndefined();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    const daily = within(screen.getByRole("region", { name: c.dailyHeading }));
    expect(await daily.findByRole("button", { name: /^Edit Groceries, / })).toHaveTextContent(
      "Rp2,000,000",
    );
  });

  it("sends the name and the allocation in one request when both changed, and one toast", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    await user.clear(nameField());
    await user.type(nameField(), "Food");
    await user.clear(allocationField());
    await user.type(allocationField(), "1");
    await user.click(save());
    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(state.categoryPatches).toEqual([
      { id: "b", body: { category_display_name: "Food", allocation: "1" } },
    ]);
    expect(state.budgetPatches).toBeUndefined();
  });

  it('sends "0" as an allocation, and null only when a Daily allocation is cleared', async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");

    await openEdit(user, "Groceries");
    await user.clear(allocationField());
    await user.type(allocationField(), "0");
    await user.click(save());
    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(state.categoryPatches![0]).toEqual({ id: "b", body: { allocation: "0" } });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(await screen.findByRole("button", { name: /^Edit Groceries, / })).toHaveTextContent(
      "Rp0",
    );

    await openEdit(user, "Groceries");
    await user.clear(allocationField());
    await user.click(save());
    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(2));
    expect(state.categoryPatches![1]).toEqual({ id: "b", body: { allocation: null } });
    expect(state.budgetPatches).toBeUndefined();
    expect(await screen.findByRole("button", { name: /^Edit Groceries, / })).toHaveTextContent(
      c.noAllocation,
    );
  });

  it("sends null to clear a Commitment's allocation too: none is a value for either Kind", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Rent");
    expect(screen.getByText(c.allocationCommitmentEditHint)).toBeInTheDocument();
    await user.clear(allocationField());
    await user.click(save());
    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(state.categoryPatches).toEqual([{ id: "a", body: { allocation: null } }]);
    expect(state.budgetPatches).toBeUndefined();
    expect(await screen.findByRole("button", { name: /^Edit Rent, / })).toHaveTextContent(
      c.noAllocation,
    );
  });

  it("gives a Daily Category with no allocation a blank field, and sending nothing when left blank", async () => {
    const state = rentAndGroceries({
      categories: [cat("b", "Groceries", "daily")],
      budget: planned,
    });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    expect(allocationField()).toHaveValue("");
    expect(save()).toBeDisabled();
  });

  it("shows an error on blur only after the field was edited", async () => {
    server.use(...defaultHandlers(rentAndGroceries()));
    const user = userEvent.setup();
    const dialog = await (async () => {
      renderApp("/budget");
      return openEdit(user, "Rent");
    })();
    nameField().focus();
    await user.tab();
    expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument();
    await user.clear(nameField());
    await user.tab();
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(c.nameRequired);
  });

  it("maps NAME_TAKEN to the name field and keeps the dialog open without a toast", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    await user.clear(nameField());
    await user.type(nameField(), "rent");
    await user.click(save());
    expect(await screen.findByText(enGB.errors.NAME_TAKEN)).toBeInTheDocument();
    expect(nameField()).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(toastMock).not.toHaveBeenCalled();
  });

  it("maps NOT_FOUND to an error toast and closes the dialog, as the Category is gone", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    state.categories = [cat("a", "Rent", "commitment")];
    await user.clear(nameField());
    await user.type(nameField(), "Food");
    await user.click(save());
    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(toastMock.error.mock.calls[0]![0]).toBe(enGB.errors.NOT_FOUND);
    expect(toastMock).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.queryByRole("button", { name: /^Edit Groceries, / })).not.toBeInTheDocument();
  });

  it("a Category found gone on an allocation-only save also invalidates the dashboard, which counted it", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    const { client } = renderApp("/budget");
    await openEdit(user, "Groceries");
    state.categories = [cat("a", "Rent", "commitment")];
    // A fresh entry, so only the gone path can mark it stale.
    client.setQueryData(dashboardKey, { currency: "IDR" });
    await user.clear(allocationField());
    await user.type(allocationField(), "5");
    await user.click(save());

    await waitFor(() => expect(toastMock.error).toHaveBeenCalledTimes(1));
    expect(state.categoryPatches).toHaveLength(1);
    await waitFor(() => expect(client.getQueryState(dashboardKey)?.isInvalidated).toBe(true));
  });

  it("maps an allocation VALIDATION to the allocation field", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    server.use(
      http.patch("/api/categories/:id", () =>
        HttpResponse.json(
          { code: "VALIDATION", args: { field: "allocation", rule: "pattern" } },
          { status: 400 },
        ),
      ),
    );
    await openEdit(user, "Groceries");
    await user.clear(allocationField());
    await user.type(allocationField(), "5");
    await user.click(save());
    expect(await screen.findByText("Check the allocation field.")).toBeInTheDocument();
    expect(allocationField()).toHaveAttribute("aria-invalid", "true");
  });

  it("writes nothing when the save is refused, keeps the dialog open, and a retry sends the same one request", async () => {
    const state = rentAndGroceries({ categoryPatchFails: "INTERNAL" });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    await user.clear(nameField());
    await user.type(nameField(), "Food");
    await user.clear(allocationField());
    await user.type(allocationField(), "7");
    await user.click(save());

    expect(await screen.findByText(enGB.errors.INTERNAL)).toBeInTheDocument();
    expect(toastMock).not.toHaveBeenCalled();
    expect(screen.getByRole("dialog", { name: c.editHeading })).toBeInTheDocument();
    // Nothing was written: the name and the allocation are as they were.
    expect(state.categories!.find((x) => x.id === "b")!.category_display_name).toBe("Groceries");
    expect(state.budget!.allocations.find((x) => x.category_id === "b")!.allocation).toBe(
      "1500000.0000",
    );

    await user.click(save());
    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    const sent = { id: "b", body: { category_display_name: "Food", allocation: "7" } };
    expect(state.categoryPatches).toEqual([sent, sent]);
    expect(state.budgetPatches).toBeUndefined();
  });
});

describe("switching a Category's Kind (#312)", () => {
  const kind = () => screen.getByRole("combobox", { name: enGB.fields.categoryBucket });
  async function chooseKind(user: ReturnType<typeof userEvent.setup>, name: string) {
    await user.click(kind());
    await user.click(await screen.findByRole("option", { name }));
  }

  it("enables the Kind select and sends the new bucket alone, then moves the row and the figures", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Rent");
    expect(kind()).toBeEnabled();
    expect(save()).toBeDisabled();

    await chooseKind(user, c.kindDaily);
    expect(save()).toBeEnabled();
    await user.click(save());

    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(state.categoryPatches).toEqual([{ id: "a", body: { bucket: "daily" } }]);
    expect(state.budgetPatches).toBeUndefined();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    // The Category now lists under Daily, and the Budget's figures follow.
    const daily = within(await screen.findByRole("region", { name: c.dailyHeading }));
    expect(await daily.findByRole("button", { name: /^Edit Rent, / })).toBeInTheDocument();
    expect(screen.getByText("Commitments Budget").nextSibling).toHaveTextContent("Rp0");
    expect(screen.getByText("Daily Pool").nextSibling).toHaveTextContent("Rp9,000,000");
  });

  it("says in the toast what the switch did, in one sentence, and raises no other toast", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    await chooseKind(user, c.kindCommitment);
    await user.click(save());

    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(toastMock).toHaveBeenCalledWith(
      "Saved. Groceries is now a Commitment in every Budget Period, past ones included.",
      expect.objectContaining({ duration: 4000 }),
    );
    expect(toastMock.error).not.toHaveBeenCalled();
  });

  it("sends the Kind, a rename and an allocation in one PATCH", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    await user.clear(nameField());
    await user.type(nameField(), "Insurance");
    await chooseKind(user, c.kindCommitment);
    await user.clear(allocationField());
    await user.type(allocationField(), "700000");
    await user.click(save());

    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(state.categoryPatches).toEqual([
      {
        id: "b",
        body: { category_display_name: "Insurance", bucket: "commitment", allocation: "700000" },
      },
    ]);
    expect(state.budgetPatches).toBeUndefined();
    expect(toastMock.mock.calls[0]![0]).toContain("Insurance");
  });

  it("does not send a Kind that was chosen and then put back", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Rent");
    await chooseKind(user, c.kindDaily);
    await chooseKind(user, c.kindCommitment);
    expect(save()).toBeDisabled();
    expect(state.categoryPatches).toBeUndefined();
  });

  it("makes the hint beside the allocation follow the Kind chosen, not the stored one", async () => {
    server.use(...defaultHandlers(rentAndGroceries()));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    expect(screen.getByText(c.allocationDailyEditHint)).toBeInTheDocument();
    await chooseKind(user, c.kindCommitment);
    expect(screen.getByText(c.allocationCommitmentEditHint)).toBeInTheDocument();
    expect(screen.queryByText(c.allocationDailyEditHint)).not.toBeInTheDocument();
  });

  it("invalidates the dashboard, the Budget and the Categories, so Home and Budget show the new figures", async () => {
    const state = rentAndGroceries();
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    const { client } = renderApp("/budget");
    await openEdit(user, "Rent");
    // Fresh entries, so only the switch can mark them stale.
    client.setQueryData(dashboardKey, { currency: "IDR" });
    client.setQueryData(["dashboard", "2026-10"], { currency: "IDR" });
    await chooseKind(user, c.kindDaily);
    await user.click(save());

    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(client.getQueryState(dashboardKey)?.isInvalidated).toBe(true));
    expect(client.getQueryState(["dashboard", "2026-10"])?.isInvalidated).toBe(true);
  });

  it("keeps the dialog open with the error when the switch is refused", async () => {
    const state = rentAndGroceries();
    server.use(
      http.patch("/api/categories/:id", () =>
        HttpResponse.json(envelope("INTERNAL"), { status: 500 }),
      ),
      ...defaultHandlers(state),
    );
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Rent");
    await chooseKind(user, c.kindDaily);
    await user.click(save());
    expect(await screen.findByText(enGB.errors.INTERNAL)).toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: c.editHeading })).toBeInTheDocument();
    expect(toastMock).not.toHaveBeenCalled();
  });
});

describe("deactivating and reactivating a Category", () => {
  it("deactivates at once with no confirm, closes the dialog and raises one Undo toast that reverses it", async () => {
    const state = rentAndGroceries({
      categories: [cat("b", "Groceries", "daily")],
      budget: { ...planned, allocations: [] },
    });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Groceries");
    await user.click(screen.getByRole("button", { name: c.deactivate }));

    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(state.categoryPatches).toEqual([{ id: "b", body: { active: false } }]);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    const [message, opts] = toastMock.mock.calls[0]!;
    expect(message).toBe("Deactivated Groceries.");
    expect(opts).toMatchObject({ duration: 8000, action: { label: enGB.toast.undo } });
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /^Edit Groceries, / })).not.toBeInTheDocument(),
    );

    (opts as unknown as { action: { onClick: () => void } }).action.onClick();
    await waitFor(() => expect(state.categories![0]!.active).toBe(true));
    expect(await screen.findByRole("button", { name: /^Edit Groceries, / })).toBeInTheDocument();
  });

  it("the Undo of a deactivate invalidates the dashboard, as the write it reverses did (#155 R5)", async () => {
    const state = rentAndGroceries({
      categories: [cat("b", "Groceries", "daily")],
      budget: { ...planned, allocations: [] },
    });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    const { client } = renderApp("/budget");
    await openEdit(user, "Groceries");
    await user.click(screen.getByRole("button", { name: c.deactivate }));
    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    // A fresh entry, so only the Undo can mark it stale.
    client.setQueryData(dashboardKey, { currency: "IDR" });

    (
      toastMock.mock.calls[0]![1] as unknown as { action: { onClick: () => void } }
    ).action.onClick();

    await waitFor(() => expect(client.getQueryState(dashboardKey)?.isInvalidated).toBe(true));
  });

  it("reactivates an inactive Category that holds an allocation, with its own Undo toast", async () => {
    const state = rentAndGroceries({
      categories: [cat("a", "Old rent", "commitment", false)],
      budget: { ...planned, allocations: [{ category_id: "a", allocation: "500000.0000" }] },
    });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/budget");
    await openEdit(user, "Old rent, inactive");
    await user.click(screen.getByRole("button", { name: c.reactivate }));
    await waitFor(() => expect(toastMock).toHaveBeenCalledTimes(1));
    expect(state.categoryPatches).toEqual([{ id: "a", body: { active: true } }]);
    const [message, opts] = toastMock.mock.calls[0]!;
    expect(message).toBe("Reactivated Old rent.");
    expect(opts).toMatchObject({ duration: 8000 });
  });
});

describe("Show inactive Categories", () => {
  const withInactive = () =>
    rentAndGroceries({
      categories: [
        cat("a", "Rent", "commitment"),
        cat("x", "Old gym", "commitment", false),
        cat("y", "Old snacks", "daily", false),
        cat("z", "Old rent", "commitment", false),
      ],
      budget: { ...planned, allocations: [{ category_id: "z", allocation: "500000.0000" }] },
    });

  it("counts only the inactive Categories still hidden, lists them on tick, and keeps an allocated one listed throughout", async () => {
    server.use(...defaultHandlers(withInactive()));
    const user = userEvent.setup();
    renderApp("/budget");
    const toggle = await screen.findByRole("checkbox", { name: "Show inactive (2)" });
    expect(toggle).not.toBeChecked();
    // Under the lists it widens, just above the create action.
    const daily = screen.getByRole("heading", { level: 2, name: enGB.categories.dailyHeading });
    const add = screen.getByRole("button", { name: enGB.categories.addHeading });
    expect(daily.compareDocumentPosition(toggle) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(toggle.compareDocumentPosition(add) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(
      screen.getByRole("button", { name: /^Edit Old rent, .*, inactive$/ }),
    ).toBeInTheDocument();
    expect(screen.queryByText("Old gym")).not.toBeInTheDocument();

    await user.click(toggle);
    expect(
      screen.getByRole("button", { name: /^Edit Old gym, .*, inactive$/ }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /^Edit Old snacks, .*, inactive$/ }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /^Edit Old rent, .*, inactive$/ }),
    ).toBeInTheDocument();
    await user.click(toggle);
    expect(screen.queryByText("Old gym")).not.toBeInTheDocument();
  });

  it("is absent when nothing is hidden", async () => {
    server.use(...defaultHandlers(rentAndGroceries()));
    renderApp("/budget");
    await screen.findByRole("button", { name: /^Edit Rent, / });
    expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
  });
});

describe("the trailing-amount row", () => {
  it("is a tappable row naming the Category, with its amount at the end, and muted words when it has none", async () => {
    server.use(
      ...defaultHandlers(
        rentAndGroceries({
          categories: [cat("a", "Rent", "commitment"), cat("c", "Transport", "daily")],
        }),
      ),
    );
    renderApp("/budget");
    const rent = await screen.findByRole("button", { name: /^Edit Rent, / });
    expect(rent).toHaveTextContent("RentRp3,000,000");
    expect(within(rent).getByText("Rp3,000,000")).toHaveClass("tabular-nums", "font-medium");
    const none = within(screen.getByRole("button", { name: /^Edit Transport, / })).getByText(
      c.noAllocation,
    );
    expect(none).toHaveClass("text-muted-foreground");
    expect(none).not.toHaveClass("font-medium");
  });
});
