import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";
import { renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { createQueryClient } from "@/api/queryClient";
import { useUsers } from "@/api/queries";
import { alice, defaultHandlers, server, type State } from "@/test/server";

// The Household's Users (#201): types and plumbing only, no screen yet. The
// hook reads GET /users and hands the list on as sent.

function mount(state: State) {
  server.use(...defaultHandlers(state));
  const client = createQueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return renderHook(() => useUsers(), { wrapper });
}

describe("useUsers", () => {
  it("returns the caller alone by default", async () => {
    const view = mount({ signedIn: true, me: alice });
    await waitFor(() => expect(view.result.current.isSuccess).toBe(true));
    expect(view.result.current.data).toEqual({
      items: [{ id: alice.id, user_display_name: "Alice" }],
    });
  });

  it("returns the stub list in the order it was sent", async () => {
    const other = { id: "0192f0a0-0000-7000-8000-0000000000b1", user_display_name: "Bob" };
    const view = mount({
      signedIn: true,
      me: alice,
      users: [{ id: alice.id, user_display_name: "Alice" }, other],
    });
    await waitFor(() => expect(view.result.current.isSuccess).toBe(true));
    expect(view.result.current.data?.items.map((u) => u.user_display_name)).toEqual([
      "Alice",
      "Bob",
    ]);
  });

  it("surfaces the 401 of a signed-out caller as an error", async () => {
    const view = mount({ signedIn: false, me: alice });
    await waitFor(() => expect(view.result.current.isError).toBe(true));
    expect(view.result.current.error?.code).toBe("UNAUTHORIZED");
  });
});
