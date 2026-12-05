import { useCallback, useEffect, useRef } from "react";

// How often a customer's visible page reads itself again.
export const REREAD_MS = 20_000;
// How long after the customer's own write the page reads once more, so
// what a reaction did meanwhile is shown.
export const AFTER_WRITE_MS = 2_000;

// useRereads is how a customer's item page catches up: ListChanges refuses
// customers (its commit_seq and cursor count everybody's writes), so the
// page reads itself again with the reads Refresh makes, and learns nothing
// Refresh would not show.
//
// While the page is visible, onRead is called 20 s after the last read.
// While the tab is hidden nothing is called; visible again, onRead is
// called at once if the last read is 20 s old or more, else 20 s after
// it. afterWrite() (the customer's own write, which reads the page
// itself) counts as a read and asks for one more read about 2 s later.
//
// Disabled (anyone but a customer: they hear changes through
// ListChanges), it does nothing.
export function useRereads(enabled: boolean, onRead: () => void): { afterWrite: () => void } {
  const onReadRef = useRef(onRead);
  onReadRef.current = onRead;
  // Set by the effect while enabled: what afterWrite does.
  const wroteRef = useRef<() => void>(() => {});

  useEffect(() => {
    if (!enabled) return;
    let last = Date.now(); // the page's first read
    let timer: ReturnType<typeof setTimeout> | undefined;
    let soon: ReturnType<typeof setTimeout> | undefined;
    const visible = () => document.visibilityState !== "hidden";

    const read = () => {
      last = Date.now();
      onReadRef.current();
      plan();
    };
    // The next periodic read: 20 s after the last one, only while visible.
    function plan() {
      clearTimeout(timer);
      timer = undefined;
      if (!visible()) return;
      timer = setTimeout(read, Math.max(0, last + REREAD_MS - Date.now()));
    }

    wroteRef.current = () => {
      last = Date.now();
      plan();
      clearTimeout(soon);
      soon = setTimeout(() => {
        soon = undefined;
        if (visible()) read();
      }, AFTER_WRITE_MS);
    };

    const onVisibility = () => plan();
    document.addEventListener("visibilitychange", onVisibility);
    plan();
    return () => {
      clearTimeout(timer);
      clearTimeout(soon);
      wroteRef.current = () => {};
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [enabled]);

  const afterWrite = useCallback(() => wroteRef.current(), []);
  return { afterWrite };
}
