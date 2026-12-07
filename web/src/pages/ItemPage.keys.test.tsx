// Item keys, step 2c (docs/design.md, "Item keys"): the item page shows the
// Item's key (PAY-12) by its title, as the kernel gives it (Item.key); an
// Item without one shows none. The key is a name for people: the page's
// own address stays the UUID.
import { create } from "@bufbuild/protobuf";
import { render, screen } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { Session, SessionProvider, type Api } from "../app/session";
import {
  GetItemResponseSchema,
  ListChangesResponseSchema,
  ListItemEventsResponseSchema,
  ListItemsResponseSchema,
  type Item,
} from "../gen/kernel/v1/kernel_pb";
import { itemId } from "../model/typeinfo";
import { item, itemName, ticket } from "../test/fixtures";
import { ItemPage } from "./ItemPage";

const HERE = itemName(1);

function theTicket(key: string): Item {
  return item({ name: HERE, type: ticket.name, state: "open", etag: "c3", creator: "user:ana", fields: { f_title: "Onboarding" }, key });
}

function show(it: Item) {
  const api = {
    getItem: vi.fn(async () => create(GetItemResponseSchema, { item: it })),
    listItems: vi.fn(async () => create(ListItemsResponseSchema, { items: [] })),
    listItemEvents: vi.fn(async () => create(ListItemEventsResponseSchema, { events: [] })),
    // The first ListChanges answers at once (the page opens); later ones wait.
    listChanges: vi
      .fn()
      .mockResolvedValueOnce(create(ListChangesResponseSchema, { changes: [], next: "c-0" }))
      .mockImplementation(() => new Promise(() => {})),
  };
  const user = { name: "ana", token: "t", principal: "user:ana", namespace: "acme", roles: [] };
  render(
    <SessionProvider value={new Session(user, api as unknown as Api, [ticket], ["user:ana"])}>
      <ItemPage id={itemId(HERE)} />
    </SessionProvider>,
  );
  return api;
}

test("the page shows the Item's key by its title", async () => {
  show(theTicket("PAY-12"));
  expect(await screen.findByRole("heading", { name: "Onboarding" })).toBeInTheDocument();
  expect(screen.getByTestId("item-key")).toHaveTextContent(/^PAY-12$/);
});

test("an Item without a key shows none", async () => {
  show(theTicket(""));
  expect(await screen.findByRole("heading", { name: "Onboarding" })).toBeInTheDocument();
  expect(screen.queryByTestId("item-key")).not.toBeInTheDocument();
});

test("the page still reads the Item by its UUID", async () => {
  const api = show(theTicket("PAY-12"));
  await screen.findByRole("heading", { name: "Onboarding" });
  expect(api.getItem).toHaveBeenCalled();
  for (const [req] of api.getItem.mock.calls as unknown as [{ name: string }][]) {
    expect(req.name).toBe(HERE);
  }
});
