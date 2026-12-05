// "Ask a person", step 1: what the journey needs before the browser opens,
// made through the public API as an agent would make it. triage-bot, in a
// session it starts for ana (the grant in dev-tokens.example.yaml), asks
// with CreateItem and reads its answers with GetItem. A file of its own,
// beside seed.ts, which this step does not change.
import { createClient, type Interceptor } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import { parse } from "yaml";
import { ItemService, type Item } from "../src/gen/kernel/v1/kernel_pb";
import type { Api } from "./seed";

const NS = "namespaces/acme";
export const questionV1 = `${NS}/types/question/versions/5`;
export const actionApprovalV1 = `${NS}/types/action_approval/versions/6`;

// triage-bot, acting for ana, over the namespace, as a server-run agent:
// its own token, then the session header.
export async function askingBot(baseURL: string): Promise<Api> {
  const doc = parse(readFileSync(new URL("../../dev-tokens.example.yaml", import.meta.url), "utf8")) as {
    tokens: { name: string; token: string }[];
  };
  const tok = doc.tokens.find((t) => t.name === "triage-bot");
  if (!tok) throw new Error("no dev agent triage-bot");
  const client = (session: string): Api => {
    const auth: Interceptor = (next) => (req) => {
      req.header.set("Authorization", `Bearer ${tok.token}`);
      if (session !== "") req.header.set("Pli-Agent-Session", session);
      return next(req);
    };
    return createClient(ItemService, createConnectTransport({ baseUrl: `${baseURL}/api`, interceptors: [auth] }));
  };
  const started = await client("").startAgentSession({
    parent: NS,
    actingFor: "user:ana",
    scopes: [NS],
    powers: ["read", "create", "edit_fields", "transition:*"],
  });
  return client(started.session!.id);
}

// The agent asks bob a question, with two choices.
export async function askBob(bot: Api, question: string): Promise<Item> {
  const res = await bot.createItem({
    parent: NS,
    requestId: randomUUID(),
    type: questionV1,
    fields: { f_question: question, f_context: "The freeze starts Friday.", f_choices: ["Tuesday", "Thursday"], f_recommended: "Thursday", f_to: "user:bob" },
  });
  return res.item!;
}

// The agent asks the approvers to approve a refund of amount.
export async function proposeRefund(bot: Api, action: string, amount: number): Promise<Item> {
  const res = await bot.createItem({
    parent: NS,
    requestId: randomUUID(),
    type: actionApprovalV1,
    fields: { f_action: action, f_target: "order 42", f_amount: String(amount), f_why: "The parcel arrived broken." },
  });
  return res.item!;
}

// The agent withdraws what is still open. Failures are not the journey's.
export async function withdrawAsked(bot: Api, items: Item[]): Promise<void> {
  await Promise.allSettled(items.map((it) => bot.transitionItem({ name: it.name, requestId: randomUUID(), toState: "withdrawn" })));
}
