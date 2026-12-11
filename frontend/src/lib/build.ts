// The build the header names, fixed by vite.config.ts: a release's
// AFLOAT_VERSION, else "dev" with the short commit.
export const appVersion: string = __APP_VERSION__;

// A build no release stamped. It marks itself loudly (ruled 11 Dec 2026), so a
// dev instance is never taken for the real one when an Expense is entered.
export function isDevVersion(version: string): boolean {
  return version === "dev" || version.startsWith("dev ");
}

export const isDevBuild = isDevVersion(appVersion);
