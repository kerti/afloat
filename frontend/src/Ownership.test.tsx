import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { alice, defaultHandlers, envelope, server, type State } from "@/test/server";
import type { components } from "@/api/schema.gen";
import { renderApp } from "@/test/render";
import { usersKey } from "@/api/queries";
import type { QueryClient } from "@tanstack/react-query";
import { selectPick } from "@/test/pickers";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";

vi.mock("sonner", async () => (await import("@/test/sonnerMock")).sonnerMock());
beforeEach(() => {
  vi.clearAllMocks();
  usersGets.n = 0;
});

type Expense = NonNullable<State["expenses"]>[number];
type CreateBody = components["schemas"]["CreateExpenseRequest"];

// Obviously low-entropy ids, so a secret scanner has nothing to flag.
const BOB = "0192f0a0-0000-7000-8000-0000000000b2";
const CARA = "0192f0a0-0000-7000-8000-0000000000c3";
const two = [
  { id: alice.id, user_display_name: "Alice" },
  { id: BOB, user_display_name: "Bob" },
];
const stored = (extra: Partial<Expense> = {}): Expense => ({
  id: "e1",
  occurred_on: "2026-11-25",
  captured_at: "2026-11-25T03:00:00Z",
  amount: "45000",
  currency: "IDR",
  pocket_id: "p-cash",
  ownership: "joint",
  ...extra,
});
const signedIn = (extra: Partial<State> = {}): State => ({
  signedIn: true,
  me: alice,
  pockets: [{ id: "p-cash", pocket_display_name: "Cash", active: true }],
  categories: [],
  defaultPocketId: "p-cash",
  ...extra,
});
// A GET /users that answers 500, counting its requests so a test can wait for
// the answer before asserting the control is absent.
const usersGets = { n: 0 };
const failUsers = http.get("/api/users", () => {
  usersGets.n++;
  return HttpResponse.json(envelope("INTERNAL"), { status: 500 });
});
const countUsers = (state: State) =>
  http.get("/api/users", () => {
    usersGets.n++;
    return HttpResponse.json({
      items: state.users ?? [{ id: alice.id, user_display_name: alice.user_display_name }],
    });
  });
// The Users request has been answered and its result applied.
const usersSettled = (client: QueryClient) =>
  waitFor(() => {
    expect(usersGets.n).toBeGreaterThan(0);
    const q = client.getQueryState(usersKey);
    expect(q?.fetchStatus).toBe("idle");
    expect(q?.status).not.toBe("pending");
  });

const amount = () => screen.findByRole("textbox", { name: enGB.fields.amount });
const ownerBox = () => screen.findByRole("combobox", { name: enGB.fields.ownership });
const noOwnerBox = () =>
  expect(screen.queryByRole("combobox", { name: enGB.fields.ownership })).not.toBeInTheDocument();
const add = () => screen.getByRole("button", { name: enGB.capture.add });
const save = () => screen.getByRole("button", { name: enGB.expenses.save });

describe("Capture's Ownership", () => {
  it("is absent for a one-User Household and the create body has no ownership", async () => {
    const state = signedIn();
    server.use(countUsers(state), ...defaultHandlers(state));
    const user = userEvent.setup();
    const { client } = renderApp("/capture");

    await user.type(await amount(), "25000");
    // GET /users has answered with one User, and still no control.
    await usersSettled(client);
    noOwnerBox();
    await user.click(add());
    await waitFor(() => expect(state.expensePosts).toHaveLength(1));
    expect(Object.keys(state.expensePosts![0]!)).not.toContain("ownership");
    expect(Object.keys(state.expensePosts![0]!)).not.toContain("owner_user_id");
  });

  it("shows with two Users, named, defaulting to Joint, and a Joint save sends neither property", async () => {
    const state = signedIn({ users: two });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/capture");

    const box = await ownerBox();
    expect(box).toHaveTextContent(enGB.capture.ownershipJoint);
    await user.click(box);
    expect(await screen.findByRole("option", { name: `Alice ${enGB.members.you}` })).toBeVisible();
    expect(screen.getByRole("option", { name: "Bob" })).toBeVisible();
    await user.keyboard("{Escape}");
    await user.type(await amount(), "25000");
    await user.click(add());
    await waitFor(() => expect(state.expensePosts).toHaveLength(1));
    expect(state.expensePosts![0]).not.toHaveProperty("ownership");
    expect(state.expensePosts![0]).not.toHaveProperty("owner_user_id");
  });

  it("sends the pair when another member is picked", async () => {
    const state = signedIn({ users: two });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/capture");

    await user.type(await amount(), "25000");
    await selectPick(user, await ownerBox(), "Bob");
    await user.click(add());
    await waitFor(() => expect(state.expensePosts).toHaveLength(1));
    expect(state.expensePosts![0]).toMatchObject({ ownership: "sole_owner", owner_user_id: BOB });
  });

  it("works and saves Joint while GET /users fails, with no control", async () => {
    const state = signedIn({ users: two });
    server.use(failUsers, ...defaultHandlers(state));
    const user = userEvent.setup();
    const { client } = renderApp("/capture");

    await user.type(await amount(), "25000");
    await usersSettled(client);
    noOwnerBox();
    await user.click(add());
    await waitFor(() => expect(state.expensePosts).toHaveLength(1));
    expect(state.expensePosts![0]).not.toHaveProperty("ownership");
  });

  it("carries ownership through the reconcile PATCH after a lost reply", async () => {
    const state = signedIn({ users: two });
    let first = true;
    const lose = http.post("/api/expenses", async ({ request }) => {
      if (!first) return undefined;
      first = false;
      const body = (await request.clone().json()) as CreateBody;
      (state.expensePosts ??= []).push(body);
      (state.expenses ??= []).unshift(stored({ id: body.id, amount: body.amount }));
      return HttpResponse.error();
    });
    server.use(lose, ...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/capture");

    await user.type(await amount(), "25000");
    await user.click(add());
    expect(await screen.findByRole("alert")).toHaveTextContent(enGB.errors.NETWORK);
    await selectPick(user, await ownerBox(), "Bob");
    await user.click(add());
    await waitFor(() => expect(state.expensePatches).toHaveLength(1));
    expect(state.expensePatches![0]!.body).toEqual({ ownership: "sole_owner", owner_user_id: BOB });
  });

  it("shows a refused owner under the field and refetches the Users", async () => {
    const state = signedIn({ users: two });
    let gets = 0;
    server.use(
      http.get("/api/users", () => {
        gets++;
        return HttpResponse.json({ items: state.users });
      }),
      http.post("/api/expenses", () =>
        HttpResponse.json(envelope("VALIDATION", { field: "owner_user_id", rule: "invalid" }), {
          status: 400,
        }),
      ),
      ...defaultHandlers(state),
    );
    const user = userEvent.setup();
    renderApp("/capture");

    await user.type(await amount(), "25000");
    await selectPick(user, await ownerBox(), "Bob");
    const before = gets;
    await user.click(add());
    expect(await screen.findByRole("alert")).toHaveTextContent(enGB.capture.ownerUnusable);
    await waitFor(() => expect(gets).toBeGreaterThan(before));
  });
});

describe("A refused owner", () => {
  // Bob leaves the Household: the first write is refused, and the refetched
  // list holds Alice alone.
  const refusing = (state: State, method: "post" | "patch", path: string) => {
    let refused = false;
    return http[method](path, async () => {
      if (refused) return undefined;
      refused = true;
      state.users = [{ id: alice.id, user_display_name: "Alice" }];
      return HttpResponse.json(
        envelope("VALIDATION", { field: "owner_user_id", rule: "invalid" }),
        { status: 400 },
      );
    });
  };
  const ownerText = () => screen.getByRole("combobox", { name: enGB.fields.ownership });

  it("on Capture tells the person, goes back to Joint, and the next Add sends no ownership", async () => {
    const state = signedIn({ users: two });
    server.use(refusing(state, "post", "/api/expenses"), ...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/capture");

    await user.type(await amount(), "25000");
    await selectPick(user, await ownerBox(), "Bob");
    await user.click(add());
    // The list shrinks to one User: the control goes, the message stays.
    await waitFor(() => noOwnerBox());
    expect(screen.getByText(enGB.capture.ownerUnusable)).toBeVisible();
    await user.click(add());
    await waitFor(() => expect(state.expensePosts).toHaveLength(1));
    expect(state.expensePosts![0]).not.toHaveProperty("ownership");
    expect(state.expensePosts![0]).not.toHaveProperty("owner_user_id");
  });

  it("on edit tells the person, reverts to the stored owner, and the next Save sends no ownership", async () => {
    const state = signedIn({
      users: [...two, { id: CARA, user_display_name: "Cara" }],
      expenses: [stored({ ownership: "sole_owner", owner_user_id: CARA })],
    });
    server.use(refusing(state, "patch", "/api/expenses/:id"), ...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/expenses/e1");

    await selectPick(user, await ownerBox(), "Bob");
    await user.click(save());
    // Cara, the stored owner, is gone too, so the list is Alice alone and the
    // select shows nothing; the message stays.
    expect(await screen.findByText(enGB.capture.ownerUnusable)).toBeVisible();
    await waitFor(() => expect(ownerText()).toHaveTextContent(/^$/));
    await user.click(save());
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: enGB.expenses.save })).toBeNull(),
    );
    expect(state.expensePatches ?? []).toEqual([]);
  });

  it("never resends an owner who is gone from a two-User list", async () => {
    const state = signedIn({ users: two });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    const { client } = renderApp("/capture");

    await user.type(await amount(), "25000");
    await selectPick(user, await ownerBox(), "Bob");
    // Bob goes and Cara arrives: still two Users, so the control stays.
    state.users = [
      { id: alice.id, user_display_name: "Alice" },
      { id: CARA, user_display_name: "Cara" },
    ];
    await act(() => client.invalidateQueries({ queryKey: usersKey }));
    await waitFor(() => expect(ownerText()).toHaveTextContent(/^$/));
    await user.click(add());
    await waitFor(() => expect(state.expensePosts).toHaveLength(1));
    expect(state.expensePosts![0]).not.toHaveProperty("owner_user_id");
    expect(state.expensePosts![0]).not.toHaveProperty("ownership");
  });
});

describe("Edit's Ownership", () => {
  it("shows the stored value, and sends nothing when unchanged", async () => {
    const state = signedIn({
      users: two,
      expenses: [stored({ ownership: "sole_owner", owner_user_id: BOB })],
    });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/expenses/e1");

    expect(await ownerBox()).toHaveTextContent("Bob");
    await user.click(save());
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: enGB.expenses.save })).toBeNull(),
    );
    expect(state.expensePatches ?? []).toEqual([]);
  });

  it("changes Joint to a member and then back to Joint, sending the right pair each time", async () => {
    const state = signedIn({ users: two, expenses: [stored()] });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    const first = renderApp("/expenses/e1");

    await selectPick(user, await ownerBox(), "Bob");
    await user.click(save());
    await waitFor(() => expect(state.expensePatches).toHaveLength(1));
    expect(state.expensePatches![0]!.body).toEqual({ ownership: "sole_owner", owner_user_id: BOB });
    first.unmount();

    const second = renderApp("/expenses/e1");
    await waitFor(async () => expect(await ownerBox()).toHaveTextContent("Bob"));
    await selectPick(user, await ownerBox(), enGB.capture.ownershipJoint);
    await user.click(save());
    await waitFor(() => expect(state.expensePatches).toHaveLength(2));
    expect(state.expensePatches![1]!.body).toEqual({ ownership: "joint" });
    second.unmount();

    // A save with nothing changed sends nothing.
    renderApp("/expenses/e1");
    await waitFor(async () =>
      expect(await ownerBox()).toHaveTextContent(enGB.capture.ownershipJoint),
    );
    await user.click(save());
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: enGB.expenses.save })).toBeNull(),
    );
    expect(state.expensePatches).toHaveLength(2);
  });

  it("sends both halves when moving from one member to another", async () => {
    const state = signedIn({
      users: [...two, { id: CARA, user_display_name: "Cara" }],
      expenses: [stored({ ownership: "sole_owner", owner_user_id: BOB })],
    });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/expenses/e1");

    await selectPick(user, await ownerBox(), "Cara");
    await user.click(save());
    await waitFor(() => expect(state.expensePatches).toHaveLength(1));
    expect(state.expensePatches![0]!.body).toEqual({
      ownership: "sole_owner",
      owner_user_id: CARA,
    });
  });

  it("shows the control for a sole_owner Expense while the list is one long or failed", async () => {
    for (const handlers of [[], [failUsers]]) {
      const state = signedIn({
        expenses: [stored({ ownership: "sole_owner", owner_user_id: alice.id })],
      });
      server.use(...handlers, ...defaultHandlers(state));
      const { unmount } = renderApp("/expenses/e1");
      expect(await ownerBox()).toBeVisible();
      unmount();
    }
  });

  it("sends no ownership for an amount edit while GET /users fails", async () => {
    const state = signedIn({
      expenses: [stored({ ownership: "sole_owner", owner_user_id: BOB })],
    });
    server.use(failUsers, ...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/expenses/e1");

    await ownerBox();
    const box = await amount();
    await user.clear(box);
    await user.type(box, "50000");
    await user.click(save());
    await waitFor(() => expect(state.expensePatches).toHaveLength(1));
    expect(state.expensePatches![0]!.body).toEqual({ amount: "50000" });
  });

  it("selects nothing for an owner missing from the list, and sends nothing about it", async () => {
    const state = signedIn({
      users: two,
      expenses: [stored({ ownership: "sole_owner", owner_user_id: CARA })],
    });
    server.use(...defaultHandlers(state));
    const user = userEvent.setup();
    renderApp("/expenses/e1");

    const owner = await ownerBox();
    await waitFor(() => expect(owner).not.toHaveTextContent(/Alice|Bob|Joint/));
    const box = await amount();
    await user.clear(box);
    await user.type(box, "50000");
    await user.click(save());
    await waitFor(() => expect(state.expensePatches).toHaveLength(1));
    expect(state.expensePatches![0]!.body).toEqual({ amount: "50000" });
  });
});

describe("Ownership copy", () => {
  it("has both locales complete", () => {
    for (const l of [enGB, idID]) {
      expect(l.fields.ownership).toBeTruthy();
      expect(l.capture.ownershipJoint).toBeTruthy();
      expect(l.capture.ownerUnusable).toBeTruthy();
      expect(l.fieldNames.owner_user_id).toBeTruthy();
      expect(l.members.you).toBeTruthy();
    }
    expect(idID.fields.ownership).toBe("Kepemilikan");
    expect(idID.capture.ownershipJoint).toBe("Bersama");
    expect(idID.members.you).toBe("(Anda)");
  });
});
