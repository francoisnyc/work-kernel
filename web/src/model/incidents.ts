// Incidents on the item page (docs/design.md, "Incidents for action hooks,
// as built"): an action hook that gave up, in words, the two moves that
// close one, and their refusals in words. The kernel decides who may: the
// page offers Retry to anyone who sees an incident (a customer never does)
// and Skip to those who hold ops, and says the kernel's refusal in words.
import type { Incident, SkipReason } from "../gen/kernel/v1/kernel_pb";

// The role that skips an incident.
export const OPS = "ops";

// A hook's ID in words: create_invoice is "Create invoice". Stub: Phase B.
export function hookWords(hook: string): string {
  return hook;
}

// What the banner says of an incident. Stub: Phase B.
export function incidentHeadline(incident: Incident): string {
  return incident.name;
}

// Whether the page offers Skip: the caller holds ops. Stub: Phase B.
export function offersSkip(roles: readonly string[]): boolean {
  return false;
}

// The two reasons a skip takes, in words, in this order. Stub: Phase B.
export const skipChoices: readonly { reason: SkipReason; label: string }[] = [];

// A refusal of a retry or a skip, in words; undefined for any other (the
// page then shows the refusal as it came). Stub: Phase B.
export function incidentRefusalWords(err: unknown): string | undefined {
  return undefined;
}
