// The Inbox's Incidents tab (docs/design.md, "Ops list of open incidents,
// as built"), for those who hold ops: the Items with an action hook that
// gave up, as the kernel lists them.
//
// The tab asks; it decides nothing about who may act:
//   - SearchItems with filter.incident (and a hook when one is chosen),
//     oldest incident first (incident_opened) or newest, a page of 50; read
//     when the tab opens, on Refresh, and after every write, with its
//     commit_seq as min_seq;
//   - each row's incidents come with it (Item.incidents); each has the item
//     page's banner: Retry (RetryIncident), Skip with a reason
//     (SkipIncident), one row at a time;
//   - several rows at once: the bar's Retry (n), one RetryIncident per open
//     incident of the selected rows, each with its own key, one after
//     another, a result per incident; no bulk Skip.
// The tab's number is the Inbox page's (CountItems, any hook); onChanged
// asks it to read the number again.
import { useEffect, useRef, useState, type ReactElement } from "react";
import { useSession } from "../app/session";
import type { Incident, Item } from "../gen/kernel/v1/kernel_pb";
import { stateLabel } from "../model/inbox";
import { offersSkip } from "../model/incidents";
import { hasOpen, hookChoices, incidentSearch, openedLine, retryLine, retryTargets, type IncidentOrder } from "../model/opsincidents";
import { itemId, typeLabel } from "../model/typeinfo";
import { IncidentBanner } from "../ui/IncidentBanner";
import { RefusalView } from "../ui/RefusalView";

export function IncidentsTab({ roles, onChanged }: { roles: readonly string[]; onChanged: () => void }): ReactElement {
  const session = useSession();
  const [order, setOrder] = useState<IncidentOrder>("oldest");
  const [hook, setHook] = useState("");
  const [rows, setRows] = useState<Item[]>();
  const [next, setNext] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<unknown>();
  // Every row read since the tab opened: the hook filter's choices.
  const [seen, setSeen] = useState<Item[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [results, setResults] = useState<string[]>([]);
  // The newest read wins: an older, slower answer is dropped.
  const reading = useRef(0);
  const view = { parent: session.parent, order, hook };

  async function read(): Promise<void> {
    const mine = ++reading.current;
    setLoading(true);
    try {
      const res = await session.api.searchItems(incidentSearch(view, { minSeq: session.minSeq }));
      if (mine !== reading.current) return;
      setRows(res.items);
      setNext(res.nextPageToken);
      setSeen((old) => [...old, ...res.items]);
      setError(undefined);
    } catch (e) {
      if (mine === reading.current) setError(e);
    } finally {
      if (mine === reading.current) setLoading(false);
    }
  }

  useEffect(() => {
    void read();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [order, hook]);

  async function more(): Promise<void> {
    const mine = ++reading.current;
    setLoading(true);
    try {
      const res = await session.api.searchItems(incidentSearch(view, { pageToken: next, minSeq: session.minSeq }));
      if (mine !== reading.current) return;
      setRows((old) => [...(old ?? []), ...res.items]);
      setNext(res.nextPageToken);
      setSeen((old) => [...old, ...res.items]);
      setError(undefined);
    } catch (e) {
      if (mine === reading.current) setError(e);
    } finally {
      if (mine === reading.current) setLoading(false);
    }
  }

  // After a write, a refusal included: the rows and the tab's number.
  async function reread(): Promise<void> {
    onChanged();
    await read();
  }

  // One incident's move from its banner. No etag: the incident's own
  // status guards it.
  async function retry(incident: Incident): Promise<void> {
    try {
      const res = await session.api.retryIncident({ name: incident.name, requestId: crypto.randomUUID() });
      session.wrote(res.commitSeq);
    } finally {
      void reread();
    }
  }

  async function skip(incident: Incident, reason: Parameters<typeof session.api.skipIncident>[0]["reason"]): Promise<void> {
    try {
      const res = await session.api.skipIncident({ name: incident.name, requestId: crypto.randomUUID(), reason });
      session.wrote(res.commitSeq);
    } finally {
      void reread();
    }
  }

  // The bar's Retry: one RetryIncident per open incident, one after
  // another; a line per incident; the rows that failed stay selected.
  async function retryAll(items: Item[]): Promise<void> {
    const lines: string[] = [];
    const failed = new Set<string>();
    for (const { item: it, incident } of retryTargets(items)) {
      const title = session.titleOf(it);
      try {
        const res = await session.api.retryIncident({ name: incident.name, requestId: crypto.randomUUID() });
        session.wrote(res.commitSeq);
        lines.push(retryLine(title, incident));
      } catch (e) {
        lines.push(retryLine(title, incident, e));
        failed.add(it.name);
      }
      setResults([...lines]);
    }
    setSelected(failed);
    await reread();
  }

  function toggle(name: string) {
    setSelected((old) => {
      const s = new Set(old);
      if (s.has(name)) s.delete(name);
      else s.add(name);
      return s;
    });
  }

  const shown = rows ?? [];
  // The selected rows, in the order they were selected (the bar retries them so).
  const chosen = [...selected].map((n) => shown.find((r) => r.name === n)).filter((r): r is Item => r !== undefined);
  const targets = retryTargets(chosen);
  const canSkip = offersSkip(roles);
  const now = new Date();
  return (
    <>
      <form className="inbox-controls" onSubmit={(e) => e.preventDefault()}>
        <label htmlFor="incident-order">Order</label>
        <select id="incident-order" value={order} onChange={(e) => setOrder(e.target.value as IncidentOrder)}>
          <option value="oldest">Oldest incident first</option>
          <option value="newest">Newest incident first</option>
        </select>
        <label htmlFor="incident-hook">Action</label>
        <select id="incident-hook" value={hook} onChange={(e) => setHook(e.target.value)}>
          <option value="">Any action</option>
          {hookChoices(seen, hook).map((c) => (
            <option key={c.hook} value={c.hook}>
              {c.label}
            </option>
          ))}
        </select>
        <button type="button" className="quiet" onClick={() => void read()}>
          Refresh
        </button>
      </form>
      {error !== undefined && <RefusalView error={error} />}
      {rows !== undefined && shown.length === 0 && error === undefined && <p className="hint">No action is stuck.</p>}
      {chosen.length > 0 && (
        <section aria-label="Selected rows" className="selection-bar">
          <span>{chosen.length} selected</span>
          {targets.length > 0 && (
            <button type="button" onClick={() => void retryAll(chosen)}>
              Retry ({targets.length})
            </button>
          )}
          <button type="button" className="quiet" onClick={() => setSelected(new Set())}>
            Clear
          </button>
        </section>
      )}
      {results.length > 0 && (
        <ul aria-label="Results" className="results">
          {results.map((r, i) => (
            <li key={i}>{r}</li>
          ))}
        </ul>
      )}
      <section aria-label="Inbox" aria-busy={loading} className={loading ? "inbox loading" : "inbox"}>
        {shown.length > 0 && (
          <ul aria-label="Incidents" className="items">
            {shown.map((it) => {
              const title = session.titleOf(it);
              const type = session.typeOf(it.type);
              return (
                <li key={it.name} data-row={it.name} className="row">
                  {hasOpen(it) && (
                    <>
                      <input type="checkbox" aria-label={`Select ${title}`} checked={selected.has(it.name)} onChange={() => toggle(it.name)} />{" "}
                    </>
                  )}
                  <a href={`#/items/${itemId(it.name)}`} className="row-title">
                    {title}
                  </a>{" "}
                  <span className="kind">
                    {typeLabel(type, session.types, it.type)} · {stateLabel(type, it.state)}
                  </span>
                  {it.incidents.map((incident) => (
                    <div key={incident.name}>
                      <IncidentBanner
                        incident={incident}
                        canSkip={canSkip}
                        onRetry={() => retry(incident)}
                        onSkip={(reason) => skip(incident, reason)}
                      />
                      <p className="meta">{openedLine(incident, now)}</p>
                    </div>
                  ))}
                </li>
              );
            })}
          </ul>
        )}
        {next !== "" && (
          <p>
            <button type="button" disabled={loading} onClick={() => void more()}>
              More
            </button>
          </p>
        )}
      </section>
    </>
  );
}
