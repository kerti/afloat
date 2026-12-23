import type { Backup, OffsiteBackup } from "@/api/client";

// What the Backup surface publishes in the contract's `x-afloat-backup-limits`
// (contract/openapi.yaml; a test fails when this drifts from it). The upload's
// cap counts the whole multipart body, framing included, so the UI compares
// the file with the cap the writer writes under, 32 MiB less 64 KiB: no
// Backup the app made is over it, and a file under it fits the body cap. The
// server's own 413 is a backstop only, since it can reach a browser as a
// closed connection (#321).
export const backupFileMaxBytes = 33488896;

// One row of the Backups list: a Backup on this server (its own `location`
// saying whether the destination holds it too), or one that only the
// destination holds (`offsite`: retention swept it here, or this is a rebuilt
// instance). `current_passphrase` is the destination's own answer and is there
// for the second kind only.
export type ListedBackup = {
  name: string;
  kind: Backup["kind"];
  taken_at: string;
  location: Backup["location"] | "offsite";
  current_passphrase?: boolean;
};

// The local rows, then those the destination holds that this server does not,
// newest first as the server sorts them (`taken_at`, then `name`).
export function mergeBackups(local: Backup[], offsite: OffsiteBackup[] = []): ListedBackup[] {
  const held = new Set(local.map((b) => b.name));
  const rows: ListedBackup[] = [
    ...local,
    ...offsite
      .filter((o) => !held.has(o.name))
      .map((o) => ({
        name: o.name,
        kind: o.kind,
        taken_at: o.taken_at,
        location: "offsite" as const,
        current_passphrase: o.current_passphrase,
      })),
  ];
  return rows.sort((a, b) =>
    a.taken_at === b.taken_at ? (a.name < b.name ? 1 : -1) : a.taken_at < b.taken_at ? 1 : -1,
  );
}

// How long the object URL lives after the click: iOS Safari starts the
// download later than the click returns, and a URL revoked first saves nothing.
const REVOKE_AFTER_MS = 30_000;

// Saves a Blob the browser way: a link with `download`, clicked once. A throw
// (no object URLs, a blocked click) is the caller's to show.
export function saveFile(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob);
  try {
    const link = document.createElement("a");
    link.href = url;
    link.download = name;
    link.click();
  } catch (e) {
    URL.revokeObjectURL(url);
    throw e;
  }
  setTimeout(() => URL.revokeObjectURL(url), REVOKE_AFTER_MS);
}

// The refusals that belong to the password field itself.
export const passwordCodes = new Set(["INVALID_CURRENT_PASSWORD", "TOO_MANY_ATTEMPTS"]);
