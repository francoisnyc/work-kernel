// Incidents on the item page (docs/design.md, "Incidents for action hooks,
// as built"): an action hook that gave up, in words, the two moves that
// close one, and their refusals in words. The kernel decides who may: the
// page offers Retry to anyone who sees an incident (a customer never does)
// and Skip to those who hold ops, and says the kernel's refusal in words.
import { IncidentStatus, SkipReason, type Incident } from "../gen/kernel/v1/kernel_pb";
import { refusalOf } from "./refusal";

// The role that skips an incident.
export const OPS = "ops";

// A hook's ID in words: create_invoice is "Create invoice". The Type has
// no label for a hook, so its ID is all there is.
export function hookWords(hook: string): string {
  const words = hook.replace(/_/g, " ").trim();
  return words.charAt(0).toUpperCase() + words.slice(1);
}

// Why a hook last gave up, in words.
const reasonWords: Record<string, string> = {
  BUDGET_EXHAUSTED: "budget exhausted",
  ACTION_FAILED: "it failed",
};

// What the banner says of an incident.
export function incidentHeadline(incident: Incident): string {
  const hook = hookWords(incident.hook);
  if (incident.status === IncidentStatus.RETRYING) return `${hook} is running again`;
  const why = reasonWords[incident.reason] ?? incident.reason.toLowerCase().replace(/_/g, " ");
  return `${hook} did not finish (${why})`;
}

// Whether the page offers Skip: the caller holds ops.
export function offersSkip(roles: readonly string[]): boolean {
  return roles.includes(OPS);
}

// The two reasons a skip takes, in words, in this order.
export const skipChoices: readonly { reason: SkipReason; label: string }[] = [
  { reason: SkipReason.DONE_BY_HAND, label: "Done by hand" },
  { reason: SkipReason.NOT_NEEDED, label: "Not needed" },
];

const refusalWords: Record<string, string> = {
  INCIDENT_NOT_OPEN: "Someone has already retried or closed this. The page shows it as it is now.",
  STALE: "The Item changed since you read it. The page shows it as it is now; try again.",
  NOT_ALLOWED: "You may not do this on this Item.",
};

// A refusal of a retry or a skip, in words; undefined for any other (the
// page then shows the refusal as it came).
export function incidentRefusalWords(err: unknown): string | undefined {
  return refusalWords[refusalOf(err).reason];
}
