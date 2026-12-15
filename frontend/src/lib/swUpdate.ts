// An installed PWA resumed from the background neither registers nor navigates,
// so the browser never looks for a new service worker on its own: someone who
// keeps Afloat open could run an old build for days (#193). Look whenever the
// app comes back into view, and hourly while it stays open. Offline, or while
// a new worker is already installing, there is nothing to ask.
export const updateCheckIntervalMs = 60 * 60 * 1000;

export function checkForUpdatesOnResume(
  registration: { update(): Promise<unknown>; installing: ServiceWorker | null },
  doc: Document = document,
): () => void {
  const check = () => {
    if (registration.installing || !navigator.onLine) return;
    // A failed check is retried on the next resume; nothing to tell anyone.
    registration.update().catch(() => {});
  };
  const onVisible = () => {
    if (doc.visibilityState === "visible") check();
  };
  doc.addEventListener("visibilitychange", onVisible);
  const timer = setInterval(check, updateCheckIntervalMs);
  return () => {
    doc.removeEventListener("visibilitychange", onVisible);
    clearInterval(timer);
  };
}
