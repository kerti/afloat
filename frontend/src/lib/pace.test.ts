import { describe, expect, it } from "vitest";
import { paceDaysOf, paceOf } from "@/lib/pace";

describe("paceOf (#155 R8)", () => {
  it("reads a positive variance as a surplus, with the amount half-up and unsigned", () => {
    expect(paceOf("420000.0000", "IDR", "en-GB")).toEqual({
      direction: "surplus",
      amount: "Rp420,000",
    });
  });

  it("reads a negative variance as a deficit, with no sign in the amount", () => {
    expect(paceOf("-420000.0000", "IDR", "id-ID")).toEqual({
      direction: "deficit",
      amount: "Rp420.000",
    });
  });

  it("is even whenever the shown amount is zero, from either side", () => {
    for (const v of ["0", "0.0000", "-0.0000", "0.4999", "-0.4999", "0.0001", "-0.0001"]) {
      expect(paceOf(v, "IDR", "en-GB"), v).toEqual({ direction: "even" });
    }
  });

  it("is not even at the half, which rounds away from zero", () => {
    expect(paceOf("0.5", "IDR", "en-GB")).toEqual({ direction: "surplus", amount: "Rp1" });
    expect(paceOf("-0.5", "IDR", "en-GB")).toEqual({ direction: "deficit", amount: "Rp1" });
  });

  it("decides on the currency's own decimals, not the rupiah's", () => {
    expect(paceOf("0.0049", "USD", "en-GB")).toEqual({ direction: "even" });
    expect(paceOf("-0.005", "USD", "en-GB")).toEqual({
      direction: "deficit",
      amount: "USD 0.01",
    });
  });

  it("holds 16 integer digits exactly", () => {
    expect(paceOf("-9999999999999999.0000", "IDR", "en-GB")).toEqual({
      direction: "deficit",
      amount: "Rp9,999,999,999,999,999",
    });
  });

  it("says nothing for what is not a plain decimal", () => {
    for (const v of ["", "abc", "1e6", "+5", "--5", "1,000"]) {
      expect(paceOf(v, "IDR", "en-GB"), v).toBeNull();
    }
  });
});

describe("paceDaysOf (ruled 29 Nov 2026)", () => {
  it.each([
    ["9.3106", "surplus", "9.3"],
    ["-2.2500", "deficit", "2.3"],
    ["-2.2499", "deficit", "2.2"],
    ["0.0500", "surplus", "0.1"],
    ["-0.0500", "deficit", "0.1"],
    ["1.0000", "surplus", "1.0"],
    ["13.0000", "surplus", "13.0"],
    ["-1234.9500", "deficit", "1,235.0"],
  ])("reads %s as %s by %s days, half away from zero", (raw, direction, days) => {
    expect(paceDaysOf(raw, "en-GB")).toEqual({ direction, days });
  });

  it.each(["0.0000", "-0.0000", "0.0499", "-0.0499", "0"])(
    "reads %s as Even, chosen from what shows",
    (raw) => {
      expect(paceDaysOf(raw, "en-GB")).toEqual({ direction: "even" });
    },
  );

  it("writes the decimal as the locale does", () => {
    expect(paceDaysOf("-2.2500", "id-ID")).toEqual({ direction: "deficit", days: "2,3" });
  });

  it("says nothing for a figure that is not a plain decimal", () => {
    expect(paceDaysOf("1e3", "en-GB")).toBeNull();
    expect(paceDaysOf("", "en-GB")).toBeNull();
  });
});
