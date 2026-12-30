import type { TFunction } from "i18next";
import { isLostAnswer, type ApiError, type OffsiteCategory } from "./client";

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

// The mailer's own codes and the send's. A code that is not one of them (the
// set may grow) reads as the general failure.
const mailFailureReasons: ReadonlySet<string> = new Set([
  "dial",
  "timeout",
  "greeting",
  "starttls",
  "auth_unsupported",
  "auth",
  "mail_from",
  "rcpt",
  "data",
  "invalid_message",
  "canceled",
  "no_passphrase",
  "settings_unreadable",
  "backup_not_prepared",
  "unknown",
]);

// Why a mail failed, mid-sentence, worded once (`mail.failure.reason`).
export function mailFailureReason(t: TFunction, code: unknown): string {
  const known = typeof code === "string" && mailFailureReasons.has(code) ? code : "unknown";
  return t(`mail.failure.reason.${known}`);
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
    case "SEND_NOW_TOO_SOON":
      return err.retryAfterSeconds === undefined || err.retryAfterSeconds === 0
        ? t("errors.SEND_NOW_TOO_SOON_soon")
        : // In minutes, rounded up: the gap is the operator's, set in minutes.
          t("errors.SEND_NOW_TOO_SOON", { count: Math.ceil(err.retryAfterSeconds / 60) });
    case "SEND_NOW_FAILED":
      return t("errors.SEND_NOW_FAILED", { reason: mailFailureReason(t, err.args.reason) });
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

// The same for a write a person has to check before making it again (the Backup
// passphrase, off-site storage, the mail settings): however its answer was lost,
// it is not known to have failed (#425).
export function unsureErrorMessage(t: TFunction, err: ApiError): string {
  return isLostAnswer(err) ? t("errors.TIMEOUT") : errorMessage(t, err);
}

// The same for a file being opened to look at before a Restore: a write the
// server failed there is of its own copy, and no Backup was being made.
export function inspectErrorMessage(t: TFunction, err: ApiError): string {
  return err.code === "BACKUP_WRITE_FAILED"
    ? t("errors.BACKUP_WRITE_FAILED_inspect")
    : errorMessage(t, err);
}
