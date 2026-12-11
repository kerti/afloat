import { describe, expect, it } from "vitest";
import { isDevVersion } from "@/lib/build";

describe("isDevVersion", () => {
  it("marks an unstamped build", () => {
    expect(isDevVersion("dev")).toBe(true);
    expect(isDevVersion("dev (2acb391)")).toBe(true);
  });

  it("never marks a release", () => {
    expect(isDevVersion("v0.1.0-alpha.2")).toBe(false);
    expect(isDevVersion("ci-0.0.0")).toBe(false);
    expect(isDevVersion("devious")).toBe(false);
  });
});
