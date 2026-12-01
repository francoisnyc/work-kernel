// "Ask a person", step 1, on the Inbox (the owner's answers at Phase A,
// 2026-11-30): an agent's question (question@1) and an agent's request for
// approval of a step (action_approval@1), answered with the moves their
// Types offer, by their labels. No web change is planned: the Inbox's
// words, its panel asking required fields in place and "What the agent
// wrote" carry it. The fixtures are read from the Type files themselves,
// so a change there shows here.
//
//   - the approval: Approve is the main move; "Not yet" and "Refuse" are
//     under More actions; each asks in place for what its move must be
//     given (a note, a reason, the approved target and amount) and sends
//     one TransitionItem;
//   - the agent's proposal and its words are shown as the agent's, as
//     plain text;
//   - the question: "Asked: you"; Answer asks for the answer in place; the
//     choices are the agent's words.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { parse } from "yaml";
import { Session, SessionProvider, type Api } from "../app/session";
import {
  CountItemsResponseSchema,
  FieldType,
  ItemEventKind,
  ListItemEventsResponseSchema,
  SearchItemsResponseSchema,
  StateCategory,
  TransitionItemResponseSchema,
  TransitionOutcome,
  TypeSchema,
  WhoAmIResponseSchema,
  type Item,
  type ListItemEventsRequestSchema,
  type SearchItemsRequestSchema,
  type TransitionItemRequestSchema,
  type Type,
} from "../gen/kernel/v1/kernel_pb";
import type { DevUser } from "../model/devusers";
import { NS, item, itemName, typeName } from "../test/fixtures";
import { InboxPage } from "./InboxPage";

// --- The Types, as GetType gives them, from types/ ---

type YamlType = {
  id: string;
  version: number;
  label?: string;
  summary?: string[];
  fields: { id: string; type: string; multiple?: boolean; label?: string }[];
  states: { id: string; category: string; label?: string; frozen?: string[]; timer?: { after: string; to: string } }[];
  transitions: { from: string; to: string; required?: string[]; allowed?: string[]; except?: string[]; label?: string; primary?: boolean }[];
};

const fieldTypes: Record<string, FieldType> = { string: FieldType.STRING, int: FieldType.INT, principal: FieldType.PRINCIPAL };
const categories: Record<string, StateCategory> = {
  waiting: StateCategory.WAITING,
  done: StateCategory.DONE,
  canceled: StateCategory.CANCELED,
};

function fromFile(file: string): Type {
  const y = parse(readFileSync(resolve(process.cwd(), "../types", file), "utf8")) as YamlType;
  return create(TypeSchema, {
    name: typeName(y.id, y.version),
    typeId: y.id,
    version: y.version,
    label: y.label ?? "",
    summary: y.summary ?? [],
    fields: y.fields.map((f) => ({ id: f.id, type: fieldTypes[f.type]!, multiple: f.multiple ?? false, label: f.label ?? "" })),
    states: y.states.map((s) => ({ id: s.id, category: categories[s.category]!, label: s.label ?? "", frozen: s.frozen ?? [] })),
    transitions: y.transitions.map((t) => ({
      fromState: t.from,
      toState: t.to,
      required: t.required ?? [],
      allowed: t.allowed ?? [],
      except: t.except ?? [],
      label: t.label ?? "",
      primary: t.primary ?? false,
    })),
  });
}

const approval = fromFile("action_approval.v1.yaml");
const question = fromFile("question.v1.yaml");

test("the Types read from types/: the labels the Inbox shows", () => {
  expect(approval.label).toBe("Approval");
  expect(approval.transitions.filter((t) => t.fromState === "pending").map((t) => [t.toState, t.label, t.primary])).toEqual([
    ["approved", "Approve", true],
    ["pending", "Not yet", false],
    ["refused", "Refuse", false],
    ["withdrawn", "Withdraw", false],
    ["expired", "", false],
  ]);
  expect(question.label).toBe("Question");
  expect(question.transitions.find((t) => t.toState === "answered")?.label).toBe("Answer");
});

// --- The world: bob decides; triage-bot asked, for ana ---

const people: DevUser[] = [
  { name: "ana", token: "a", principal: "user:ana", namespace: "acme", roles: ["approver"] },
  { name: "bob", token: "b", principal: "user:bob", namespace: "acme", roles: ["approver"] },
];

const RAW = "<b>x</b> [a](javascript:alert(1)) **bold**\nsecond line";
const minutesAgo = (m: number) => timestampFromDate(new Date(Date.now() - m * 60_000));

const approvalRow = item({
  name: itemName(1),
  type: approval.name,
  state: "pending",
  category: StateCategory.WAITING,
  creator: "agent:triage-bot",
  creatorOnBehalfOf: "user:ana",
  stateActor: "agent:triage-bot",
  stateActorOnBehalfOf: "user:ana",
  fields: { f_action: "Refund", f_target: "order 42", f_amount: "5000", f_why: RAW },
  stateTime: minutesAgo(30),
  moves: ["approved", "pending", "refused"],
});

const questionRow = item({
  name: itemName(2),
  type: question.name,
  state: "asked",
  category: StateCategory.WAITING,
  creator: "agent:triage-bot",
  creatorOnBehalfOf: "user:ana",
  stateActor: "agent:triage-bot",
  stateActorOnBehalfOf: "user:ana",
  fields: { f_question: "Which day suits the release?", f_choices: ["Tuesday", "Thursday"], f_recommended: "Thursday", f_to: "user:bob" },
  stateTime: minutesAgo(10),
  moves: ["answered"],
});

const history: Record<string, unknown[]> = {
  [itemName(1)]: [
    {
      name: `${itemName(1)}/events/1`,
      itemSeq: 1n,
      kind: ItemEventKind.CREATED,
      actor: "agent:triage-bot",
      onBehalfOf: "user:ana",
      fields: { f_action: "Refund", f_target: "order 42", f_amount: "5000", f_why: RAW },
    },
  ],
  [itemName(2)]: [
    {
      name: `${itemName(2)}/events/1`,
      itemSeq: 1n,
      kind: ItemEventKind.CREATED,
      actor: "agent:triage-bot",
      onBehalfOf: "user:ana",
      fields: { f_question: "Which day suits the release?", f_choices: ["Tuesday", "Thursday"], f_recommended: "Thursday", f_to: "user:bob" },
    },
  ],
};

type SearchReq = MessageInitShape<typeof SearchItemsRequestSchema>;
type EventsReq = MessageInitShape<typeof ListItemEventsRequestSchema>;
type MoveReq = MessageInitShape<typeof TransitionItemRequestSchema>;

function kernel(rows: Item[]) {
  return {
    whoAmI: vi.fn(async () => create(WhoAmIResponseSchema, { principal: "user:bob", namespace: NS, roles: ["approver"] })),
    countItems: vi.fn(async () => create(CountItemsResponseSchema, { count: rows.length })),
    searchItems: vi.fn(async (_req: SearchReq) => create(SearchItemsResponseSchema, { items: rows })),
    transitionItem: vi.fn(async (_req: MoveReq) => create(TransitionItemResponseSchema, { outcome: TransitionOutcome.APPLIED, commitSeq: 9n })),
    listItemEvents: vi.fn(async (req: EventsReq) =>
      create(ListItemEventsResponseSchema, { events: (history[req.parent ?? ""] ?? []) as never }),
    ),
  };
}

function show(k: ReturnType<typeof kernel>) {
  const user = { name: "bob", token: "b", principal: "user:bob", namespace: "acme", roles: ["approver"] };
  const session = new Session(user, k as unknown as Api, [approval, question], ["user:bob", "user:ana"], people);
  return render(
    <SessionProvider value={session}>
      <InboxPage />
    </SessionProvider>,
  );
}

beforeEach(() => {
  window.location.hash = "#/inbox";
});
afterEach(() => {
  window.location.hash = "";
});

const inbox = () => screen.getByRole("region", { name: "Inbox" });
const rowOf = (title: string) => within(inbox()).getByRole("link", { name: title }).closest("li")!;

async function openPanel(title: string) {
  await userEvent.click(await within(inbox()).findByRole("link", { name: title }));
  return screen.findByRole("complementary", { name: title });
}

// --- The approval ---

test("an agent's approval: an agent request for Ana, Approve the main move, Not yet and Refuse under More actions", async () => {
  show(kernel([approvalRow]));
  await within(inbox()).findByRole("link", { name: "Refund" });
  const row = rowOf("Refund");
  expect(row).toHaveTextContent("Agent request · for Ana");
  expect(row).toHaveTextContent("Approval · Waiting for a decision");
  expect(within(row).getByRole("button", { name: "Approve" })).toHaveClass("main-move");
  await userEvent.click(within(row).getByRole("button", { name: "More actions" }));
  const more = document.getElementById(within(row).getByRole("button", { name: "More actions" }).getAttribute("aria-controls")!)!;
  expect(within(more).getAllByRole("button").map((b) => b.textContent)).toEqual(["Not yet", "Refuse"]);
});

test("Not yet, from the panel: the note asked in place, then one move to pending with it", async () => {
  const k = kernel([approvalRow]);
  show(k);
  const aside = await openPanel("Refund");
  await userEvent.click(within(within(aside).getByRole("group", { name: "Moves" })).getByRole("button", { name: "Not yet" }));
  expect(k.transitionItem).not.toHaveBeenCalled();
  await userEvent.type(within(aside).getByLabelText(/Note/), "Send me the photo first.");
  await userEvent.click(within(aside).getByRole("button", { name: /confirm/i }));
  await waitFor(() => expect(k.transitionItem).toHaveBeenCalledTimes(1));
  expect(k.transitionItem.mock.calls[0]![0]).toMatchObject({
    name: itemName(1),
    toState: "pending",
    fields: { f_note: "Send me the photo first." },
  });
});

test("Refuse, from the panel: the reason asked in place, then one move to refused with it", async () => {
  const k = kernel([approvalRow]);
  show(k);
  const aside = await openPanel("Refund");
  await userEvent.click(within(within(aside).getByRole("group", { name: "Moves" })).getByRole("button", { name: "Refuse" }));
  await userEvent.type(within(aside).getByLabelText(/Reason/), "Outside the return window.");
  await userEvent.click(within(aside).getByRole("button", { name: /confirm/i }));
  await waitFor(() => expect(k.transitionItem).toHaveBeenCalledTimes(1));
  expect(k.transitionItem.mock.calls[0]![0]).toMatchObject({
    name: itemName(1),
    toState: "refused",
    fields: { f_reason: "Outside the return window." },
  });
});

test("Approve, from the panel: the approver's own target and amount asked in place, and sent, not the agent's", async () => {
  const k = kernel([approvalRow]);
  show(k);
  const aside = await openPanel("Refund");
  await userEvent.click(within(within(aside).getByRole("group", { name: "Moves" })).getByRole("button", { name: "Approve" }));
  expect(k.transitionItem).not.toHaveBeenCalled();
  await userEvent.type(within(aside).getByLabelText(/Approved target/), "order 42");
  await userEvent.type(within(aside).getByLabelText(/Approved amount/), "500");
  await userEvent.click(within(aside).getByRole("button", { name: /confirm/i }));
  await waitFor(() => expect(k.transitionItem).toHaveBeenCalledTimes(1));
  const req = k.transitionItem.mock.calls[0]![0];
  expect(req).toMatchObject({ name: itemName(1), toState: "approved" });
  const sent = req.fields as Record<string, unknown>;
  expect(sent.f_approved_target).toBe("order 42");
  expect(String(sent.f_approved_amount)).toBe("500");
  expect(Object.keys(sent).sort()).toEqual(["f_approved_amount", "f_approved_target"]);
});

test("the agent's proposal is shown as the agent's, as plain text", async () => {
  show(kernel([approvalRow]));
  const aside = await openPanel("Refund");
  const wrote = await within(aside).findByRole("region", { name: "What the agent wrote" });
  expect(wrote).toHaveTextContent("Written by an agent. Check it before you decide.");
  expect(wrote).toHaveTextContent("order 42");
  expect(wrote).toHaveTextContent("5000");
  // The agent's words as typed: no element made of them.
  expect(wrote).toHaveTextContent("<b>x</b> [a](javascript:alert(1)) **bold**");
  expect(wrote.querySelector("b, a[href^='javascript'], strong")).toBeNull();
});

// --- The question ---

test("an agent's question for bob: Asked: you, Answer the main move", async () => {
  show(kernel([questionRow]));
  await within(inbox()).findByRole("link", { name: "Which day suits the release?" });
  const row = rowOf("Which day suits the release?");
  expect(row).toHaveTextContent("Asked: you");
  expect(row).toHaveTextContent("Agent request · for Ana");
  expect(within(row).getByRole("button", { name: "Answer" })).toHaveClass("main-move");
});

test("Answer, from the panel: the choices are the agent's words; the answer asked in place and sent", async () => {
  const k = kernel([questionRow]);
  show(k);
  const aside = await openPanel("Which day suits the release?");
  const wrote = await within(aside).findByRole("region", { name: "What the agent wrote" });
  expect(wrote).toHaveTextContent("Tuesday");
  expect(wrote).toHaveTextContent("Thursday");
  await userEvent.click(within(within(aside).getByRole("group", { name: "Moves" })).getByRole("button", { name: "Answer" }));
  await userEvent.type(within(aside).getByLabelText(/^Answer/), "Thursday");
  await userEvent.click(within(aside).getByRole("button", { name: /confirm/i }));
  await waitFor(() => expect(k.transitionItem).toHaveBeenCalledTimes(1));
  expect(k.transitionItem.mock.calls[0]![0]).toMatchObject({
    name: itemName(2),
    toState: "answered",
    fields: { f_answer: "Thursday" },
  });
});
