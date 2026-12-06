// The ops list of open incidents (docs/design.md, "Ops list of open
// incidents, as built"): the Inbox's Incidents tab, for those who hold ops.
// It asks SearchItems and CountItems with filter.incident; each row's
// incidents come with it (Item.incidents), and Retry and Skip are the item
// page's (IncidentBanner). Several rows at once: one RetryIncident per
// open incident, each with its own key; no bulk Skip.
import type { MessageInitShape } from "@bufbuild/protobuf";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { IncidentStatus, type CountItemsRequestSchema, type Incident, type Item, type SearchItemsRequestSchema } from "../gen/kernel/v1/kernel_pb";
import type { InboxTab } from "./inbox";
import { OPS, hookWords, incidentRefusalWords } from "./incidents";
import { refusalOf } from "./refusal";
import { fromNow } from "./when";

export const INCIDENTS_TAB = "incidents";

const PAGE = 50;

export type IncidentOrder = "oldest" | "newest";

// What the tab is showing: the order, and one hook or "" for any.
export type IncidentsView = { parent: string; order: IncidentOrder; hook: string };

// The Incidents tab, for a caller who holds ops; none otherwise. It is the
// ops list, not a role's queue: no Type needs to name the role.
export function incidentsTab(roles: readonly string[]): InboxTab[] {
  return roles.includes(OPS) ? [{ key: INCIDENTS_TAB, label: "Incidents", waitingOn: "", incidents: true }] : [];
}

const filterOf = (hook: string) => ({ incident: hook === "" ? {} : { hook } });

// The search a view sends: filter.incident (with its hook), oldest incident
// first (incident_opened) or newest, a page of 50.
export function incidentSearch(
  v: IncidentsView,
  page: { pageToken?: string; minSeq?: bigint } = {},
): MessageInitShape<typeof SearchItemsRequestSchema> {
  return {
    parent: v.parent,
    pageSize: PAGE,
    orderBy: v.order === "oldest" ? "incident_opened" : "incident_opened desc",
    filter: filterOf(v.hook),
    ...(page.pageToken ? { pageToken: page.pageToken } : {}),
    ...(page.minSeq ? { minSeq: page.minSeq } : {}),
  };
}

// The tab's number: every Item with an incident not yet closed, any hook.
export function incidentCount(parent: string): MessageInitShape<typeof CountItemsRequestSchema> {
  return { parent, filter: filterOf("") };
}

// "opened 3 h ago", from the incident's open time; "" without one.
export function openedLine(incident: Incident, now: Date): string {
  if (!incident.openTime) return "";
  const ago = fromNow(timestampDate(incident.openTime).toISOString(), now);
  return ago === "" ? "" : `opened ${ago}`;
}

// The hook filter's choices: the hooks of the rows' incidents, and the one
// chosen, each in words, by its words.
export function hookChoices(items: readonly Item[], chosen: string): { hook: string; label: string }[] {
  const hooks = new Set<string>();
  for (const it of items) for (const n of it.incidents) hooks.add(n.hook);
  if (chosen !== "") hooks.add(chosen);
  return [...hooks]
    .map((hook) => ({ hook, label: hookWords(hook) }))
    .sort((a, b) => (a.label < b.label ? -1 : a.label > b.label ? 1 : 0));
}

// Whether a row has an incident to retry.
export function hasOpen(it: Item): boolean {
  return it.incidents.some((n) => n.status === IncidentStatus.OPEN);
}

// What the bar's Retry sends: every open incident of the selected rows,
// in their order (a retrying one has nothing to press).
export function retryTargets(items: readonly Item[]): { item: Item; incident: Incident }[] {
  return items.flatMap((item) => item.incidents.filter((n) => n.status === IncidentStatus.OPEN).map((incident) => ({ item, incident })));
}

// One line of the bar's results: the row's title, the hook in words, and
// "running again", or the refusal in words, else its reason as it came.
export function retryLine(title: string, incident: Incident, err?: unknown): string {
  const head = `${title}: ${hookWords(incident.hook)}`;
  if (err === undefined) return `${head}: running again`;
  const r = refusalOf(err);
  return `${head}: ${incidentRefusalWords(err) ?? (r.reason || r.code)}`;
}
