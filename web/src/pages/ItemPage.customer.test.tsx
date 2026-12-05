// A customer's item page catches up too (the customer page refresh step,
// 2026-12-04), against a fake kernel and fake timers.
//
// ListChanges refuses customers (it would show them commit_seq and a
// cursor that count everybody's writes), so a customer's page never calls
// it. Instead, while the page is open and visible, it reads itself again
// every 20 s, with the reads Refresh makes (the Item, its contained Items,
// its history): it learns nothing Refresh would not show. While the tab is
// hidden it reads nothing; visible again, it reads at once if its last
// read is 20 s old or more. After the customer's own write it reads once
// more about 2 s later, so what a reaction did meanwhile is shown.
//
// "updated HH:MM:SS" appears next to Refresh when such a read found
// something changed. The form rule of the item page holds: a read rebuilds
// the form only when the user has not edited it; otherwise what they typed
// stays and the form says the Item changed.
//
// Anyone else keeps the ListChanges path and reads nothing on a timer.
import { create } from "@bufbuild/protobuf";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { Session, SessionProvider, type Api } from "../app/session";
import {
  FieldType,
  GetItemResponseSchema,
  ListChangesResponseSchema,
  ListItemEventsResponseSchema,
  ListItemsResponseSchema,
  StateCategory,
  TransitionItemResponseSchema,
  TransitionOutcome,
  TypeSchema,
  type Item,
} from "../gen/kernel/v1/kernel_pb";
import { customerView } from "../model/customers";
import { itemId } from "../model/typeinfo";
import { item, itemName, refusal, story, typeName } from "../test/fixtures";
import { ItemPage } from "./ItemPage";

const HERE = itemName(1); // the customer's request
const PORTAL = itemName(3); // the portal it was opened in
const REPLY = itemName(5); // a reply someone else writes inside it

// A request as a customer meets it (customerView): its title only, and
// the moves whose allowed names creator.
const request = customerView(
  create(TypeSchema, {
    name: typeName("request"),
    typeId: "request",
    version: 1,
    initialState: "new",
    fields: [
      { id: "f_title", type: FieldType.STRING },
      { id: "f_internal", type: FieldType.STRING },
    ],
    states: [
      { id: "new", category: StateCategory.TODO },
      { id: "waiting", category: StateCategory.ACTIVE },
      { id: "open", category: StateCategory.ACTIVE },
      { id: "resolved", category: StateCategory.DONE },
    ],
    transitions: [
      { fromState: "new", toState: "open", allowed: ["role:desk_agent"] },
      { fromState: "waiting", toState: "open", allowed: ["creator"] },
      { fromState: "open", toState: "resolved", allowed: ["role:desk_agent"] },
    ],
    customerFields: ["f_title"],
  }),
);

function theRequest(init: { state?: string; fields?: Record<string, string> } = {}): Item {
  // A customer gets no etag.
  return item({
    name: HERE,
    type: request.name,
    state: "waiting",
    etag: "",
    creator: "customer:kim",
    container: PORTAL,
    fields: { f_title: "Cannot log in" },
    ...init,
  });
}

const reply = (title: string) => item({ name: REPLY, type: story.name, state: "todo", container: HERE, fields: { f_summary: title } });

// A fake kernel: `db` holds the Items as they are now, `children` what
// HERE contains. Every read answers at once; ListChanges never does.
function kernel() {
  const db = new Map<string, Item>([
    [HERE, theRequest()],
    [PORTAL, item({ name: PORTAL, type: story.name, state: "todo", fields: { f_summary: "Help desk" } })],
  ]);
  const children: Item[] = [];
  const getItem = vi.fn(async ({ name }: { name: string }) => {
    const found = db.get(name);
    if (!found) throw refusal(5, "NOT_FOUND");
    return create(GetItemResponseSchema, { item: found });
  });
  const listItems = vi.fn(async () => create(ListItemsResponseSchema, { items: [...children] }));
  const listItemEvents = vi.fn(async () => create(ListItemEventsResponseSchema, { events: [] }));
  const transitionItem = vi.fn(async ({ toState }: { toState: string }) => {
    db.set(HERE, item({ ...db.get(HERE)!, state: toState }));
    return create(TransitionItemResponseSchema, { outcome: TransitionOutcome.APPLIED });
  });
  const listChanges = vi.fn((_req: unknown) => new Promise(() => {}));
  return {
    db,
    children,
    getItem,
    listItems,
    listItemEvents,
    transitionItem,
    listChanges,
    api: { getItem, listItems, listItemEvents, transitionItem, listChanges },
  };
}

function show(k: ReturnType<typeof kernel>, principal = "customer:kim") {
  const user = { name: principal.split(":")[1]!, token: "t", principal, namespace: "acme", roles: [] };
  const session = new Session(user, k.api as unknown as Api, [request, story], ["user:sam", "customer:kim"]);
  return render(
    <SessionProvider value={session}>
      <ItemPage id={itemId(HERE)} />
    </SessionProvider>,
  );
}

const readsOf = (k: ReturnType<typeof kernel>, name: string) => k.getItem.mock.calls.filter(([r]) => r.name === name).length;
const region = (name: string) => screen.getByRole("region", { name });
const cue = /updated \d\d:\d\d:\d\d/;

// Moves the fake clock on and lets the reads it starts finish.
async function wait(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

// The page is open: the first read done.
async function opened(k: ReturnType<typeof kernel>) {
  expect(await screen.findByRole("heading", { name: "Cannot log in" })).toBeInTheDocument();
  await waitFor(() => expect(k.listItemEvents).toHaveBeenCalledTimes(1));
  expect(readsOf(k, HERE)).toBe(1);
}

function setVisibility(state: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
  Object.defineProperty(document, "hidden", { value: state === "hidden", configurable: true });
  document.dispatchEvent(new Event("visibilitychange"));
}

beforeEach(() => {
  // Real time moves the fake clock too, so testing-library's waitFor works.
  vi.useFakeTimers({ shouldAdvanceTime: true });
});

afterEach(() => {
  setVisibility("visible");
  vi.useRealTimers();
});

const user = () => userEvent.setup({ advanceTimers: vi.advanceTimersByTime });

// --- Every 20 s while visible ---

test("a customer's visible page reads itself again after 20 s, and shows what changed and when", async () => {
  const k = kernel();
  show(k);
  await opened(k);

  // Staff moved it meanwhile.
  k.db.set(HERE, theRequest({ state: "open" }));
  await wait(18_000);
  expect(readsOf(k, HERE)).toBe(1); // not yet
  expect(screen.getByTestId("item-state")).toHaveTextContent("waiting");

  await wait(3_000);
  await waitFor(() => expect(screen.getByTestId("item-state")).toHaveTextContent("open"));
  // The reads Refresh makes: the Item, its contained Items, its history.
  expect(readsOf(k, HERE)).toBe(2);
  await waitFor(() => expect(k.listItems).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(k.listItemEvents).toHaveBeenCalledTimes(2));
  expect(screen.getByText(cue)).toBeInTheDocument();
});

test("a reply written inside the customer's request is listed without a Refresh", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  expect(region("Contained Items")).not.toHaveTextContent("We are on it");

  const r = reply("We are on it");
  k.db.set(REPLY, r);
  k.children.push(r);
  await wait(21_000);

  await waitFor(() => expect(region("Contained Items")).toHaveTextContent("We are on it"));
  expect(screen.getByText(cue)).toBeInTheDocument();
});

test("it goes on reading every 20 s; when nothing changed it shows no cue", async () => {
  const k = kernel();
  show(k);
  await opened(k);

  await wait(21_000);
  await waitFor(() => expect(readsOf(k, HERE)).toBe(2));
  await wait(20_000);
  await waitFor(() => expect(readsOf(k, HERE)).toBe(3));
  expect(screen.getByTestId("item-state")).toHaveTextContent("waiting");
  expect(screen.queryByText(cue)).not.toBeInTheDocument();
});

test("a customer's page never calls ListChanges, however long it stays open", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  await wait(65_000);
  await waitFor(() => expect(readsOf(k, HERE)).toBeGreaterThanOrEqual(4));
  expect(k.listChanges).not.toHaveBeenCalled();
});

// --- Hidden and visible again ---

test("hidden: no reads at all; visible again after more than 20 s: it reads at once", async () => {
  const k = kernel();
  show(k);
  await opened(k);

  setVisibility("hidden");
  await wait(60_000);
  expect(readsOf(k, HERE)).toBe(1);
  expect(k.listItems).toHaveBeenCalledTimes(1);
  expect(k.listItemEvents).toHaveBeenCalledTimes(1);

  // Meanwhile staff moved it.
  k.db.set(HERE, theRequest({ state: "open" }));
  setVisibility("visible");
  await wait(500);
  await waitFor(() => expect(screen.getByTestId("item-state")).toHaveTextContent("open"));
  expect(readsOf(k, HERE)).toBe(2);
  expect(screen.getByText(cue)).toBeInTheDocument();
});

test("visible again before 20 s have passed since the last read: no read at once, the next one 20 s after the last", async () => {
  const k = kernel();
  show(k);
  await opened(k);

  await wait(5_000);
  setVisibility("hidden");
  await wait(5_000);
  setVisibility("visible");
  await wait(500);
  expect(readsOf(k, HERE)).toBe(1);

  await wait(11_000); // 21.5 s after the first read
  await waitFor(() => expect(readsOf(k, HERE)).toBe(2));
});

test("the page goes away: no more reads", async () => {
  const k = kernel();
  const { unmount } = show(k);
  await opened(k);
  unmount();
  await wait(60_000);
  expect(readsOf(k, HERE)).toBe(1);
});

// --- After the customer's own write ---

test("after the customer's own move: one more read about 2 s later shows what a reaction did, then none until the 20 s read", async () => {
  const k = kernel();
  show(k);
  await opened(k);

  await user().click(screen.getByRole("button", { name: "Move to open" }));
  await waitFor(() => expect(k.transitionItem).toHaveBeenCalledTimes(1));
  // The move reads the page itself, as before.
  await waitFor(() => expect(screen.getByTestId("item-state")).toHaveTextContent("open"));
  await waitFor(() => expect(k.listItems).toHaveBeenCalledTimes(2));
  const afterMove = readsOf(k, HERE);

  // A reaction answers the move a moment later: a reply inside it.
  const r = reply("Received, thank you");
  k.db.set(REPLY, r);
  k.children.push(r);
  await wait(1_000);
  expect(readsOf(k, HERE)).toBe(afterMove);

  await wait(2_000);
  await waitFor(() => expect(readsOf(k, HERE)).toBe(afterMove + 1));
  await waitFor(() => expect(region("Contained Items")).toHaveTextContent("Received, thank you"));
  expect(screen.getByText(cue)).toBeInTheDocument();

  // Once only: no read every 2 s.
  await wait(7_000);
  expect(readsOf(k, HERE)).toBe(afterMove + 1);
});

// --- The form ---

test("the customer has not typed: a periodic read shows the new value in the form quietly", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  expect(screen.getByLabelText("f_title")).toHaveValue("Cannot log in");

  k.db.set(HERE, theRequest({ fields: { f_title: "Cannot log in with SSO" } }));
  await wait(21_000);

  await waitFor(() => expect(screen.getByLabelText("f_title")).toHaveValue("Cannot log in with SSO"));
  expect(screen.queryByText(/This Item changed since you opened the form/)).not.toBeInTheDocument();
});

test("the customer is typing when a periodic read finds a change: what they typed stays, and the form says the Item changed", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  await user().type(screen.getByLabelText("f_title"), " today");

  k.db.set(HERE, theRequest({ fields: { f_title: "Cannot log in with SSO" } }));
  await wait(21_000);

  expect(await screen.findByText(/This Item changed since you opened the form/)).toBeInTheDocument();
  expect(screen.getByLabelText("f_title")).toHaveValue("Cannot log in today");
});

// --- Anyone else ---

test("anyone else keeps the ListChanges path and reads nothing on a timer", async () => {
  const k = kernel();
  // ana's page: the cursor first, then the first read, then a long-poll
  // that does not answer.
  k.listChanges.mockImplementationOnce(() => Promise.resolve(create(ListChangesResponseSchema, { next: "c-0" })));
  show(k, "user:ana");
  expect(await screen.findByRole("heading", { name: "Cannot log in" })).toBeInTheDocument();
  await waitFor(() => expect(k.listChanges).toHaveBeenCalledTimes(2));
  expect(k.listChanges.mock.calls[1]![0]).toEqual(expect.objectContaining({ after: "c-0", skipOwn: true, waitSeconds: 25 }));
  const reads = readsOf(k, HERE);

  await wait(65_000);
  expect(readsOf(k, HERE)).toBe(reads);
});
