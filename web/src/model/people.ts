// People's names for the page (the Inbox for people, PR 2b). The kernel
// has no display names (design.md, "PoC apps as built", gap 1): a name
// comes from the dev-token file where the page has it, else the ID.
import type { Type } from "../gen/kernel/v1/kernel_pb";
import type { DevAgent, DevUser } from "./devusers";

// The dev-token file's `name`, capitalised ("sam" is "Sam"); for an agent,
// its `display_name` (the Inbox, the look); the principal's ID when the
// file does not have them. The kernel's own actors (words everywhere) are
// named by the Type they act for, read from types: "Access request
// (automatic)" for reaction:access_request:fulfil.
export function personName(
  principal: string,
  people: readonly DevUser[],
  agents: readonly DevAgent[] = [],
  types: readonly Type[] = [],
): string {
  const automatic = automaticName(principal, types);
  if (automatic) return automatic;
  const agent = agents.find((a) => a.principal === principal)?.displayName;
  if (agent) return agent;
  const name = people.find((p) => p.principal === principal)?.name;
  return name ? name.charAt(0).toUpperCase() + name.slice(1) : principal;
}

// The kernel's own actors (words everywhere): a reaction
// (reaction:<type>:<id>) or a hook (hook:<type>@v<n>:<id>) by its Type's
// label (the newest version's that has one), else the type ID
// made readable, then "(automatic)"; the timer "Timer (automatic)"; any
// other system actor "System (automatic)". undefined for anyone else.
export function automaticName(principal: string, types: readonly Type[] = []): string | undefined {
  const [kind, rest = ""] = principal.split(/:(.*)/s);
  if (kind === "system") return rest === "timer" ? "Timer (automatic)" : "System (automatic)";
  if (kind !== "reaction" && kind !== "hook") return undefined;
  const typeId = rest.split(/[:@]/)[0] ?? "";
  if (typeId === "") return undefined;
  // The newest version's label, as typeLabel reads a Type's (a reaction of
  // an old version still names the Type).
  let newest: Type | undefined;
  for (const t of types) if (t.typeId === typeId && t.label !== "" && (!newest || t.version > newest.version)) newest = t;
  return `${newest?.label ?? readable(typeId)} (automatic)`;
}

// "access_request" is "Access request".
function readable(id: string): string {
  const words = id.replaceAll("_", " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

// Whether a principal is one of the kernel's own actors (system, reaction, hook).
export function isAutomatic(principal: string): boolean {
  return /^(system|reaction|hook):/.test(principal);
}
