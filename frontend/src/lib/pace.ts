import { formatMoney } from "@/lib/money";

// The pace sentence's words and amount, chosen from the server's Trajectory
// Variance as the Household will read it (#155 R8, PRD D3). The wire string is
// money at four decimals; the sentence is decided from what the one formatter
// would show, never from the raw sign alone, so a variance that shows as zero
// says "Even" and never "a Rp0 deficit". The amount is the magnitude,
// half-up and unabbreviated, with no sign character: the words carry the
// direction. Nothing is derived here: the sign of a figure the server owns
// picks a word.
export type Pace = { direction: "even" } | { direction: "surplus" | "deficit"; amount: string };

const PLAIN = /^(-?)(\d+)(?:\.(\d+))?$/;

/** Positive Trajectory Variance means less is spent than the target: a surplus.
 * Negative means more: a deficit. Null when the figure is not a plain
 * decimal, so the screen says nothing rather than a guess. */
export function paceOf(variance: string, currency: string, locale: string): Pace | null {
  const m = PLAIN.exec(variance);
  if (!m) return null;
  const amount = formatMoney(`${m[2]}${m[3] ? "." + m[3] : ""}`, currency, locale);
  // A currency symbol or code has no digit 1 to 9, so any one is the amount's.
  if (!/[1-9]/.test(amount)) return { direction: "even" };
  return { direction: m[1] === "-" ? "deficit" : "surplus", amount };
}

export type PaceDays = { direction: "even" } | { direction: "surplus" | "deficit"; days: string };

/** The pace in days, from the server's Buffer Days (four decimals, signed):
 * shown at one decimal, half away from zero, as the locale writes it, with no
 * sign character. The direction follows the money pace's rule: chosen from
 * what is shown, so 0.04 reads Even and never "a 0.0-day surplus". Formatting
 * only: the figure is the server's (ruled 29 Nov 2026, overruling #155 R7).
 * Null when the figure is not a plain decimal. */
export function paceDaysOf(bufferDays: string, locale: string): PaceDays | null {
  const m = PLAIN.exec(bufferDays);
  if (!m) return null;
  const frac = (m[3] ?? "").padEnd(4, "0");
  // Tenths, half away from zero: the whole part and the first decimal, plus
  // one when the rest is half a tenth or more.
  const tenths =
    BigInt(m[2]!) * 10n + BigInt(frac[0]!) + (Number(frac.slice(1, 4)) >= 500 ? 1n : 0n);
  if (tenths === 0n) return { direction: "even" };
  const days = new Intl.NumberFormat(locale, {
    minimumFractionDigits: 1,
    maximumFractionDigits: 1,
  }).format(Number(tenths) / 10);
  return { direction: m[1] === "-" ? "deficit" : "surplus", days };
}
