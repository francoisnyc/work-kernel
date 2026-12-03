// Ask a person, step 4: a service's request, shown as one. A service
// (service:<id>) is a program that acts as itself, for nobody; its row's
// badge reads "Service request · <name>", the name being its display name
// from the dev-token file, else its ID without "service:". An agent's
// request keeps its own badge.
import { describe, expect, test } from "vitest";
import { item, itemName, typeName } from "../test/fixtures";
import { parseDevServices, personName, type DevUser } from "./devusers";
import { agentMark, serviceBadge, serviceMark } from "./inbox";

const people: DevUser[] = [
  { name: "ana", token: "a", principal: "user:ana", namespace: "acme", roles: [] },
  { name: "bob", token: "b", principal: "user:bob", namespace: "acme", roles: [] },
];
const services = [{ name: "ask-worker", principal: "service:ask-worker", namespace: "acme", displayName: "Ask worker" }];
const nameOf = (p: string) => personName(p, people, services);

const row = (init: { creator?: string; creatorOnBehalfOf?: string; stateActor?: string; stateActorOnBehalfOf?: string }) =>
  item({ name: itemName(1), type: typeName("question", 3), state: "asked", ...init });

describe("serviceMark: is it a service's request", () => {
  test("a person created it and a person moved it: no", () => {
    expect(serviceMark(row({ creator: "user:ana", stateActor: "user:bob" }), nameOf)).toBeUndefined();
  });
  test("an agent created it: no (it is an agent's request)", () => {
    expect(serviceMark(row({ creator: "agent:triage-bot", creatorOnBehalfOf: "user:ana", stateActor: "agent:triage-bot" }), nameOf)).toBeUndefined();
  });
  test("a service created it: the service, by its display name", () => {
    expect(serviceMark(row({ creator: "service:ask-worker", stateActor: "service:ask-worker" }), nameOf)).toEqual({ service: "Ask worker" });
  });
  test("a service created it, a person moved it since: still the service's request", () => {
    expect(serviceMark(row({ creator: "service:ask-worker", stateActor: "user:bob" }), nameOf)).toEqual({ service: "Ask worker" });
  });
  test("a service without a display name: its ID without service:", () => {
    expect(serviceMark(row({ creator: "service:sweeper", stateActor: "service:sweeper" }), nameOf)).toEqual({ service: "sweeper" });
  });
  test("a service's request is no agent's", () => {
    expect(agentMark(row({ creator: "service:ask-worker", stateActor: "service:ask-worker" }), "user:ana", nameOf)).toBeUndefined();
  });
});

describe("serviceBadge", () => {
  test("Service request · its name", () => {
    expect(serviceBadge({ service: "Ask worker" })).toBe("Service request · Ask worker");
  });
});

describe("parseDevServices: the dev-token file's services", () => {
  test("the services, in the file's order, with their display names; people and agents left out", () => {
    expect(
      parseDevServices(`tokens:
  - {name: ana, token: a, principal: "user:ana", namespace: acme}
  - {name: bot, token: b, principal: "agent:triage-bot", namespace: acme, display_name: Triage agent}
  - {name: ask-worker, token: w, principal: "service:ask-worker", namespace: acme, display_name: Ask worker}
  - {name: sweeper, token: s, principal: "service:sweeper", namespace: acme}
`),
    ).toEqual([
      { name: "ask-worker", principal: "service:ask-worker", namespace: "acme", displayName: "Ask worker" },
      { name: "sweeper", principal: "service:sweeper", namespace: "acme", displayName: "" },
    ]);
  });
});
