import { describe, expect, it } from "vitest";
import {
  formatDate,
  formatDateRange,
  formatInstant,
  formatWeekdayDate,
  previousDay,
  yearOf,
} from "./dates";

describe("formatDate", () => {
  it("is long style with the month in full", () => {
    expect(formatDate("2026-09-03", "en-GB")).toBe("3 September 2026");
    expect(formatDate("2026-08-17", "id-ID")).toBe("17 Agustus 2026");
    expect(formatDate("2026-11-01", "en-GB", false)).toBe("1 November");
  });

  it("knows month lengths and leap years", () => {
    expect(formatDate("2028-02-29", "en-GB")).toBe("29 February 2028");
    expect(formatDate("2026-02-29", "en-GB")).toBe("2026-02-29");
  });

  it("renders anything that is not a real date as given", () => {
    for (const bad of ["", "soon", "2026-13-01", "2026-00-10", "2026-04-31", "2026-9-3"]) {
      expect(formatDate(bad, "en-GB")).toBe(bad);
    }
  });

  it("abbreviates the month when asked, in both locales", () => {
    expect(formatDate("2026-08-17", "en-GB", true, true)).toBe("17 Aug 2026");
    expect(formatDate("2026-08-17", "id-ID", true, true)).toBe("17 Agu 2026");
    expect(formatDate("2026-05-01", "id-ID", false, true)).toBe("1 Mei");
    expect(formatDate("2026-10-31", "id-ID", true, true)).toBe("31 Okt 2026");
    expect(formatDate("2026-12-25", "id-ID", true, true)).toBe("25 Des 2026");
    expect(formatDateRange("2026-12-25", "2027-01-24", "en-GB", true)).toEqual({
      start: "25 Dec 2026",
      end: "24 Jan 2027",
    });
  });

  it("falls back to en-GB for a locale it does not know", () => {
    expect(formatDate("2026-09-03", "fr-FR")).toBe("3 September 2026");
  });
});

describe("formatDateRange", () => {
  it("says the year once when both ends share it", () => {
    expect(formatDateRange("2026-11-01", "2026-11-30", "en-GB")).toEqual({
      start: "1 November",
      end: "30 November 2026",
    });
  });

  it("says it twice across a year boundary", () => {
    expect(formatDateRange("2026-12-25", "2027-01-24", "en-GB")).toEqual({
      start: "25 December 2026",
      end: "24 January 2027",
    });
  });
});

describe("formatWeekdayDate", () => {
  it("names the weekday from the date's own parts, in both locales", () => {
    expect(formatWeekdayDate("2026-11-22", "en-GB")).toBe("Sunday, 22 November");
    expect(formatWeekdayDate("2026-11-22", "id-ID")).toBe("Minggu, 22 November");
    expect(formatWeekdayDate("2025-12-31", "en-GB", true)).toBe("Wednesday, 31 December 2025");
  });

  it("renders anything that is not a real date as given", () => {
    expect(formatWeekdayDate("soon", "en-GB")).toBe("soon");
  });
});

describe("previousDay and yearOf", () => {
  it("steps back over month and year ends", () => {
    expect(previousDay("2026-11-25")).toBe("2026-11-24");
    expect(previousDay("2026-03-01")).toBe("2026-02-28");
    expect(previousDay("2026-01-01")).toBe("2025-12-31");
    expect(previousDay("soon")).toBe("soon");
  });

  it("reads the year", () => {
    expect(yearOf("2026-11-25")).toBe("2026");
    expect(yearOf("soon")).toBeNull();
  });
});

describe("formatInstant", () => {
  it("reads the instant in the given zone, long date and 24 h time", () => {
    expect(formatInstant("2026-12-17T08:30:00Z", "en-GB", "Asia/Jakarta")).toBe(
      "17 December 2026, 15:30",
    );
    expect(formatInstant("2026-12-17T08:30:00Z", "id-ID", "Asia/Jakarta")).toBe(
      "17 Desember 2026, 15:30",
    );
  });

  it("carries the zone across midnight", () => {
    expect(formatInstant("2026-12-31T20:05:00Z", "en-GB", "Asia/Jakarta")).toBe(
      "1 January 2027, 03:05",
    );
    expect(formatInstant("2026-12-31T20:05:00Z", "en-GB", "America/New_York")).toBe(
      "31 December 2026, 15:05",
    );
  });

  it("reads an unknown zone as UTC and an unreadable instant as given", () => {
    expect(formatInstant("2026-12-17T08:30:00Z", "en-GB", "Nowhere/Land")).toBe(
      "17 December 2026, 08:30",
    );
    expect(formatInstant("soon", "en-GB", "UTC")).toBe("soon");
  });
});

describe("formatInstant across zones", () => {
  it("follows daylight saving: New York in July is UTC-4", () => {
    expect(formatInstant("2026-07-04T18:30:00Z", "en-GB", "America/New_York")).toBe(
      "4 July 2026, 14:30",
    );
  });

  it("handles a half-hour offset: Kolkata is UTC+5:30", () => {
    expect(formatInstant("2026-12-17T08:30:00Z", "en-GB", "Asia/Kolkata")).toBe(
      "17 December 2026, 14:00",
    );
  });
});
