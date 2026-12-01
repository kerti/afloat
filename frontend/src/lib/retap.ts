import { useEffect, useState } from "react";

// A tap on the tab already showing (Shell) refetches without navigating, so the
// screen under it hears nothing from the router. This tells it, by path.
const listeners = new Set<(path: string) => void>();

export function announceRetap(path: string) {
  for (const listen of listeners) listen(path);
}

/** How many times the tab at `path` has been tapped again while showing; a key
 * that changes on each one. */
export function useRetapCount(path: string): number {
  const [count, setCount] = useState(0);
  useEffect(() => {
    const listen = (tapped: string) => {
      if (tapped === path) setCount((c) => c + 1);
    };
    listeners.add(listen);
    return () => {
      listeners.delete(listen);
    };
  }, [path]);
  return count;
}
