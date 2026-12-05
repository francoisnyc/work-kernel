// The Inbox's Incidents tab (docs/design.md, "Ops list of open incidents,
// as built", PR 2), against a fake kernel.
//
// What the page must do: show the tab only to a caller who holds ops (from
// WhoAmI), with its number from CountItems (filter.incident); read the rows
// with SearchItems (filter.incident, oldest incident first, a page of 50)
// when the tab opens and after every move; show each row in words, with
// each incident's banner (Retry; Skip with a reason, one row at a time);
// the order switch, a hook filter and [More]; several rows at once, one
// RetryIncident per open incident with its own key and a result per
// incident, no bulk Skip; "No action is stuck." when there is none.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code } from "@connectrpc/connect";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { Session, SessionProvider, type Api } from "../app/session";
import {
  CountItemsResponseSchema,
  IncidentStatus,
  RetryIncidentResponseSchema,
  SearchItemsResponseSchema,
  SkipIncidentResponseSchema,
  SkipReason,
  WhoAmIResponseSchema,
  type CountItemsRequestSchema,
  type Item,
  type RetryIncidentRequestSchema,
  type SearchItemsRequestSchema,
  type SkipIncidentRequestSchema,
} from "../gen/kernel/v1/kernel_pb";
import { itemId } from "../model/typeinfo";
import { NS, item, itemName, refusal, ticket } from "../test/fixtures";
import { InboxPage } from "./InboxPage";

type SearchReq = MessageInitShape<typeof SearchItemsRequestSchema>;
type CountReq = MessageInitShape<typeof CountItemsRequestSchema>;
type RetryReq = MessageInitShape<typeof RetryIncidentRequestSchema>;
type SkipReq = MessageInitShape<typeof SkipIncidentRequestSchema>;

const hoursAgo = (h: number) => timestampFromDate(new Date(Date.now() - h * 3_600_000 - 5_000));

type Inc = { hook: string; status?: IncidentStatus; reason?: string; hours?: number };

const incName = (n: number, hook: string) => `${itemName(n)}/incidents/${hook}`;

function stuck(n: number, title: string, incidents: Inc[]): Item {
  return item({
    name: itemName(n),
    type: ticket.name,
    state: "approved",
    creator: "user:ana",
    fields: { f_title: title },
    stateTime: hoursAgo(5),
    incidents: incidents.map((i) => ({
      name: incName(n, i.hook),
      hook: i.hook,
      status: i.status ?? IncidentStatus.OPEN,
      reason: i.reason ?? "BUDGET_EXHAUSTED",
      causeSeq: 5n,
      openTime: hoursAgo(i.hours ?? 3),
    })),
  });
}

// A fake kernel: `incidents` answers a search with filter.incident; every
// other search (the waiting_on tabs) is empty. Every call is recorded.
function kernel(opts: {
  roles?: string[];
  incidents?: (req: SearchReq) => { items: Item[]; nextPageToken?: string };
  count?: number;
  retry?: (req: RetryReq) => void;
  skip?: (req: SkipReq) => void;
}) {
  const whoAmI = vi.fn(async () => create(WhoAmIResponseSchema, { principal: "user:olga", namespace: NS, roles: opts.roles ?? ["ops"] }));
  const countItems = vi.fn(async (req: CountReq) =>
    create(CountItemsResponseSchema, { count: req.filter?.incident ? (opts.count ?? 0) : 0 }),
  );
  const searchItems = vi.fn(async (req: SearchReq) =>
    create(SearchItemsResponseSchema, req.filter?.incident ? (opts.incidents?.(req) ?? { items: [] }) : { items: [] }),
  );
  const retryIncident = vi.fn(async (req: RetryReq) => {
    opts.retry?.(req);
    return create(RetryIncidentResponseSchema, { itemSeq: 7n, commitSeq: 9n });
  });
  const skipIncident = vi.fn(async (req: SkipReq) => {
    opts.skip?.(req);
    return create(SkipIncidentResponseSchema, { itemSeq: 7n, commitSeq: 9n });
  });
  return { whoAmI, countItems, searchItems, retryIncident, skipIncident };
}

function show(k: ReturnType<typeof kernel>) {
  const user = { name: "olga", token: "t", principal: "user:olga", namespace: "acme", roles: [] };
  const session = new Session(user, k as unknown as Api, [ticket], ["user:olga", "user:ana"]);
  return render(
    <SessionProvider value={session}>
      <InboxPage />
    </SessionProvider>,
  );
}

const tabs = () => screen.getAllByRole("tab").map((t) => t.textContent);
const incidentSearches = (k: ReturnType<typeof kernel>) => k.searchItems.mock.calls.map(([r]) => r).filter((r) => r.filter?.incident);
const list = () => screen.getByRole("list", { name: "Incidents" });
const titles = () => [...list().querySelectorAll<HTMLAnchorElement>(":scope > li > a")].map((a) => a.textContent);
const rowOf = (title: string) => within(list()).getByRole("link", { name: title }).closest("li")!;

async function openTab(k: ReturnType<typeof kernel>) {
  show(k);
  await userEvent.click(await screen.findByRole("tab", { name: /Incidents/ }));
}

test("without ops: no Incidents tab, and nothing asks for incidents", async () => {
  const k = kernel({ roles: ["approver"] });
  show(k);
  await waitFor(() => expect(tabs()).toEqual(["Waiting on me 0", "Approver 0"]));
  expect(k.countItems.mock.calls.some(([r]) => r.filter?.incident)).toBe(false);
  expect(incidentSearches(k)).toEqual([]);
});

test("with ops: the Incidents tab, last, its number from CountItems (any hook)", async () => {
  const k = kernel({ roles: ["approver", "ops"], count: 3 });
  show(k);
  await waitFor(() => expect(tabs()).toEqual(["Waiting on me 0", "Approver 0", "Incidents 3"]));
  expect(k.countItems).toHaveBeenCalledWith({ parent: NS, filter: { incident: {} } });
  // Nothing is read for the rows until the tab is open.
  expect(incidentSearches(k)).toEqual([]);
});

test("the rows: oldest incident first, a page of 50; each row in words, its title a link to the Item, a banner per incident", async () => {
  const k = kernel({
    incidents: () => ({
      items: [
        stuck(1, "Onboarding", [{ hook: "create_invoice", hours: 3 }]),
        stuck(2, "Laptops", [
          { hook: "send_receipt", reason: "ACTION_FAILED", hours: 2 },
          { hook: "create_invoice", status: IncidentStatus.RETRYING, hours: 1 },
        ]),
      ],
    }),
  });
  await openTab(k);
  await waitFor(() => expect(titles()).toEqual(["Onboarding", "Laptops"]));
  expect(k.searchItems).toHaveBeenLastCalledWith({ parent: NS, pageSize: 50, orderBy: "incident_opened", filter: { incident: {} } });
  expect(within(list()).getByRole("link", { name: "Onboarding" })).toHaveAttribute("href", `#/items/${itemId(itemName(1))}`);
  const one = rowOf("Onboarding");
  expect(one).toHaveTextContent("ticket · approved");
  expect(one).toHaveTextContent("Create invoice did not finish (budget exhausted)");
  expect(one).toHaveTextContent("opened 3 h ago");
  expect(within(one).getByRole("button", { name: "Retry" })).toBeInTheDocument();
  expect(within(one).getByRole("button", { name: "Skip" })).toBeInTheDocument();
  const two = rowOf("Laptops");
  expect(two).toHaveTextContent("Send receipt did not finish (it failed)");
  expect(two).toHaveTextContent("opened 2 h ago");
  expect(two).toHaveTextContent("Create invoice is running again");
  // One Retry: the retrying incident has nothing to press.
  expect(within(two).getAllByRole("button", { name: "Retry" })).toHaveLength(1);
  // The waiting tabs' controls are not this tab's.
  expect(screen.queryByLabelText("Place")).not.toBeInTheDocument();
});

test("Retry on a row: one RetryIncident for that incident, then the rows and the number read again, after the write", async () => {
  const k = kernel({ count: 1, incidents: () => ({ items: [stuck(1, "Onboarding", [{ hook: "create_invoice" }])] }) });
  await openTab(k);
  await waitFor(() => expect(titles()).toEqual(["Onboarding"]));
  const searches = incidentSearches(k).length;
  const counts = k.countItems.mock.calls.length;
  await userEvent.click(within(rowOf("Onboarding")).getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(k.retryIncident).toHaveBeenCalledTimes(1));
  expect(k.retryIncident).toHaveBeenCalledWith({ name: incName(1, "create_invoice"), requestId: expect.any(String) });
  await waitFor(() => expect(incidentSearches(k).length).toBe(searches + 1));
  expect(incidentSearches(k).at(-1)).toMatchObject({ minSeq: 9n });
  expect(k.countItems.mock.calls.length).toBeGreaterThan(counts);
});

test("Skip on a row: one SkipIncident with the reason chosen, then the rows read again", async () => {
  const k = kernel({ incidents: () => ({ items: [stuck(1, "Onboarding", [{ hook: "create_invoice" }])] }) });
  await openTab(k);
  await waitFor(() => expect(titles()).toEqual(["Onboarding"]));
  const searches = incidentSearches(k).length;
  await userEvent.selectOptions(within(rowOf("Onboarding")).getByLabelText(/Why skip it/), "Not needed");
  await userEvent.click(within(rowOf("Onboarding")).getByRole("button", { name: "Skip" }));
  await waitFor(() => expect(k.skipIncident).toHaveBeenCalledTimes(1));
  expect(k.skipIncident).toHaveBeenCalledWith({
    name: incName(1, "create_invoice"),
    requestId: expect.any(String),
    reason: SkipReason.NOT_NEEDED,
  });
  await waitFor(() => expect(incidentSearches(k).length).toBe(searches + 1));
});

test("a refused Retry on a row is said in words, and the rows are read again", async () => {
  const k = kernel({
    incidents: () => ({ items: [stuck(1, "Onboarding", [{ hook: "create_invoice" }])] }),
    retry: () => {
      throw refusal(Code.FailedPrecondition, "INCIDENT_NOT_OPEN");
    },
  });
  await openTab(k);
  await waitFor(() => expect(titles()).toEqual(["Onboarding"]));
  const searches = incidentSearches(k).length;
  await userEvent.click(within(rowOf("Onboarding")).getByRole("button", { name: "Retry" }));
  expect(await within(rowOf("Onboarding")).findByRole("alert")).toHaveTextContent("Someone has already retried or closed this.");
  await waitFor(() => expect(incidentSearches(k).length).toBe(searches + 1));
});

test("the order switch and the hook filter change the one search; the tab's number stays any hook", async () => {
  const k = kernel({
    count: 2,
    incidents: () => ({
      items: [stuck(1, "Onboarding", [{ hook: "create_invoice" }]), stuck(2, "Laptops", [{ hook: "send_receipt" }])],
    }),
  });
  await openTab(k);
  await waitFor(() => expect(titles()).toEqual(["Onboarding", "Laptops"]));
  await userEvent.selectOptions(screen.getByLabelText("Order"), "Newest incident first");
  await waitFor(() =>
    expect(k.searchItems).toHaveBeenLastCalledWith({ parent: NS, pageSize: 50, orderBy: "incident_opened desc", filter: { incident: {} } }),
  );
  await userEvent.selectOptions(screen.getByLabelText("Action"), "Create invoice");
  await waitFor(() =>
    expect(k.searchItems).toHaveBeenLastCalledWith({
      parent: NS,
      pageSize: 50,
      orderBy: "incident_opened desc",
      filter: { incident: { hook: "create_invoice" } },
    }),
  );
  expect(k.countItems.mock.calls.map(([r]) => r).filter((r) => r.filter?.incident)).toEqual(
    expect.arrayContaining([{ parent: NS, filter: { incident: {} } }]),
  );
  expect(k.countItems.mock.calls.some(([r]) => r.filter?.incident?.hook)).toBe(false);
  // Back to any action.
  await userEvent.selectOptions(screen.getByLabelText("Action"), "Any action");
  await waitFor(() =>
    expect(k.searchItems).toHaveBeenLastCalledWith({ parent: NS, pageSize: 50, orderBy: "incident_opened desc", filter: { incident: {} } }),
  );
});

test("[More] reads the next page by its token and adds it below", async () => {
  const k = kernel({
    incidents: (req) =>
      req.pageToken === "p2"
        ? { items: [stuck(3, "Chairs", [{ hook: "create_invoice" }])] }
        : { items: [stuck(1, "Onboarding", [{ hook: "create_invoice" }])], nextPageToken: "p2" },
  });
  await openTab(k);
  await waitFor(() => expect(titles()).toEqual(["Onboarding"]));
  await userEvent.click(screen.getByRole("button", { name: "More" }));
  await waitFor(() => expect(titles()).toEqual(["Onboarding", "Chairs"]));
  expect(k.searchItems).toHaveBeenLastCalledWith({
    parent: NS,
    pageSize: 50,
    orderBy: "incident_opened",
    filter: { incident: {} },
    pageToken: "p2",
  });
  expect(screen.queryByRole("button", { name: "More" })).not.toBeInTheDocument();
});

test("none: No action is stuck.", async () => {
  const k = kernel({ incidents: () => ({ items: [] }) });
  await openTab(k);
  expect(await screen.findByText("No action is stuck.")).toBeInTheDocument();
  expect(screen.queryByText(/Nothing is waiting/)).not.toBeInTheDocument();
});

test("read again each time the tab is opened", async () => {
  const k = kernel({ incidents: () => ({ items: [stuck(1, "Onboarding", [{ hook: "create_invoice" }])] }) });
  await openTab(k);
  await waitFor(() => expect(incidentSearches(k)).toHaveLength(1));
  await userEvent.click(screen.getByRole("tab", { name: /Waiting on me/ }));
  await userEvent.click(screen.getByRole("tab", { name: /Incidents/ }));
  await waitFor(() => expect(incidentSearches(k)).toHaveLength(2));
});

test("several rows: Retry (n) sends one RetryIncident per open incident, each its own key; a result per incident; no bulk Skip", async () => {
  const k = kernel({
    incidents: () => ({
      items: [
        stuck(1, "Onboarding", [{ hook: "create_invoice" }, { hook: "send_receipt" }]),
        stuck(2, "Laptops", [{ hook: "create_invoice" }]),
        stuck(3, "Chairs", [{ hook: "create_invoice", status: IncidentStatus.RETRYING }]),
      ],
    }),
    retry: (req) => {
      if (req.name === incName(2, "create_invoice")) throw refusal(Code.FailedPrecondition, "INCIDENT_NOT_OPEN");
    },
  });
  await openTab(k);
  await waitFor(() => expect(titles()).toEqual(["Onboarding", "Laptops", "Chairs"]));
  // A row with nothing open has nothing to select.
  expect(within(rowOf("Chairs")).queryByRole("checkbox")).not.toBeInTheDocument();
  await userEvent.click(within(rowOf("Laptops")).getByRole("checkbox", { name: "Select Laptops" }));
  await userEvent.click(within(rowOf("Onboarding")).getByRole("checkbox", { name: "Select Onboarding" }));

  const bar = screen.getByRole("region", { name: "Selected rows" });
  expect(bar).toHaveTextContent("2 selected");
  expect(within(bar).queryByRole("button", { name: /Skip/ })).not.toBeInTheDocument();
  const searches = incidentSearches(k).length;
  await userEvent.click(within(bar).getByRole("button", { name: "Retry (3)" }));

  await waitFor(() => expect(k.retryIncident).toHaveBeenCalledTimes(3));
  // In the order the rows were selected; each with its own key.
  expect(k.retryIncident.mock.calls.map(([r]) => r.name)).toEqual([
    incName(2, "create_invoice"),
    incName(1, "create_invoice"),
    incName(1, "send_receipt"),
  ]);
  const keys = k.retryIncident.mock.calls.map(([r]) => r.requestId);
  expect(new Set(keys).size).toBe(3);
  expect(k.skipIncident).not.toHaveBeenCalled();
  await waitFor(() =>
    expect(
      within(screen.getByRole("list", { name: "Results" }))
        .getAllByRole("listitem")
        .map((li) => li.textContent),
    ).toEqual([
      "Laptops: Create invoice: Someone has already retried or closed this. The page shows it as it is now.",
      "Onboarding: Create invoice: running again",
      "Onboarding: Send receipt: running again",
    ]),
  );
  // The row that failed stays selected; the rows are read again.
  await waitFor(() => expect(incidentSearches(k).length).toBe(searches + 1));
  expect(within(rowOf("Laptops")).getByRole("checkbox", { name: "Select Laptops" })).toBeChecked();
  expect(within(rowOf("Onboarding")).getByRole("checkbox", { name: "Select Onboarding" })).not.toBeChecked();
});
