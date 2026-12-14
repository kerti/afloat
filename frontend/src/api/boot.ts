import type { QueryClient } from "@tanstack/react-query";
import { dashboardQueryOptions, meQueryOptions } from "./queries";
import { periodParam, routes } from "@/lib/routes";

// Starts the two reads the first screen needs while React is still mounting,
// instead of /api/me first and the dashboard only after it. The same options
// the hooks use, so the hooks join these requests rather than repeat them.
// prefetchQuery never throws: a 401 is an answer to /me and a failure of the
// dashboard is retried by the screen that mounts on it. The dashboard is
// started only where Home is, for the Period the URL names. Nothing is
// persisted across launches (PRD N14).
export function prefetchBoot(qc: QueryClient, loc: Pick<Location, "pathname" | "search">): void {
  void qc.prefetchQuery(meQueryOptions);
  if (loc.pathname !== routes.home) return;
  const period = new URLSearchParams(loc.search).get(periodParam);
  void qc.prefetchQuery({ ...dashboardQueryOptions(period), retry: false });
}
