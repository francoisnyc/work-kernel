// Incidents on the item page (docs/design.md, "Incidents for action hooks,
// as built"), against a fake kernel: a banner for each incident the Item
// shows; Retry (RetryIncident) for anyone, Skip (SkipIncident, with a
// reason) for ops; after either the page reads itself again; a change
// heard (ListChanges) updates the banners. A customer is never shown one
// (the kernel never sends them one; the page does not show one either).
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { Session, SessionProvider, type Api } from "../app/session";
import {
  GetItemResponseSchema,
  IncidentStatus,
  ListChangesResponseSchema,
  ListItemEventsResponseSchema,
  ListItemsResponseSchema,
  RetryIncidentResponseSchema,
  SkipIncidentResponseSchema,
  SkipReason,
  type Item,
  type RetryIncidentRequestSchema,
  type SkipIncidentRequestSchema,
} from "../gen/kernel/v1/kernel_pb";
import { itemId } from "../model/typeinfo";
import { item, itemName, refusal, ticket } from "../test/fixtures";
import { ItemPage } from "./ItemPage";

type RetryReq = MessageInitShape<typeof RetryIncidentRequestSchema>;
type SkipReq = MessageInitShape<typeof SkipIncidentRequestSchema>;

const HERE = itemName(1);
const INVOICE = `${HERE}/incidents/0193a1b2-0000-7000-8000-00000000000a`;
const RECEIPT = `${HERE}/incidents/0193a1b2-0000-7000-8000-00000000000b`;

function theTicket(incidents: { name: string; hook: string; status: IncidentStatus; reason: string }[]): Item {
  return item({
    name: HERE,
    type: ticket.name,
    state: "open",
    etag: "c3",
    creator: "user:ana",
    fields: { f_title: "Onboarding" },
    incidents: incidents.map((i) => ({ ...i, causeSeq: 5n })),
  });
}

const invoiceOpen = { name: INVOICE, hook: "create_invoice", status: IncidentStatus.OPEN, reason: "BUDGET_EXHAUSTED" };
const receiptOpen = { name: RECEIPT, hook: "send_receipt", status: IncidentStatus.OPEN, reason: "ACTION_FAILED" };

// A fake kernel; every ListChanges call waits until the test answers it.
function kernel(start: Item) {
  let current = start;
  const getItem = vi.fn(async () => create(GetItemResponseSchema, { item: current }));
  const listItems = vi.fn(async () => create(ListItemsResponseSchema, { items: [] }));
  const listItemEvents = vi.fn(async () => create(ListItemEventsResponseSchema, { events: [] }));
  const retryIncident = vi.fn(async (_req: RetryReq) => create(RetryIncidentResponseSchema, { itemSeq: 7n, commitSeq: 9n }));
  const skipIncident = vi.fn(async (_req: SkipReq) => create(SkipIncidentResponseSchema, { itemSeq: 7n, commitSeq: 9n }));
  const waiting: ((changes: Item[], next: string) => void)[] = [];
  const listChanges = vi.fn(
    () =>
      new Promise((resolve) => {
        waiting.push((changes, next) =>
          resolve(create(ListChangesResponseSchema, { changes: changes.map((i) => ({ item: i, commitSeq: 9n })), next })),
        );
      }),
  );
  let answered = 0;
  async function answer(changes: Item[], next: string) {
    await waitFor(() => expect(waiting.length).toBeGreaterThan(answered));
    const call = waiting[answered++]!;
    await act(async () => call(changes, next));
  }
  return {
    set: (it: Item) => (current = it),
    getItem,
    retryIncident,
    skipIncident,
    answer,
    api: { getItem, listItems, listItemEvents, listChanges, retryIncident, skipIncident },
  };
}

function show(k: ReturnType<typeof kernel>, principal = "user:ana", roles: string[] = []) {
  const user = { name: principal.split(":")[1]!, token: "t", principal, namespace: "acme", roles };
  const session = new Session(user, k.api as unknown as Api, [ticket], ["user:ana", "user:sam"]);
  return render(
    <SessionProvider value={session}>
      <ItemPage id={itemId(HERE)} />
    </SessionProvider>,
  );
}

async function opened(k: ReturnType<typeof kernel>) {
  await k.answer([], "c-0");
  expect(await screen.findByRole("heading", { name: "Onboarding" })).toBeInTheDocument();
}

const invoiceBanner = () => screen.getByRole("region", { name: "Create invoice did not finish (budget exhausted)" });

test("a banner for each incident, in the Item's order", async () => {
  const k = kernel(theTicket([invoiceOpen, receiptOpen]));
  show(k);
  await opened(k);
  const banners = screen.getAllByRole("region", { name: /did not finish/ });
  expect(banners.map((b) => b.getAttribute("aria-label"))).toEqual([
    "Create invoice did not finish (budget exhausted)",
    "Send receipt did not finish (it failed)",
  ]);
});

test("no incident, no banner", async () => {
  const k = kernel(theTicket([]));
  show(k);
  await opened(k);
  expect(screen.queryByRole("region", { name: /did not finish|running again/ })).not.toBeInTheDocument();
});

test("Retry asks the kernel for that incident, then the page reads itself and shows it running again", async () => {
  const k = kernel(theTicket([invoiceOpen]));
  show(k);
  await opened(k);
  const reads = k.getItem.mock.calls.length;
  k.set(theTicket([{ ...invoiceOpen, status: IncidentStatus.RETRYING }]));
  await userEvent.click(within(invoiceBanner()).getByRole("button", { name: "Retry" }));

  expect(k.retryIncident).toHaveBeenCalledTimes(1);
  const req = k.retryIncident.mock.calls[0]![0];
  expect(req.name).toBe(INVOICE);
  expect(req.requestId).toMatch(/.+/);
  await waitFor(() => expect(k.getItem.mock.calls.length).toBeGreaterThan(reads));
  expect(await screen.findByRole("region", { name: "Create invoice is running again" })).toBeInTheDocument();
});

test("ops skips with a reason; the incident is gone once the page reads itself", async () => {
  const k = kernel(theTicket([invoiceOpen]));
  show(k, "user:sam", ["desk_agent", "ops"]);
  await opened(k);
  k.set(theTicket([]));
  await userEvent.selectOptions(within(invoiceBanner()).getByRole("combobox", { name: "Why skip it" }), "Done by hand");
  await userEvent.click(within(invoiceBanner()).getByRole("button", { name: "Skip" }));

  expect(k.skipIncident).toHaveBeenCalledTimes(1);
  expect(k.skipIncident.mock.calls[0]![0]).toEqual(expect.objectContaining({ name: INVOICE, reason: SkipReason.DONE_BY_HAND }));
  await waitFor(() => expect(screen.queryByRole("region", { name: /did not finish/ })).not.toBeInTheDocument());
});

test("without ops, no Skip", async () => {
  const k = kernel(theTicket([invoiceOpen]));
  show(k, "user:ana", ["approver"]);
  await opened(k);
  expect(within(invoiceBanner()).queryByRole("button", { name: "Skip" })).not.toBeInTheDocument();
});

test("a refusal is said in words, and the page reads itself again", async () => {
  const k = kernel(theTicket([invoiceOpen]));
  k.retryIncident.mockRejectedValueOnce(refusal(Code.FailedPrecondition, "INCIDENT_NOT_OPEN"));
  show(k);
  await opened(k);
  const reads = k.getItem.mock.calls.length;
  await userEvent.click(within(invoiceBanner()).getByRole("button", { name: "Retry" }));
  expect(await screen.findByText("Someone has already retried or closed this. The page shows it as it is now.")).toBeInTheDocument();
  await waitFor(() => expect(k.getItem.mock.calls.length).toBeGreaterThan(reads));
});

test("a change heard updates the banners: a retry that succeeded is gone without a Refresh", async () => {
  const k = kernel(theTicket([{ ...invoiceOpen, status: IncidentStatus.RETRYING }]));
  show(k);
  await opened(k);
  expect(screen.getByRole("region", { name: "Create invoice is running again" })).toBeInTheDocument();

  const done = theTicket([]);
  k.set(done);
  await k.answer([done], "c-1");
  await waitFor(() => expect(screen.queryByRole("region", { name: /running again/ })).not.toBeInTheDocument());
});

test("a customer is shown no incident, even if one came", async () => {
  const k = kernel(theTicket([invoiceOpen]));
  show(k, "customer:kim");
  expect(await screen.findByRole("heading", { name: "Onboarding" })).toBeInTheDocument();
  expect(screen.queryByRole("region", { name: /did not finish/ })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
});
