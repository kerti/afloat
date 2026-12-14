import i18n from "i18next";
import { initReactI18next } from "react-i18next";
import enGB from "@/locales/en-GB.json";
import type { components } from "@/api/schema.gen";

export type Locale = components["schemas"]["Locale"];

// The contract's Locale enum, both real from day one (PRD N12a).
export const locales: readonly Locale[] = ["en-GB", "id-ID"];
export const defaultLocale: Locale = "en-GB";

// Before sign-in there is no User locale yet, so the browser's preference
// decides; after it, the User's own setting does (App.tsx).
export function browserLocale(languages: readonly string[] = navigator.languages): Locale {
  for (const lang of languages) {
    const lower = lang.toLowerCase();
    if (lower === "id" || lower.startsWith("id-")) return "id-ID";
    if (lower === "en" || lower.startsWith("en-")) return "en-GB";
  }
  return defaultLocale;
}

// en-GB is bundled, being the fallback; id-ID is a chunk fetched only when a
// screen is about to be shown in it. The bundle is added before the language
// is applied, so Indonesian never renders as English first.
export async function loadLocale(lng: string): Promise<void> {
  if (lng !== "id-ID" || i18n.hasResourceBundle(lng, "translation")) return;
  const { default: idID } = await import("@/locales/id-ID.json");
  i18n.addResourceBundle(lng, "translation", idID, true, true);
}

// The one way to switch language after boot.
export async function changeLocale(lng: string): Promise<void> {
  await loadLocale(lng);
  await i18n.changeLanguage(lng);
}

// Resolves once the starting language is ready, so main can render after it.
export async function initI18n(lng: Locale = browserLocale()): Promise<void> {
  // <html lang> follows the active locale, so a screen reader pronounces
  // id-ID copy as Indonesian rather than with en-GB rules.
  i18n.on("languageChanged", (next) => {
    document.documentElement.lang = next;
  });
  // Starts in en-GB, which is bundled, so init completes at once; the
  // language asked for is switched to once its bundle is in.
  void i18n.use(initReactI18next).init({
    resources: {
      "en-GB": { translation: enGB },
    },
    lng: defaultLocale,
    fallbackLng: defaultLocale,
    supportedLngs: locales,
    interpolation: { escapeValue: false },
    returnNull: false,
  });
  if (lng !== defaultLocale) await changeLocale(lng);
}

export { i18n };
