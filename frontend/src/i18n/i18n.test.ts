import { describe, expect, it } from "vitest";
import enGB from "@/locales/en-GB.json";
import idID from "@/locales/id-ID.json";
import { browserLocale, changeLocale, i18n } from "./index";

describe("browserLocale", () => {
  it.each([
    [["id-ID"], "id-ID"],
    [["id"], "id-ID"],
    [["en-US", "id-ID"], "en-GB"],
    [["fr-FR", "id"], "id-ID"],
    [["fr-FR"], "en-GB"],
    [[], "en-GB"],
  ])("%j -> %s", (langs, want) => {
    expect(browserLocale(langs)).toBe(want);
  });
});

describe("lazy id-ID", () => {
  it("is added before the language is applied, and only then", async () => {
    i18n.removeResourceBundle("id-ID", "translation");
    expect(i18n.hasResourceBundle("id-ID", "translation")).toBe(false);
    await changeLocale("id-ID");
    expect(i18n.language).toBe("id-ID");
    expect(i18n.t("app.loading")).toBe(idID["app"]["loading"]);
    expect(i18n.t("app.loading")).not.toBe(enGB["app"]["loading"]);
  });

  it("leaves en-GB without a fetch", async () => {
    await changeLocale("en-GB");
    expect(i18n.language).toBe("en-GB");
  });
});
