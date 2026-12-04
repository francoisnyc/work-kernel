// The item page catches up (the item-page refresh step, 2026-12-04),
// against a fake kernel.
//
// While it is open and visible, the page long-polls ListChanges
// (skip_own, wait 25 s) from a cursor taken before its first read. A
// change to this Item, to an Item it contains, or to a linked Item or its
// container makes it read again; any other change does not, unless a
// whole page of changes came back (then something may have been cut off).
// It stops while the tab is hidden and goes on from its saved cursor when
// the tab is visible again; it stops when the page goes away. A customer
// cannot call ListChanges: their page does not poll (Refresh stays).
//
// The form: it is rebuilt quietly only when the user has not edited it
// and the etag has not moved (the kernel wrote a field only it writes).
// Otherwise it keeps what the user typed and the etag it was opened with,
// and says "This Item changed since you opened the form", with a "Reload
// form" button. Nothing typed is lost; a real conflict is still STALE.
//
// A quiet update says so next to Refresh: "updated HH:MM:SS".
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import { Session, SessionProvider, type Api } from "../app/session";
import {
  GetItemResponseSchema,
  LinkDirection,
  ListChangesResponseSchema,
  ListItemEventsResponseSchema,
  ListItemsResponseSchema,
  UpdateItemResponseSchema,
  type Item,
  type ListChangesRequestSchema,
  type UpdateItemRequestSchema,
} from "../gen/kernel/v1/kernel_pb";
import { itemId } from "../model/typeinfo";
import { NS, bug, item, itemName, refusal, story, story2 } from "../test/fixtures";
import { ItemPage } from "./ItemPage";

type ChangesReq = MessageInitShape<typeof ListChangesRequestSchema>;
type UpdateReq = MessageInitShape<typeof UpdateItemRequestSchema>;

const HERE = itemName(1); // the page's Item: a story@2
const LINKED = itemName(2); // a bug it blocks
const CONTAINER = itemName(3); // the story it is in
const ELSEWHERE = itemName(4); // an Item that has nothing to do with it
const CHILD = itemName(5); // a story created inside it after the page loaded

function theStory(init: { state?: string; etag?: string; fields?: Record<string, string> } = {}): Item {
  return item({
    name: HERE,
    type: story2.name,
    state: "todo",
    etag: "c1",
    creator: "user:ana",
    container: CONTAINER,
    fields: { f_summary: "Log in" },
    links: [{ linkType: "blocks", direction: LinkDirection.OUTGOING, item: { name: LINKED } }],
    ...init,
  });
}

// A fake kernel. `db` holds the Items as they are now (a test changes
// them, then answers a ListChanges call); `children` what HERE contains.
// Every ListChanges call waits until the test answers it.
function kernel() {
  const db = new Map<string, Item>([
    [HERE, theStory()],
    [LINKED, item({ name: LINKED, type: bug.name, state: "todo", fields: { f_summary: "Crash on save" } })],
    [CONTAINER, item({ name: CONTAINER, type: story.name, state: "todo", fields: { f_summary: "Accounts" } })],
  ]);
  const children: Item[] = [];
  const getItem = vi.fn(async ({ name }: { name: string }) => {
    const found = db.get(name);
    if (!found) throw refusal(5, "NOT_FOUND");
    return create(GetItemResponseSchema, { item: found });
  });
  const listItems = vi.fn(async () => create(ListItemsResponseSchema, { items: [...children] }));
  const listItemEvents = vi.fn(async () => create(ListItemEventsResponseSchema, { events: [] }));
  const updateItem = vi.fn(async (_req: UpdateReq) => create(UpdateItemResponseSchema, { commitSeq: 8n }));

  const calls: { req: ChangesReq; answer: (changes: Item[], next: string) => void; fail: (e: unknown) => void }[] = [];
  let answered = 0;
  const listChanges = vi.fn(
    (req: ChangesReq) =>
      new Promise((resolve, reject) => {
        calls.push({
          req,
          answer: (changes, next) =>
            resolve(create(ListChangesResponseSchema, { changes: changes.map((i) => ({ item: i, commitSeq: 9n })), next })),
          fail: reject,
        });
      }),
  );
  // Waits for the next unanswered ListChanges call and returns it.
  async function nextCall() {
    await waitFor(() => expect(calls.length).toBeGreaterThan(answered));
    return calls[answered++]!;
  }
  // Answers the next call; the page reads (or not) after it.
  async function answer(changes: Item[], next: string) {
    const call = await nextCall();
    await act(async () => call.answer(changes, next));
    return call.req;
  }
  return { db, children, getItem, listItems, listItemEvents, updateItem, listChanges, calls, nextCall, answer, api: { getItem, listItems, listItemEvents, updateItem, listChanges } };
}

function show(k: ReturnType<typeof kernel>, principal = "user:ana") {
  const user = { name: principal.split(":")[1]!, token: "t", principal, namespace: "acme", roles: [] };
  const session = new Session(user, k.api as unknown as Api, [story2, story, bug], ["user:ana", "user:sam"]);
  return render(
    <SessionProvider value={session}>
      <ItemPage id={itemId(HERE)} />
    </SessionProvider>,
  );
}

// The page is open: the cursor taken, the first read done, the first
// long-poll waiting. Returns that waiting call's request.
async function opened(k: ReturnType<typeof kernel>) {
  await k.answer([], "c-0");
  expect(await screen.findByRole("heading", { name: "Log in" })).toBeInTheDocument();
  return (await k.nextCall()).req;
}

// The k.nextCall() in `opened` took the waiting call: answer it directly.
async function answerTaken(k: ReturnType<typeof kernel>, changes: Item[], next: string) {
  const call = k.calls[k.calls.length - 1]!;
  await act(async () => call.answer(changes, next));
}

const readsOf = (k: ReturnType<typeof kernel>, name: string) => k.getItem.mock.calls.filter(([r]) => r.name === name).length;
const region = (name: string) => screen.getByRole("region", { name });
const cue = /updated \d\d:\d\d:\d\d/;

function setVisibility(state: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", { value: state, configurable: true });
  Object.defineProperty(document, "hidden", { value: state === "hidden", configurable: true });
  document.dispatchEvent(new Event("visibilitychange"));
}

afterEach(() => setVisibility("visible"));

test("takes a cursor from now before its first read, then long-polls ListChanges with skip_own and a 25 s wait", async () => {
  const k = kernel();
  show(k);
  const first = await k.nextCall();
  expect(first.req).toEqual(expect.objectContaining({ parent: NS, after: "", skipOwn: true }));
  expect(first.req.waitSeconds ?? 0).toBe(0); // "from now" never waits
  // Nothing is read before the cursor: a change made in between would be lost.
  expect(k.getItem).not.toHaveBeenCalled();
  await act(async () => first.answer([], "c-0"));
  expect(await screen.findByRole("heading", { name: "Log in" })).toBeInTheDocument();

  const poll = (await k.nextCall()).req;
  expect(poll).toEqual(expect.objectContaining({ parent: NS, after: "c-0", skipOwn: true, waitSeconds: 25 }));
  expect(poll.pageSize ?? 0).toBeGreaterThan(0);
  expect(screen.queryByText(cue)).not.toBeInTheDocument(); // nothing has changed yet
});

test("a change to this Item: the page reads it, its contained Items and its history again, and says when", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  expect(k.listItems).toHaveBeenCalledTimes(1);
  expect(k.listItemEvents).toHaveBeenCalledTimes(1);

  // A reaction moved it (not this user: skip_own leaves the user's own out).
  const moved = theStory({ state: "done", etag: "c2" });
  k.db.set(HERE, moved);
  await answerTaken(k, [moved], "c-1");

  await waitFor(() => expect(screen.getByTestId("item-state")).toHaveTextContent("done"));
  await waitFor(() => expect(k.listItems).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(k.listItemEvents).toHaveBeenCalledTimes(2));
  expect(screen.getByText(cue)).toBeInTheDocument();
  // And it goes on from the new cursor.
  expect((await k.nextCall()).req).toEqual(expect.objectContaining({ after: "c-1", waitSeconds: 25 }));
});

test("an Item created inside this one after the page loaded is listed without a Refresh", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  expect(region("Contained Items")).not.toHaveTextContent("Reset password");

  // A reaction creates a child a moment after the page loaded.
  const child = item({ name: CHILD, type: story.name, state: "todo", container: HERE, fields: { f_summary: "Reset password" } });
  k.db.set(CHILD, child);
  k.children.push(child);
  await answerTaken(k, [child], "c-1");

  await waitFor(() => expect(region("Contained Items")).toHaveTextContent("Reset password"));
  expect(screen.getByText(cue)).toBeInTheDocument();
});

test("a linked Item moves: the page shows its new state", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  await waitFor(() => expect(region("Links")).toHaveTextContent("todo"));
  const before = readsOf(k, LINKED);

  const fixed = item({ ...k.db.get(LINKED)!, state: "done" });
  k.db.set(LINKED, fixed);
  await answerTaken(k, [fixed], "c-1");

  await waitFor(() => expect(readsOf(k, LINKED)).toBeGreaterThan(before));
  await waitFor(() => expect(region("Links")).toHaveTextContent("done"));
  expect(readsOf(k, HERE)).toBeGreaterThan(1); // one counter: the whole page reads again
});

test("its container changes: the page reads again and shows the container's new title", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  expect(await screen.findByRole("link", { name: "Accounts" })).toBeInTheDocument();

  const renamed = item({ ...k.db.get(CONTAINER)!, fields: { f_summary: "Accounts and SSO" } });
  k.db.set(CONTAINER, renamed);
  await answerTaken(k, [renamed], "c-1");

  expect(await screen.findByRole("link", { name: "Accounts and SSO" })).toBeInTheDocument();
});

test("a change to an unrelated Item: nothing is read again, and the poll goes on from the new cursor", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  const reads = k.getItem.mock.calls.length;

  const other = item({ name: ELSEWHERE, type: story.name, state: "done", container: itemName(6) });
  await answerTaken(k, [other], "c-1");

  expect((await k.nextCall()).req).toEqual(expect.objectContaining({ after: "c-1" }));
  expect(k.getItem.mock.calls.length).toBe(reads);
  expect(k.listItems).toHaveBeenCalledTimes(1);
  expect(k.listItemEvents).toHaveBeenCalledTimes(1);
  expect(screen.queryByText(cue)).not.toBeInTheDocument();
});

test("a whole page of changes counts as a change: the page reads again", async () => {
  const k = kernel();
  show(k);
  const waiting = await opened(k);
  const full = Array.from({ length: waiting.pageSize! }, (_, i) =>
    item({ name: itemName(100 + i), type: story.name, state: "todo", container: itemName(6) }),
  );
  await answerTaken(k, full, "c-1");
  await waitFor(() => expect(k.listItemEvents).toHaveBeenCalledTimes(2));
  expect(readsOf(k, HERE)).toBe(2);
});

test("hidden: no new call; visible again: it goes on from the saved cursor and reads what changed", async () => {
  const k = kernel();
  show(k);
  await opened(k);

  setVisibility("hidden");
  // The call waiting when the tab was hidden ends (nothing changed).
  await answerTaken(k, [], "c-1");
  const made = k.listChanges.mock.calls.length;
  await new Promise((r) => setTimeout(r, 100));
  expect(k.listChanges.mock.calls.length).toBe(made);

  // Meanwhile a reaction moved the Item.
  const moved = theStory({ state: "done", etag: "c2" });
  k.db.set(HERE, moved);
  setVisibility("visible");
  const back = await k.nextCall();
  expect(back.req).toEqual(expect.objectContaining({ after: "c-1", skipOwn: true }));
  await act(async () => back.answer([moved], "c-2"));
  await waitFor(() => expect(screen.getByTestId("item-state")).toHaveTextContent("done"));
});

test("the page goes away: no new call", async () => {
  const k = kernel();
  const { unmount } = show(k);
  await opened(k);
  unmount();
  await answerTaken(k, [], "c-1");
  const made = k.listChanges.mock.calls.length;
  await new Promise((r) => setTimeout(r, 100));
  expect(k.listChanges.mock.calls.length).toBe(made);
});

test("a customer's page does not poll: ListChanges refuses customers", async () => {
  const k = kernel();
  show(k, "customer:kim");
  expect(await screen.findByRole("heading", { name: "Log in" })).toBeInTheDocument();
  await waitFor(() => expect(k.listItemEvents).toHaveBeenCalled());
  await new Promise((r) => setTimeout(r, 100));
  expect(k.listChanges).not.toHaveBeenCalled();
  expect(screen.getByRole("button", { name: "Refresh" })).toBeInTheDocument();
});

// --- The form ---

test("the form is clean and the etag did not move (the kernel wrote): the form shows the new value quietly", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  expect(screen.getByLabelText("f_resolved_at")).toHaveValue("");

  const written = theStory({ fields: { f_summary: "Log in", f_resolved_at: "2026-12-04T10:00:00Z" } }); // etag still c1
  k.db.set(HERE, written);
  await answerTaken(k, [written], "c-1");

  await waitFor(() => expect(screen.getByLabelText("f_resolved_at")).not.toHaveValue(""));
  expect(screen.queryByText(/This Item changed since you opened the form/)).not.toBeInTheDocument();
});

test("the user is typing when the kernel writes: what they typed stays, and the form says the Item changed", async () => {
  const k = kernel();
  show(k);
  await opened(k);
  await userEvent.type(screen.getByLabelText("f_summary"), " with SSO");

  const written = theStory({ fields: { f_summary: "Log in", f_resolved_at: "2026-12-04T10:00:00Z" } }); // etag still c1
  k.db.set(HERE, written);
  await answerTaken(k, [written], "c-1");

  expect(await screen.findByText(/This Item changed since you opened the form/)).toBeInTheDocument();
  expect(screen.getByLabelText("f_summary")).toHaveValue("Log in with SSO");
  expect(screen.getByLabelText("f_resolved_at")).toHaveValue("");

  // Reload form: the user asks for the Item as it is now, and gets it.
  await userEvent.click(screen.getByRole("button", { name: "Reload form" }));
  expect(screen.getByLabelText("f_summary")).toHaveValue("Log in");
  expect(screen.getByLabelText("f_resolved_at")).not.toHaveValue("");
  expect(screen.queryByText(/This Item changed since you opened the form/)).not.toBeInTheDocument();
});

test("someone else changed a field (the etag moved): the form keeps what it showed and its etag, so a save is judged against them", async () => {
  const k = kernel();
  show(k);
  await opened(k);

  const changed = theStory({ etag: "c2", fields: { f_summary: "Log in (SSO)" } });
  k.db.set(HERE, changed);
  await answerTaken(k, [changed], "c-1");

  expect(await screen.findByText(/This Item changed since you opened the form/)).toBeInTheDocument();
  expect(screen.getByLabelText("f_summary")).toHaveValue("Log in");

  // The user edits what they were shown and saves: with the etag they
  // were shown, and only their change (the kernel answers STALE if a real
  // conflict).
  await userEvent.type(screen.getByLabelText("f_summary"), " now");
  await userEvent.click(within(region("Fields")).getByRole("button", { name: "Save" }));
  expect(k.updateItem).toHaveBeenCalledTimes(1);
  expect(k.updateItem.mock.calls[0]![0]).toEqual(expect.objectContaining({ name: HERE, etag: "c1", fields: { f_summary: "Log in now" } }));
});
