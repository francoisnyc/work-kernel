// @vitest-environment node
// Ask a person, step 4: the dev stack's service, from the real dev-token
// file the stack mounts.
import { readFileSync } from "node:fs";
import { expect, test } from "vitest";
import { parseDevServices, parseDevUsers } from "./devusers";

const file = readFileSync(new URL("../../../dev-tokens.example.yaml", import.meta.url), "utf8");

test("the example file runs one service: ask-worker, named Ask worker", () => {
  expect(parseDevServices(file)).toEqual([
    { name: "ask-worker", principal: "service:ask-worker", namespace: "acme", displayName: "Ask worker" },
  ]);
});

test("a service is no user the picker offers", () => {
  expect(parseDevUsers(file).some((u) => u.principal.startsWith("service:"))).toBe(false);
});
