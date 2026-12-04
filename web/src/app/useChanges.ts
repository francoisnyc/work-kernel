import { useEffect, useRef, useState } from "react";
import type { Item } from "../gen/kernel/v1/kernel_pb";
import type { Api } from "./session";

// How many changes one answer may hold. A full page may have left out a
// change that concerns the page, so it counts as one.
export const CHANGES_PAGE = 100;
// The server holds a call this long when nothing changed (at most 30).
const WAIT_SECONDS = 25;
// After a failed call: wait, then start again from a new cursor.
const RETRY_MS = 5_000;

// useChanges long-polls ListChanges while the page is open and visible,
// and calls onChange when an answer holds a change `concerns` accepts (or
// a full page). The caller's own changes are left out (skip_own): its
// writes read the page again themselves.
//
// The cursor is taken before the page's first read: `ready` turns true
// once it is (or once that first call failed: the page is not held back).
// While the tab is hidden no call is made; when it is visible again the
// poll goes on from the saved cursor, so nothing is missed. After a
// failure it starts again from a new cursor and calls onChange, since
// changes in between are lost.
//
// Disabled (a customer: ListChanges refuses them), it does nothing and is
// ready at once.
export function useChanges(
  api: Api,
  parent: string,
  enabled: boolean,
  concerns: (item: Item) => boolean,
  onChange: () => void,
): { ready: boolean } {
  const [ready, setReady] = useState(!enabled);
  // The latest callbacks, without restarting the loop on every render.
  const concernsRef = useRef(concerns);
  const onChangeRef = useRef(onChange);
  concernsRef.current = concerns;
  onChangeRef.current = onChange;

  useEffect(() => {
    if (!enabled) return;
    let stopped = false;
    let running = false;
    let cursor = "";
    let first = true;
    const abort = new AbortController();
    const visible = () => document.visibilityState !== "hidden";
    const pause = (ms: number) =>
      new Promise<void>((resolve) => {
        const t = setTimeout(resolve, ms);
        abort.signal.addEventListener("abort", () => {
          clearTimeout(t);
          resolve();
        });
      });

    async function loop() {
      if (running) return;
      running = true;
      try {
        while (!stopped && visible()) {
          try {
            if (cursor === "") {
              const res = await api.listChanges({ parent, after: "", skipOwn: true }, { signal: abort.signal });
              if (stopped) return;
              cursor = res.next;
              if (first) setReady(true);
              else onChangeRef.current(); // after a failure: read what was missed
              first = false;
              continue;
            }
            const res = await api.listChanges(
              { parent, after: cursor, skipOwn: true, waitSeconds: WAIT_SECONDS, pageSize: CHANGES_PAGE },
              { signal: abort.signal },
            );
            if (stopped) return;
            cursor = res.next;
            const items = res.changes.flatMap((c) => (c.item ? [c.item] : []));
            if (res.changes.length >= CHANGES_PAGE || items.some((i) => concernsRef.current(i))) onChangeRef.current();
          } catch {
            if (stopped) return;
            if (first) setReady(true);
            first = false;
            cursor = "";
            await pause(RETRY_MS);
          }
        }
      } finally {
        running = false;
      }
    }

    const onVisibility = () => {
      if (visible()) void loop();
    };
    document.addEventListener("visibilitychange", onVisibility);
    void loop();
    return () => {
      stopped = true;
      abort.abort();
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [api, parent, enabled]);

  return { ready };
}
