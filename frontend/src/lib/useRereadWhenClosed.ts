import { useEffect, useRef } from "react";
import { useQueryClient, type QueryKey } from "@tanstack/react-query";
import { isLostAnswer } from "@/api/client";
import { rereadAfterLost } from "@/api/queryClient";

// For a delete or a Put back, whose dialog goes away with its record: reading
// the list at once would close the dialog over the words that say the outcome is
// not known, so it is read when the dialog closes, as after a lost Restore
// (#416). Hands back what to call with the write's error.
export function useRereadWhenClosed(open: boolean, keys: readonly QueryKey[]) {
  const qc = useQueryClient();
  const showing = useRef(false);
  const owed = useRef(false);
  const read = useRef(keys);
  useEffect(() => {
    if (!open) return;
    const stale = read.current;
    showing.current = true;
    return () => {
      showing.current = false;
      if (!owed.current) return;
      owed.current = false;
      void rereadAfterLost(qc, stale);
    };
  }, [open, qc]);
  return (err: unknown) => {
    if (!isLostAnswer(err)) return;
    if (showing.current) owed.current = true;
    else void rereadAfterLost(qc, read.current);
  };
}
