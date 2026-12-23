import type { TFunction } from "i18next";
import type { ApiError, OffsiteCategory } from "./client";

// Uruni's ten categories, `other` among them: each has its words in
// `offsite.category`, and `other` and anything unknown read as the general
// sentence.
const offsiteCategories: ReadonlySet<string> = new Set<OffsiteCategory>([
  "cannot_connect",
  "address_refused",
  "use_https",
  "access_denied",
  "bucket_missing",
  "wrong_region",
  "clock_skew",
  "not_found",
  "bad_passphrase",
  "other",
]);

// A category off the wire as one the client words, `other` for anything new.
export function offsiteCategory(c: unknown): OffsiteCategory {
  return typeof c === "string" && offsiteCategories.has(c) ? (c as OffsiteCategory) : "other";
}

// One place that turns an ApiError into the user's language. Codes, not
// messages, come off the wire (CLAUDE.md rule 7).
export function errorMessage(t: TFunction, err: ApiError): string {
  switch (err.code) {
    case "VALIDATION": {
      // A nested path ("allocations.0.allocation") is named by its last part.
      const field =
        typeof err.args.field === "string" ? err.args.field.replace(/^allocations\.\d+\./, "") : "";
      // fieldNames, not fields: fields are the form's capitalised labels, and
      // this name sits mid-sentence.
      return t("errors.VALIDATION", { field: t(`fieldNames.${field}`, { defaultValue: field }) });
    }
    case "TOO_MANY_ATTEMPTS":
      // Retry-After: 0 means "now", which no sentence about a wait reads well.
      return err.retryAfterSeconds === undefined || err.retryAfterSeconds === 0
        ? t("errors.TOO_MANY_ATTEMPTS_soon")
        : t("errors.TOO_MANY_ATTEMPTS", { count: err.retryAfterSeconds });
    case "WEAK_PASSWORD": {
      // The reason rides in args: `min` or `breached` (contract).
      const reason = err.args.reason === "breached" ? "breached" : "min";
      return t(`errors.WEAK_PASSWORD.${reason}`);
    }
    case "BACKUP_OFFSITE_UNREACHABLE": {
      // The reason rides in args, one of the contract's ten categories.
      const reason = offsiteCategory(err.args.reason);
      return reason === "other"
        ? t("errors.BACKUP_OFFSITE_UNREACHABLE")
        : t("errors.BACKUP_OFFSITE_UNREACHABLE_reason", {
            reason: t(`offsite.category.${reason}`),
          });
    }
    default:
      return t(`errors.${err.code}`);
  }
}
