// What the Backup surface publishes in the contract's `x-afloat-backup-limits`
// (contract/openapi.yaml; a test fails when this drifts from it). The upload's
// cap counts the whole multipart body, framing included, so the UI compares
// the file with the cap the writer writes under, 32 MiB less 64 KiB: no
// Backup the app made is over it, and a file under it fits the body cap. The
// server's own 413 is a backstop only, since it can reach a browser as a
// closed connection (#321).
export const backupFileMaxBytes = 33488896;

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
