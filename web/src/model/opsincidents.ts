// The ops list of open incidents (docs/design.md, "Ops list of open
// incidents, as built"): the Inbox's Incidents tab, for those who hold ops.
// It asks SearchItems and CountItems with filter.incident; each row's
// incidents come with it (Item.incidents), and Retry and Skip are the item
// page's (IncidentBanner). Several rows at once: one RetryIncident per
// open incident, each with its own key; no bulk Skip.
//
// STUB (Phase B): declared, not yet built.
import type { MessageInitShape } from "@bufbuild/protobuf";
import type { CountItemsRequestSchema, Incident, Item, SearchItemsRequestSchema } from "../gen/kernel/v1/kernel_pb";
import type { InboxTab } from "./inbox";

export const INCIDENTS_TAB = "incidents";

export type IncidentOrder = "oldest" | "newest";

// What the tab is showing: the order, and one hook or "" for any.
export type IncidentsView = { parent: string; order: IncidentOrder; hook: string };

// The Incidents tab, for a caller who holds ops; none otherwise.
export function incidentsTab(_roles: readonly string[]): InboxTab[] {
  return [];
}

// The search a view sends: filter.incident (with its hook), oldest incident
// first (incident_opened) or newest, a page of 50.
export function incidentSearch(
  _v: IncidentsView,
  _page: { pageToken?: string; minSeq?: bigint } = {},
): MessageInitShape<typeof SearchItemsRequestSchema> {
  throw new Error("not built");
}

// The tab's number: every Item with an incident not yet closed, any hook.
export function incidentCount(_parent: string): MessageInitShape<typeof CountItemsRequestSchema> {
  throw new Error("not built");
}

// "opened 3 h ago", from the incident's open time.
export function openedLine(_incident: Incident, _now: Date): string {
  return "";
}

// The hook filter's choices: the hooks of the rows' incidents, and the one
// chosen, each in words, by its words.
export function hookChoices(_items: readonly Item[], _chosen: string): { hook: string; label: string }[] {
  return [];
}

// What the bar's Retry sends: every open incident of the selected rows,
// in their order (a retrying one has nothing to press).
export function retryTargets(_items: readonly Item[]): { item: Item; incident: Incident }[] {
  return [];
}

// One line of the bar's results: the row's title, the hook in words, and
// "running again", or the refusal in words.
export function retryLine(_title: string, _incident: Incident, _err?: unknown): string {
  return "";
}
