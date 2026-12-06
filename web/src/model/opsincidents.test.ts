// The ops list of open incidents, the model (docs/design.md, "Ops list of
// open incidents, as built"): the tab, the search and count it sends, a
// row's "opened … ago", the hook filter's choices, and the bar's Retry.
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code } from "@connectrpc/connect";
import { expect, test } from "vitest";
import { IncidentStatus, type Incident, type Item } from "../gen/kernel/v1/kernel_pb";
import { NS, item, itemName, refusal, ticket } from "../test/fixtures";
import { hookChoices, incidentCount, incidentSearch, incidentsTab, openedLine, retryLine, retryTargets } from "./opsincidents";

const NOW = new Date("2026-12-05T12:00:00Z");

function withIncidents(n: number, incidents: { hook: string; status: IncidentStatus; reason?: string }[]): Item {
  return item({
    name: itemName(n),
    type: ticket.name,
    state: "approved",
    fields: { f_title: `ticket ${n}` },
    incidents: incidents.map((i, j) => ({
      name: `${itemName(n)}/incidents/${j}`,
      hook: i.hook,
      status: i.status,
      reason: i.reason ?? "BUDGET_EXHAUSTED",
      causeSeq: 5n,
      openTime: timestampFromDate(new Date(NOW.getTime() - 3 * 3_600_000)),
    })),
  });
}

test("the Incidents tab: only for a caller who holds ops, after the others", () => {
  expect(incidentsTab([])).toEqual([]);
  expect(incidentsTab(["approver", "desk_agent"])).toEqual([]);
  expect(incidentsTab(["desk_agent", "ops"])).toEqual([{ key: "incidents", label: "Incidents", waitingOn: "", incidents: true }]);
});

test("the search: filter.incident, oldest incident first, a page of 50; newest; a hook; a page; min_seq", () => {
  expect(incidentSearch({ parent: NS, order: "oldest", hook: "" })).toEqual({
    parent: NS,
    pageSize: 50,
    orderBy: "incident_opened",
    filter: { incident: {} },
  });
  expect(incidentSearch({ parent: NS, order: "newest", hook: "create_invoice" }, { pageToken: "p2", minSeq: 9n })).toEqual({
    parent: NS,
    pageSize: 50,
    orderBy: "incident_opened desc",
    filter: { incident: { hook: "create_invoice" } },
    pageToken: "p2",
    minSeq: 9n,
  });
});

test("the tab's number: every Item with an incident not yet closed, any hook, no order or page", () => {
  expect(incidentCount(NS)).toEqual({ parent: NS, filter: { incident: {} } });
});

test("opened … ago, from the open time; empty without one", () => {
  const [inc] = withIncidents(1, [{ hook: "create_invoice", status: IncidentStatus.OPEN }]).incidents;
  expect(openedLine(inc!, NOW)).toBe("opened 3 h ago");
  expect(openedLine({ ...inc!, openTime: undefined } as Incident, NOW)).toBe("");
});

test("the hook filter's choices: each hook once, in words, by its words; the chosen one kept", () => {
  const items = [
    withIncidents(1, [
      { hook: "send_receipt", status: IncidentStatus.OPEN },
      { hook: "create_invoice", status: IncidentStatus.RETRYING },
    ]),
    withIncidents(2, [{ hook: "create_invoice", status: IncidentStatus.OPEN }]),
  ];
  expect(hookChoices(items, "")).toEqual([
    { hook: "create_invoice", label: "Create invoice" },
    { hook: "send_receipt", label: "Send receipt" },
  ]);
  // A hook chosen earlier stays a choice even when no row has it now.
  expect(hookChoices([], "notify_owner")).toEqual([{ hook: "notify_owner", label: "Notify owner" }]);
});

test("the bar's Retry: every open incident of the selected rows, in their order; a retrying one is left", () => {
  const a = withIncidents(1, [
    { hook: "create_invoice", status: IncidentStatus.OPEN },
    { hook: "send_receipt", status: IncidentStatus.OPEN },
  ]);
  const b = withIncidents(2, [{ hook: "create_invoice", status: IncidentStatus.RETRYING }]);
  const c = withIncidents(3, [{ hook: "send_receipt", status: IncidentStatus.OPEN }]);
  expect(retryTargets([c, a, b]).map((t) => [t.item.name, t.incident.hook])).toEqual([
    [c.name, "send_receipt"],
    [a.name, "create_invoice"],
    [a.name, "send_receipt"],
  ]);
  expect(retryTargets([b])).toEqual([]);
});

test("a result line: running again, or the refusal in words, else as it came", () => {
  const [inc] = withIncidents(1, [{ hook: "create_invoice", status: IncidentStatus.OPEN }]).incidents;
  expect(retryLine("Onboarding", inc!)).toBe("Onboarding: Create invoice: running again");
  expect(retryLine("Onboarding", inc!, refusal(Code.FailedPrecondition, "INCIDENT_NOT_OPEN"))).toBe(
    "Onboarding: Create invoice: Someone has already retried or closed this. The page shows it as it is now.",
  );
  expect(retryLine("Onboarding", inc!, refusal(Code.Unavailable, "BACKEND_DOWN"))).toBe("Onboarding: Create invoice: BACKEND_DOWN");
});
