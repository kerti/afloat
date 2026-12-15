import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { server } from "@/test/server";
import { createQueryClient } from "./queryClient";
import { prefetchBoot } from "./boot";
import { dashboardPeriodKey, meKey } from "./queries";

describe("prefetchBoot", () => {
  it("starts /me and the dashboard together on Home, under the hooks' keys", async () => {
    const seen: string[] = [];
    server.use(
      http.get("/api/me", () => {
        seen.push("me");
        return HttpResponse.json({ error: { code: "UNAUTHORIZED" } }, { status: 401 });
      }),
      http.get("/api/dashboard", ({ request }) => {
        seen.push(`dashboard${new URL(request.url).search}`);
        return HttpResponse.json({ error: { code: "UNAUTHORIZED" } }, { status: 401 });
      }),
    );
    const qc = createQueryClient();
    prefetchBoot(qc, { pathname: "/", search: "?period=2026-11" });
    expect(qc.isFetching()).toBe(2);
    await new Promise((r) => setTimeout(r, 100));
    expect(seen.sort()).toEqual(["dashboard?period=2026-11", "me"]);
    // A 401 is /me's answer (null), not an error, and nothing throws.
    expect(qc.getQueryData(meKey)).toBeNull();
    expect(qc.getQueryState(dashboardPeriodKey("2026-11"))?.status).toBe("error");
  });

  it("leaves the dashboard alone off Home", async () => {
    server.use(http.get("/api/me", () => HttpResponse.json(null, { status: 401 })));
    const qc = createQueryClient();
    prefetchBoot(qc, { pathname: "/login", search: "" });
    expect(qc.isFetching()).toBe(1);
    await new Promise((r) => setTimeout(r, 50));
  });
});
