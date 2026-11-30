// Words everywhere: the kernel's own actors on the screen. A reaction or
// a hook is named by the Type it acts for, by that Type's label (the
// newest version's that has one, as typeLabel reads it), else its ID made
// readable, and "(automatic)": reaction:access_request:fulfil is "Access
// request (automatic)". The timer is "Timer (automatic)". People and
// agents are named as before. The row's "asks" line says where an Item
// an automatic actor made comes from: "From Access request (automatic)".
import { create } from "@bufbuild/protobuf";
import { describe, expect, test } from "vitest";
import { TypeSchema, type Type } from "../gen/kernel/v1/kernel_pb";
import { item, itemName, typeName } from "../test/fixtures";
import { Session, type Api } from "../app/session";
import type { DevAgent, DevUser } from "./devusers";
import { askedLine } from "./inbox";
import { personName } from "./people";

const type = (id: string, version: number, label = ""): Type =>
  create(TypeSchema, { name: typeName(id, version), typeId: id, version, label });

// access_request: only the newest version has a label; incident: one
// label; fulfilment_task: none here.
const types = [type("access_request", 1), type("access_request", 5, "Access request"), type("incident", 3, "Incident")];
const people: DevUser[] = [{ name: "ana", token: "t-ana", principal: "user:ana", namespace: "acme", roles: [] }];
const agents: DevAgent[] = [{ name: "triage-bot", principal: "agent:triage-bot", namespace: "acme", displayName: "Triage agent" }];

describe("the kernel's own actors", () => {
  test("a reaction reads as its Type's label, the newest version's", () => {
    expect(personName("reaction:access_request:fulfil", people, agents, types)).toBe("Access request (automatic)");
  });
  test("a hook reads as its Type's label", () => {
    expect(personName("hook:incident@v3:enrich", people, agents, types)).toBe("Incident (automatic)");
  });
  test("a Type with no label, or one the page does not have, reads as its ID made readable", () => {
    expect(personName("reaction:fulfilment_task:close", people, agents, types)).toBe("Fulfilment task (automatic)");
    expect(personName("reaction:leave_balance:refund", people, agents, [])).toBe("Leave balance (automatic)");
  });
  test("the timer", () => {
    expect(personName("system:timer", people, agents, types)).toBe("Timer (automatic)");
  });
  test("people and agents are named as before", () => {
    expect(personName("user:ana", people, agents, types)).toBe("Ana");
    expect(personName("agent:triage-bot", people, agents, types)).toBe("Triage agent");
    expect(personName("user:zoe", people, agents, types)).toBe("user:zoe");
  });
  test("the session names them from its Types", () => {
    const session = new Session(people[0]!, {} as Api, types, [], people, agents);
    expect(session.nameOf("reaction:access_request:fulfil")).toBe("Access request (automatic)");
  });
});

describe("the asks line of an Item an automatic actor made", () => {
  const nameOf = (p: string) => personName(p, people, agents, types);
  test("says where it comes from", () => {
    const made = item({ name: itemName(7), type: typeName("fulfilment_task", 2), state: "open", creator: "reaction:access_request:fulfil" });
    expect(askedLine(made, "user:sam", nameOf)).toBe("From Access request (automatic)");
  });
  test("a person's still asks", () => {
    const asked = item({ name: itemName(8), type: typeName("ticket", 10), state: "triage", creator: "user:ana" });
    expect(askedLine(asked, "user:sam", nameOf)).toBe("Ana asks");
  });
});
