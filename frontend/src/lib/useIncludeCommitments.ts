import { useCallback, useSyncExternalStore } from "react";

// "Include Commitments" (#306): one boolean, per device, remembered in local
// storage under the same "afloat." prefix the appearance cache uses. No money
// and nothing sent to the server. It decides which series the line chart and
// the bar face draw; the dial, the Figures and the State never read it.
// Unticked is the default, and a stored value that is not "true" reads as
// unticked. Storage can throw (private mode, a full quota): the choice then
// lasts the session in memory, which is all a convenience needs.
const KEY = "afloat.includeCommitments";

const listeners = new Set<() => void>();
// What this session chose, for when storage will not keep it.
let session: boolean | null = null;

function read(): boolean {
  // A choice storage refused outranks what it still holds, or a stored "true"
  // whose write of "false" threw would keep the box ticked.
  if (session !== null) return session;
  try {
    const stored = window.localStorage.getItem(KEY);
    if (stored !== null) return stored === "true";
  } catch {
    // Unreadable and nothing chosen this session: unticked.
  }
  return false;
}

function subscribe(onChange: () => void) {
  listeners.add(onChange);
  // Another tab's tick moves this one, so two tabs never show two answers.
  const onStorage = (e: StorageEvent) => {
    if (e.key === KEY || e.key === null) onChange();
  };
  window.addEventListener("storage", onStorage);
  return () => {
    listeners.delete(onChange);
    window.removeEventListener("storage", onStorage);
  };
}

export function useIncludeCommitments(): [boolean, (include: boolean) => void] {
  const include = useSyncExternalStore(subscribe, read, () => false);
  const set = useCallback((next: boolean) => {
    try {
      window.localStorage.setItem(KEY, String(next));
      session = null;
    } catch {
      session = next;
    }
    listeners.forEach((l) => l());
  }, []);
  return [include, set];
}
