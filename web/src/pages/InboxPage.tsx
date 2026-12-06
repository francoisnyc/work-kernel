// The Inbox (track 1 item 5, step 4, PR 2; the Inbox for people, PR 2b):
// what waits on the person acting, and on each team they are in, as the
// kernel says it, in words.
//
// The page asks; it decides nothing about who may act:
//   - WhoAmI, once: the caller's roles, for the tabs;
//   - CountItems per tab: the number on the tab ("50+" when capped), a
//     team's queue only;
//   - SearchItems with waiting_on: the rows, oldest waiting first; on a
//     team's tab also its claimed rows (filter.claimed), "Being handled";
//   - each row's buttons are the Item's `moves`, as the server lists them
//     (the primary one, else the first, as the main button; the rest
//     behind More moves), each one TransitionItem; why a move is withheld
//     is the Item's `withheld`, in words;
//   - a row's panel (PR 2c, #/inbox?item=<id>): its fields, its moves, its
//     history (ListItemEvents, read only when unfolded);
//   - several rows at once: the bar offers what every selected row lists
//     (bulkMoves), one TransitionItem per row, one after another;
//   - keys on the list only (J, K, Enter, X, P), never on the window.
import { useEffect, useId, useRef, useState, type FormEvent, type KeyboardEvent, type ReactElement } from "react";
import { go, useHash } from "../app/router";
import { useSession } from "../app/session";
import {
  FieldType,
  ItemEventKind,
  TransitionOutcome,
  type Item,
  type ItemEvent,
  type Transition,
  type TransitionItemResponse,
  type Type,
} from "../gen/kernel/v1/kernel_pb";
import type { JsonObject } from "@bufbuild/protobuf";
import { refusalOf } from "../model/refusal";
import {
  bulkMoves,
  inboxKey,
  nextAfter,
  panelHash,
  panelOf,
  agentBadge,
  serviceBadge,
  serviceMark,
  agentLine,
  agentMark,
  agentWritten,
  askedLine,
  countLabel,
  dueInstant,
  dueOf,
  groupRows,
  holderLine,
  inboxCount,
  inboxSearch,
  inboxTabs,
  splitMoves,
  stateLabel,
  summaryLine,
  waitedLine,
  whyNot,
  whyYours,
  type InboxOrder,
  type InboxTab,
} from "../model/inbox";
import { incidentCount, incidentsTab } from "../model/opsincidents";
import { itemId, typeLabel } from "../model/typeinfo";
import { dayAndTime, fromNow, fullInstant } from "../model/when";
import { RefusalView } from "../ui/RefusalView";
import { TransitionPanel } from "../ui/TransitionPanel";
import { IncidentsTab } from "./IncidentsTab";

// The last move made from the inbox, said by the page: a row whose Item
// moved on leaves its list, or moves to another (a claim).
type Last = {
  name: string;
  title: string;
  move: string;
  outcome: string;
  reason: string;
};
type Count = { count: number; capped: boolean };
type Move = (it: Item, toState: string, fields: JsonObject, requestId: string) => Promise<TransitionItemResponse>;

// A customer's Inbox is the same page: they hold no role, so "Waiting on
// me" is their one tab, and it holds what was sent back to them (step 5).
export function InboxPage(): ReactElement {
  const session = useSession();
  const [roles, setRoles] = useState<string[]>();
  const [tabKey, setTabKey] = useState("me");
  const [order, setOrder] = useState<InboxOrder>("oldest");
  const [place, setPlace] = useState(""); // the applied place: an Item's name, or ""
  const [placeText, setPlaceText] = useState("");
  const [rows, setRows] = useState<Item[]>();
  const [next, setNext] = useState("");
  // A team tab's claimed rows ("Being handled") and their next page.
  const [held, setHeld] = useState<Item[]>([]);
  const [nextHeld, setNextHeld] = useState("");
  const [counts, setCounts] = useState<Record<string, Count>>({});
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<unknown>();
  const [last, setLast] = useState<Last>();
  const [tick, setTick] = useState(0);
  // Several rows at once: the selected rows' names, and the bar's last results.
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [results, setResults] = useState<string[]>([]);
  // The open panel's row, from the URL (#/inbox?item=<id>).
  const openId = panelOf(useHash());
  // The newest read wins: an older, slower answer is dropped.
  const reading = useRef(0);

  // The waiting tabs, then for ops the Incidents tab (the ops list).
  const tabs = [...inboxTabs(roles ?? [], session.types), ...incidentsTab(roles ?? [])];
  const tab: InboxTab = tabs.find((t) => t.key === tabKey) ?? tabs[0]!;
  const view = { parent: session.parent, tab, order, place };
  const team = tab.role !== undefined;

  useEffect(() => {
    session.api.whoAmI({}).then(
      (me) => setRoles(me.roles),
      (e) => setError(e),
    );
  }, [session]);

  async function readCounts(): Promise<void> {
    const got: Record<string, Count> = {};
    await Promise.all(
      tabs.map(async (t) => {
        const c = await session.api.countItems(
          t.incidents ? incidentCount(session.parent) : inboxCount({ parent: session.parent, tab: t, place }),
        );
        got[t.key] = { count: c.count, capped: c.capped };
      }),
    );
    setCounts(got);
  }

  // Reads the rows again; returns them in the order shown (undefined when
  // a newer read took over or the read failed).
  async function readRows(): Promise<Item[] | undefined> {
    const mine = ++reading.current;
    setLoading(true);
    try {
      const [res, claimed] = await Promise.all([
        session.api.searchItems(inboxSearch(view, { minSeq: session.minSeq })),
        team ? session.api.searchItems(inboxSearch({ ...view, claimed: true }, { minSeq: session.minSeq })) : undefined,
      ]);
      if (mine !== reading.current) return;
      setRows(res.items);
      setNext(res.nextPageToken);
      setHeld(claimed?.items ?? []);
      setNextHeld(claimed?.nextPageToken ?? "");
      setError(undefined);
      return inOrder(res.items, claimed?.items ?? []);
    } catch (e) {
      if (mine === reading.current) setError(e);
    } finally {
      if (mine === reading.current) setLoading(false);
    }
    return undefined;
  }

  // The rows in the order shown: Overdue, then Waiting; or a team tab's
  // queue, then its claimed rows.
  function inOrder(queue: Item[], claimed: Item[]): Item[] {
    if (team) return [...queue, ...claimed];
    const g = groupRows(queue, session.typeOf.bind(session), new Date());
    return [...g.overdue, ...g.waiting];
  }

  // The rows: read again when the tab, the order or the place changes.
  // The Incidents tab reads its own (IncidentsTab).
  useEffect(() => {
    if (roles === undefined || tab.incidents) return;
    void readRows();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [roles, tab.key, order, place, tick]);

  // The counts: one per tab, read again when the place changes.
  useEffect(() => {
    if (roles === undefined) return;
    readCounts().catch(setError);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [roles, place, tick]);

  // The next page of one section: the queue (or Waiting on me), or a team
  // tab's claimed rows.
  async function more(claimed: boolean) {
    const mine = ++reading.current;
    setLoading(true);
    try {
      const res = await session.api.searchItems(
        inboxSearch(claimed ? { ...view, claimed: true } : view, {
          pageToken: claimed ? nextHeld : next,
          minSeq: session.minSeq,
        }),
      );
      if (mine !== reading.current) return;
      if (claimed) {
        setHeld((old) => [...old, ...res.items]);
        setNextHeld(res.nextPageToken);
      } else {
        setRows((old) => [...(old ?? []), ...res.items]);
        setNext(res.nextPageToken);
      }
      setError(undefined);
    } catch (e) {
      if (mine === reading.current) setError(e);
    } finally {
      if (mine === reading.current) setLoading(false);
    }
  }

  function applyPlace(e: FormEvent) {
    e.preventDefault();
    setPlace(session.itemName(placeText));
  }

  const move: Move = async (it, toState, fields, requestId) => {
    const before = inOrder(rows ?? [], held).map((r) => r.name);
    // The line says this move's answer only: the last one's goes now.
    setLast(undefined);
    const res = await session.api.transitionItem({
      name: it.name,
      requestId,
      toState,
      fields,
      wait: { seconds: 5n },
    });
    session.wrote(res.commitSeq);
    const tr = session.typeOf(it.type)?.transitions.find((t) => t.fromState === it.state && t.toState === toState);
    setLast({
      name: it.name,
      title: session.titleOf(it),
      move: tr?.label || `Move to ${toState}`,
      outcome: TransitionOutcome[res.outcome],
      reason: res.reason,
    });
    // Read again before the answer is shown: an Item that moved on has
    // left the list by then, and the tabs' numbers follow.
    const [after] = await Promise.all([readRows(), readCounts()]);
    // A move from the open panel: the panel goes to the next row.
    if (after && itemId(it.name) === openId) {
      const next = nextAfter(
        before,
        after.map((r) => r.name),
        it.name,
      );
      go(panelHash(next ? itemId(next) : ""));
    }
    return res;
  };

  // The selection bar's move: one TransitionItem per selected row, one
  // after another; a result per row; the rows that failed stay selected.
  async function moveAll(rowsToMove: Item[], toState: string, label: string) {
    setLast(undefined);
    const lines: string[] = [];
    const failed = new Set<string>();
    for (const it of rowsToMove) {
      const title = session.titleOf(it);
      try {
        const res = await session.api.transitionItem({
          name: it.name,
          requestId: crypto.randomUUID(),
          toState,
          fields: {},
          wait: { seconds: 5n },
        });
        session.wrote(res.commitSeq);
        lines.push(`${title}: ${label}: ${TransitionOutcome[res.outcome]}${res.reason ? ` ${res.reason}` : ""}`);
        if (res.outcome !== TransitionOutcome.APPLIED) failed.add(it.name);
      } catch (e) {
        const r = refusalOf(e);
        lines.push(`${title}: ${r.reason || r.code}`);
        failed.add(it.name);
      }
      setResults([...lines]);
    }
    setSelected(failed);
    await Promise.all([readRows(), readCounts()]);
  }

  // Keys on the list (never on the window): J and K move between the rows'
  // titles, X selects the row, P makes its main move; Enter on a title
  // opens its panel as a click does.
  function onKey(e: KeyboardEvent<HTMLElement>) {
    const key = inboxKey(e);
    if (key === undefined || key === "open") return;
    const li = (e.target as HTMLElement).closest<HTMLElement>("li[data-row]");
    if (!li) return;
    const name = li.dataset.row!;
    const titles = [...e.currentTarget.querySelectorAll<HTMLAnchorElement>("a[data-row]")];
    const at = titles.findIndex((a) => a.dataset.row === name);
    e.preventDefault();
    if (key === "next") titles[Math.min(at + 1, titles.length - 1)]?.focus();
    else if (key === "prev") titles[Math.max(at - 1, 0)]?.focus();
    else if (key === "select") toggle(name);
    else if (key === "main") {
      const it = everything.find((r) => r.name === name);
      const main = it && splitMoves(session.typeOf(it.type), it).main;
      if (!it || !main) return;
      // A move that asks for fields is made in the panel, where it asks.
      if (main.required.length > 0) go(panelHash(itemId(it.name)));
      else void move(it, main.toState, {}, crypto.randomUUID()).catch(setError);
    }
  }

  function toggle(name: string) {
    setSelected((old) => {
      const s = new Set(old);
      if (s.has(name)) s.delete(name);
      else s.add(name);
      return s;
    });
  }

  function closePanel(name: string) {
    go(panelHash(""));
    document.querySelector<HTMLAnchorElement>(`a[data-row="${CSS.escape(name)}"]`)?.focus();
  }

  const now = new Date();
  const shown = rows ?? [];
  const everything = [...shown, ...held];
  const groups = groupRows(shown, session.typeOf.bind(session), now);
  const open = openId === "" ? undefined : everything.find((r) => itemId(r.name) === openId);
  // The selected rows, in the order they were selected (the bar moves them so).
  const chosen = [...selected].map((n) => everything.find((r) => r.name === n)).filter((r): r is Item => r !== undefined);
  const offered = bulkMoves(chosen, session.typeOf.bind(session));
  const section = (label: string, items: Item[]) =>
    items.length > 0 && (
      <>
        <h2>{label}</h2>
        <ul aria-label={label} className="items">
          {items.map((it) => (
            <Row
              key={it.name}
              item={it}
              tab={tab}
              now={now}
              onMove={move}
              selected={selected.has(it.name)}
              onSelect={() => toggle(it.name)}
            />
          ))}
        </ul>
      </>
    );
  return (
    <div className="inbox-page">
      <h1>Inbox</h1>
      <div role="tablist" aria-label="Queues" className="tabs">
        {tabs.map((t) => (
          <button key={t.key} type="button" role="tab" aria-selected={t.key === tab.key} onClick={() => setTabKey(t.key)}>
            {t.label} <span className="count">{countLabel(counts[t.key])}</span>
          </button>
        ))}
      </div>
      {tab.incidents ? (
        <IncidentsTab roles={roles ?? []} onChanged={() => void readCounts().catch(setError)} />
      ) : (
        <>
          <form className="inbox-controls" onSubmit={applyPlace}>
            <label htmlFor="inbox-order">Order</label>
            <select id="inbox-order" value={order} onChange={(e) => setOrder(e.target.value as InboxOrder)}>
              <option value="oldest">Oldest waiting first</option>
              <option value="newest">Newest waiting first</option>
            </select>
            <label htmlFor="inbox-place">Place</label>
            <input
              id="inbox-place"
              value={placeText}
              placeholder="an Item's name or ID; empty for anywhere"
              onChange={(e) => setPlaceText(e.target.value)}
            />
            <button type="submit" className="quiet">
              Apply
            </button>
            <button type="button" className="quiet" onClick={() => setTick((t) => t + 1)}>
              Refresh
            </button>
          </form>
          {error !== undefined && <RefusalView error={error} />}
          {last && (
            <p role="status" className={`outcome outcome-${last.outcome.toLowerCase()}`}>
              {last.title}: {last.move}: <strong>{last.outcome}</strong> {last.reason}
            </p>
          )}
          {rows !== undefined && everything.length === 0 && error === undefined && (
            <p className="hint">{tab.role === undefined ? "Nothing is waiting on you." : `Nothing is waiting on ${tab.label}.`}</p>
          )}
          {chosen.length > 0 && (
            <section aria-label="Selected rows" className="selection-bar">
              <span>{chosen.length} selected</span>
              {offered.map((t) => {
                const label = t.label || `Move to ${t.toState}`;
                return (
                  <button key={t.toState} type="button" onClick={() => void moveAll(chosen, t.toState, label)}>
                    {label} ({chosen.length})
                  </button>
                );
              })}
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
          <div className="inbox-body">
            <section aria-label="Inbox" aria-busy={loading} className={loading ? "inbox loading" : "inbox"} onKeyDown={onKey}>
              {team ? (
                <>
                  {section("Nobody has these yet", shown)}
                  {next !== "" && (
                    <p>
                      <button type="button" disabled={loading} onClick={() => void more(false)}>
                        More
                      </button>
                    </p>
                  )}
                  {section("Being handled", held)}
                  {nextHeld !== "" && (
                    <p>
                      <button type="button" disabled={loading} onClick={() => void more(true)}>
                        More being handled
                      </button>
                    </p>
                  )}
                </>
              ) : (
                <>
                  {section("Overdue", groups.overdue)}
                  {section("Waiting", groups.waiting)}
                  {next !== "" && (
                    <p>
                      <button type="button" disabled={loading} onClick={() => void more(false)}>
                        More
                      </button>
                    </p>
                  )}
                </>
              )}
              {everything.length > 0 && <p className="hint">Keys: J and K to move · Enter to open · X to select · P for the main move</p>}
            </section>
            {open && <Panel key={open.name} item={open} onMove={move} onClose={() => closePanel(open.name)} />}
          </div>
        </>
      )}
    </div>
  );
}

// One row, in words (the Inbox, the look: a card): its title, with its
// Type by label and its state beside it, and the agent's badge; who asked,
// why it is the caller's, how long it waited and when it is due; the
// Type's summary fields; who holds its claim and why a move is withheld,
// or that there is nothing for the caller; its main move, the one dark
// button, and the rest behind "⋯" (More actions).
function Row({
  item: it,
  tab,
  now,
  onMove,
  selected,
  onSelect,
}: {
  item: Item;
  tab: InboxTab;
  now: Date;
  onMove: Move;
  selected: boolean;
  onSelect: () => void;
}): ReactElement {
  const session = useSession();
  const type = session.typeOf(it.type);
  const me = session.user.principal;
  const { main, others } = splitMoves(type, it);
  const summary = summaryLine(type, it, session.nameOf);
  const due = dueOf(type, it, now);
  const yours = whyYours(tab, type, it, me);
  const about = [askedLine(it, me, session.nameOf), yours, waitedLine(type, it, now)].filter((s) => s !== "");
  const why = [holderLine(type, it, me, session.nameOf), ...whyNot(type, it, me, session.nameOf)].filter(
    (s, i, all) => s !== "" && all.indexOf(s) === i,
  );
  const make = (toState: string, fields: JsonObject, requestId: string) => onMove(it, toState, fields, requestId);
  const title = session.titleOf(it);
  // An agent's request (PR 3b): an agent created it or put it in its state.
  // Else a service's (Ask a person, step 4): a service asked.
  const mark = agentMark(it, me, session.nameOf);
  const service = mark ? undefined : serviceMark(it, session.nameOf);
  // Sent back to the reader: they answer on the Item's own page (a
  // customer replies there). Any other row without a move of theirs says
  // why, and its title opens it.
  const sentBack = yours === "sent back to you";
  if ((!type || !main) && !sentBack && why.length === 0) why.push("Nothing for you to do here");
  return (
    <li data-row={it.name} className="row">
      <input type="checkbox" aria-label={`Select ${title}`} checked={selected} onChange={onSelect} />{" "}
      {/* The title opens the row's panel (PR 2c); the panel links to the full page. */}
      <a
        href={panelHash(itemId(it.name))}
        data-row={it.name}
        className="row-title"
        onClick={(e) => {
          e.preventDefault();
          go(panelHash(itemId(it.name)));
        }}
      >
        {title}
      </a>{" "}
      <span className="kind">
        {typeLabel(type, session.types, it.type)} · {stateLabel(type, it.state)}
      </span>
      {mark && (
        <>
          {" "}
          <AgentBadge text={agentBadge(mark)} />
        </>
      )}
      {service && (
        <>
          {" "}
          <AgentBadge text={serviceBadge(service)} />
        </>
      )}
      <p className="meta">
        {about.join(" · ")}
        {due && (
          <>
            {" · "}
            <span className={due.overdue ? "due overdue" : "due"} title={fullInstant(dueInstant(type, it))}>
              {due.text}
            </span>
          </>
        )}
      </p>
      {summary.length > 0 && (
        <p className="summary">
          {summary.map((s, i) => (
            <span key={s}>
              {i > 0 && " · "}
              <span>{s}</span>
            </span>
          ))}
        </p>
      )}
      {why.length > 0 && (
        <p className="why-not">
          {why.map((s, i) => (
            <span key={s}>
              {i > 0 && " · "}
              <span>{s}</span>
            </span>
          ))}
        </p>
      )}
      {type && main ? (
        <RowMoves type={type} item={it} main={main} others={others} onTransition={make} />
      ) : (
        sentBack && (
          <p className="row-moves">
            <a href={`#/items/${itemId(it.name)}`}>Open it to answer</a>
          </p>
        )
      )}
    </li>
  );
}

// A row's moves: the main one, the one dark button; the others behind a
// "⋯" disclosure button labelled More actions (aria-expanded, real buttons
// inside). Escape, in it or on the button, closes it and puts focus back
// on the button.
function RowMoves({
  type,
  item: it,
  main,
  others,
  onTransition,
}: {
  type: Type;
  item: Item;
  main: Transition;
  others: Transition[];
  onTransition: (toState: string, fields: JsonObject, requestId: string) => Promise<TransitionItemResponse>;
}): ReactElement {
  const session = useSession();
  const [open, setOpen] = useState(false);
  const moresId = useId();
  const button = useRef<HTMLButtonElement>(null);
  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    if (e.key !== "Escape" || !open) return;
    e.preventDefault();
    e.stopPropagation();
    setOpen(false);
    button.current?.focus();
  }
  return (
    <div className="row-moves" onKeyDown={onKeyDown}>
      <TransitionPanel type={type} item={it} principals={session.principals} only={[main]} compact main={main.toState} onTransition={onTransition} />
      {others.length > 0 && (
        <div className="more">
          <button
            ref={button}
            type="button"
            className="more-button"
            aria-label="More actions"
            aria-expanded={open}
            aria-controls={moresId}
            onClick={() => setOpen((o) => !o)}
          >
            ⋯
          </button>
          <div id={moresId} className="more-moves" hidden={!open}>
            <TransitionPanel type={type} item={it} principals={session.principals} only={others} compact onTransition={onTransition} />
          </div>
        </div>
      )}
    </div>
  );
}

// "Agent request", with a small robot: the words carry the meaning; the
// icon and the colour only mark it.
function AgentBadge({ text }: { text: string }): ReactElement {
  return (
    <span className="agent-badge">
      <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true" focusable="false">
        <rect x="5" y="7" width="14" height="11" rx="3" />
        <path d="M12 3v4M9 12h.01M15 12h.01" />
      </svg>
      {text}
    </span>
  );
}

// A row's panel (PR 2c): its Type and state, every field with its label
// and help (read only), its moves (a required field asked for in place),
// its history folded, a link to the full page. Focus goes to its heading
// when it opens.
function Panel({ item: it, onMove, onClose }: { item: Item; onMove: Move; onClose: () => void }): ReactElement {
  const session = useSession();
  const headingId = useId();
  const heading = useRef<HTMLHeadingElement>(null);
  const [historyOpen, setHistoryOpen] = useState(false);
  const type = session.typeOf(it.type);
  const title = session.titleOf(it);
  useEffect(() => heading.current?.focus(), []);
  // An agent's request (PR 3b): who acted, and for whom; what the agent
  // wrote, from the history read now (any other panel reads it on unfold).
  const mark = agentMark(it, session.user.principal, session.nameOf);
  const service = mark ? undefined : serviceMark(it, session.nameOf);
  const marked = mark !== undefined;
  const [events, setEvents] = useState<ItemEvent[]>([]);
  useEffect(() => {
    if (!marked) return;
    session.api.listItemEvents({ parent: it.name, pageSize: 100 }).then(
      (res) => setEvents(res.events),
      () => setEvents([]),
    );
  }, [session, it.name, marked]);
  const written = mark ? agentWritten(type, it, events, session.nameOf) : [];
  const now = new Date();
  // A field's value in words: a person by name, an instant as the reader
  // says it ("today 6:43 pm · in 5 h") with the whole instant as a
  // tooltip, never raw.
  const show = (id: string, kind: FieldType): ReactElement | string => {
    const v = it.fields?.[id];
    if (v === undefined || v === null || v === "" || (Array.isArray(v) && v.length === 0)) return "not set";
    if (kind === FieldType.DATETIME && typeof v === "string" && dayAndTime(v, now) !== "") {
      return <span title={fullInstant(v)}>{`${dayAndTime(v, now)} · ${fromNow(v, now)}`}</span>;
    }
    const one = (x: unknown) => (kind === FieldType.PRINCIPAL && typeof x === "string" ? session.nameOf(x) : String(x));
    return Array.isArray(v) ? v.map(one).join(", ") : one(v);
  };
  // An agent's text once: while the box shows what the agent wrote, the
  // field list leaves those fields out.
  const inBox = new Set(written.map((w) => w.field));
  // The main move first, the one dark button; then the others, in the
  // server's order.
  const { main, others } = splitMoves(type, it);
  const moves = main ? [main, ...others] : [];
  return (
    <aside aria-labelledby={headingId} className="inbox-panel">
      <h2 id={headingId} ref={heading} tabIndex={-1}>
        {title}
      </h2>
      <p className="kind">
        {mark && (
          <>
            <AgentBadge text="Agent request" />{" "}
          </>
        )}
        {service && (
          <>
            <AgentBadge text={serviceBadge(service)} />{" "}
          </>
        )}
        {typeLabel(type, session.types, it.type)} · {stateLabel(type, it.state)}
      </p>
      {mark && <p className="agent-line">{agentLine(mark)}</p>}
      {written.length > 0 && (
        <section aria-label="What the agent wrote" className="agent-wrote">
          <h3>What the agent wrote</h3>
          <p className="warning">Written by an agent. Check it before you decide.</p>
          <ul>
            {written.map((w) => (
              <li key={w.field}>
                {/* A text node only: React escapes it, and nothing parses it. */}
                <span className="label">{w.label}</span>: <span className="agent-text">{w.value}</span>
              </li>
            ))}
          </ul>
        </section>
      )}
      <ul aria-label="Fields" className="panel-fields">
        {(type?.fields ?? [])
          .filter((f) => !inBox.has(f.id))
          .map((f) => (
            <li key={f.id}>
              <span className="label">{f.label || f.id}</span>: <span>{show(f.id, f.type)}</span>
              {f.help && <span className="help"> {f.help}</span>}
            </li>
          ))}
      </ul>
      {type && moves.length > 0 && (
        <div role="group" aria-label="Moves" className="panel-moves">
          <TransitionPanel
            type={type}
            item={it}
            principals={session.principals}
            only={moves}
            compact
            main={main?.toState}
            onTransition={(toState, fields, requestId) => onMove(it, toState, fields, requestId)}
          />
        </div>
      )}
      <details onToggle={(e) => setHistoryOpen(e.currentTarget.open)}>
        <summary>History</summary>
        {historyOpen && <PanelHistory name={it.name} />}
      </details>
      <p>
        <a href={`#/items/${itemId(it.name)}`}>Open the full page</a>{" "}
        <button type="button" className="quiet" onClick={onClose}>
          Close
        </button>
      </p>
    </aside>
  );
}

// The panel's history: read when unfolded, oldest first.
function PanelHistory({ name }: { name: string }): ReactElement {
  const session = useSession();
  const [events, setEvents] = useState<ItemEvent[]>([]);
  const [error, setError] = useState<unknown>();
  useEffect(() => {
    session.api.listItemEvents({ parent: name, pageSize: 100 }).then(
      (res) => setEvents(res.events),
      (e) => setError(e),
    );
  }, [session, name]);
  return (
    <>
      {error !== undefined && <RefusalView error={error} />}
      <ol aria-label="History" className="timeline">
        {events.map((e) => (
          <li key={e.name}>
            #{String(e.itemSeq)} {ItemEventKind[e.kind].toLowerCase()} by {session.nameOf(e.actor)}
            {e.onBehalfOf !== "" && ` for ${session.nameOf(e.onBehalfOf)}`}
          </li>
        ))}
      </ol>
    </>
  );
}
