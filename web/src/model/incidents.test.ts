// Incidents in words (docs/design.md, "Incidents for action hooks, as
// built"): the banner's headline, who is offered Skip, the skip reasons,
// and the refusals of a retry or a skip in words.
import { create } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import { expect, test } from "vitest";
import { IncidentSchema, IncidentStatus, SkipReason } from "../gen/kernel/v1/kernel_pb";
import { refusal } from "../test/fixtures";
import { hookWords, incidentHeadline, incidentRefusalWords, offersSkip, skipChoices } from "./incidents";

const incident = (status: IncidentStatus, reason: string, hook = "create_invoice") =>
  create(IncidentSchema, { name: "namespaces/acme/items/i/incidents/n", hook, status, reason, causeSeq: 5n });

test.each([
  ["create_invoice", "Create invoice"],
  ["notify_approved", "Notify approved"],
  ["place", "Place"],
])("the hook %s in words is %s", (hook, words) => {
  expect(hookWords(hook)).toBe(words);
});

test("an open incident says what did not finish, and why", () => {
  expect(incidentHeadline(incident(IncidentStatus.OPEN, "BUDGET_EXHAUSTED"))).toBe(
    "Create invoice did not finish (budget exhausted)",
  );
  expect(incidentHeadline(incident(IncidentStatus.OPEN, "ACTION_FAILED"))).toBe("Create invoice did not finish (it failed)");
});

test("a retrying incident says it is running again", () => {
  expect(incidentHeadline(incident(IncidentStatus.RETRYING, "BUDGET_EXHAUSTED"))).toBe("Create invoice is running again");
});

test("Skip is offered to those who hold ops, and to nobody else", () => {
  expect(offersSkip(["ops"])).toBe(true);
  expect(offersSkip(["desk_agent", "ticket_admin", "ops"])).toBe(true);
  expect(offersSkip(["approver"])).toBe(false);
  expect(offersSkip([])).toBe(false);
});

test("a skip takes one of two reasons, in this order", () => {
  expect(skipChoices).toEqual([
    { reason: SkipReason.DONE_BY_HAND, label: "Done by hand" },
    { reason: SkipReason.NOT_NEEDED, label: "Not needed" },
  ]);
});

test.each([
  [Code.FailedPrecondition, "INCIDENT_NOT_OPEN", "Someone has already retried or closed this. The page shows it as it is now."],
  [Code.Aborted, "STALE", "The Item changed since you read it. The page shows it as it is now; try again."],
  [Code.PermissionDenied, "NOT_ALLOWED", "You may not do this on this Item."],
])("a refusal %s %s is said in words", (code, reason, words) => {
  expect(incidentRefusalWords(refusal(code, reason))).toBe(words);
});

test("any other refusal is left to the page to show as it came", () => {
  expect(incidentRefusalWords(refusal(Code.NotFound, "NOT_FOUND"))).toBeUndefined();
  expect(incidentRefusalWords(new TypeError("Failed to fetch"))).toBeUndefined();
});
