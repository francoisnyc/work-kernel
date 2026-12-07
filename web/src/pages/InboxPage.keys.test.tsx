// Item keys, step 2c (docs/design.md, "Item keys"): an Inbox row shows the
// Item's key (PAY-12) next to its title, as the kernel gives it
// (Item.key); a row without one shows none.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import { Session, SessionProvider, type Api } from "../app/session";
import {
  CountItemsResponseSchema,
  FieldType,
  SearchItemsResponseSchema,
  StateCategory,
  TypeSchema,
  WhoAmIResponseSchema,
  type Item,
  type SearchItemsRequestSchema,
} from "../gen/kernel/v1/kernel_pb";
import { NS, item, itemName, typeName } from "../test/fixtures";
import { InboxPage } from "./InboxPage";

const ticket = create(TypeSchema, {
  name: typeName("ticket", 9),
  typeId: "ticket",
  version: 9,
  fields: [{ id: "f_title", type: FieldType.STRING, label: "Title" }],
  states: [
    { id: "in_progress", category: StateCategory.ACTIVE, label: "In progress" },
    { id: "approved", category: StateCategory.ACTIVE, label: "Approved" },
  ],
  transitions: [{ fromState: "in_progress", toState: "approved", allowed: ["role:approver"], label: "Approve", primary: true }],
});

function row(n: number, title: string, key: string): Item {
  return item({
    name: itemName(n),
    type: ticket.name,
    state: "in_progress",
    category: StateCategory.ACTIVE,
    creator: "user:ana",
    stateActor: "user:ana",
    fields: { f_title: title },
    stateTime: timestampFromDate(new Date(Date.now() - 60_000)),
    moves: ["approved"],
    key,
  });
}

type SearchReq = MessageInitShape<typeof SearchItemsRequestSchema>;

function show(rows: Item[]) {
  const k = {
    whoAmI: vi.fn(async () => create(WhoAmIResponseSchema, { principal: "user:bob", namespace: NS, roles: ["approver"] })),
    countItems: vi.fn(async () => create(CountItemsResponseSchema, { count: rows.length })),
    searchItems: vi.fn(async (_req: SearchReq) => create(SearchItemsResponseSchema, { items: rows })),
    transitionItem: vi.fn(),
  };
  const user = { name: "bob", token: "t", principal: "user:bob", namespace: "acme", roles: ["approver"] };
  return render(
    <SessionProvider value={new Session(user, k as unknown as Api, [ticket], ["user:bob"])}>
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

const rowOf = (title: string) => within(screen.getByRole("region", { name: "Inbox" })).getByRole("link", { name: title }).closest("li")!;

test("a row shows its Item's key; a row without one shows none", async () => {
  show([row(1, "Printer jams", "PAY-12"), row(2, "Badge lost", "")]);
  await screen.findByRole("link", { name: "Printer jams" });
  expect(within(rowOf("Printer jams")).getByTestId("item-key")).toHaveTextContent(/^PAY-12$/);
  expect(within(rowOf("Badge lost")).queryByTestId("item-key")).not.toBeInTheDocument();
});

test("the key is not part of the title link: the link's name is the title alone", async () => {
  show([row(1, "Printer jams", "PAY-12")]);
  const link = await screen.findByRole("link", { name: "Printer jams" });
  expect(link).not.toHaveTextContent("PAY-12");
});
