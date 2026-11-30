// "Ask a person", step 1, in the browser against the compose stack: an
// agent asks, a person answers in the Inbox, the agent reads the answer.
//
//   1. triage-bot, for ana, asks bob which day suits the release: bob's
//      row reads "Asked: you" and "Agent request · for Ana"; in its panel
//      the choices are the agent's words, Answer asks for the answer in
//      place; the agent then reads it.
//   2. triage-bot asks the approvers to approve a refund of 5000: bob says
//      "Not yet" with a note (the agent reads it, still pending), then
//      approves 500 for order 42, typed in place; the agent reads the
//      approved 500, not the 5000 it proposed.
//
// Run: docker compose up -d --build --wait, then `npm run e2e` in web/.
import { expect, test, type Page } from "@playwright/test";
import type { Item } from "../src/gen/kernel/v1/kernel_pb";
import type { Api } from "./seed";
import { askBob, askingBot, proposeRefund, withdrawAsked } from "./seed-ask";

const run = Date.now().toString(36);
const left: Item[] = [];
let bot: Api | undefined;
test.afterAll(async () => {
  if (bot) await withdrawAsked(bot, left);
});

async function openInbox(page: Page, name: string) {
  await page.goto("/");
  await page.getByLabel("Act as").selectOption(name);
  await expect(page.getByRole("banner")).toContainText(`acting as ${name}`);
  await page.getByRole("link", { name: "Inbox" }).click();
  await expect(page.getByRole("heading", { name: "Inbox", level: 1 })).toBeVisible();
}

const inbox = (page: Page) => page.getByRole("region", { name: "Inbox" });
const row = (page: Page, title: string) => inbox(page).locator("ul[aria-label] > li").filter({ hasText: title });

test("bob answers triage-bot's question from the Inbox; the agent reads the answer", async ({ page, baseURL }) => {
  bot = await askingBot(baseURL!);
  const title = `Which day suits release ${run}?`;
  const q = await askBob(bot, title);
  left.push(q);

  await openInbox(page, "bob");
  await page.getByLabel("Order").selectOption("Newest waiting first");
  await expect(row(page, title)).toContainText("Asked: you");
  await expect(row(page, title)).toContainText("Agent request · for Ana");

  await inbox(page).getByRole("link", { name: title, exact: true }).click();
  const aside = page.getByRole("complementary", { name: title });
  const wrote = aside.getByRole("region", { name: "What the agent wrote" });
  await expect(wrote).toContainText("Tuesday");
  await expect(wrote).toContainText("Thursday");
  await aside.getByRole("group", { name: "Moves" }).getByRole("button", { name: "Answer" }).click();
  await aside.getByLabel(/^Answer/).fill("Thursday");
  await aside.getByRole("button", { name: /confirm/i }).click();
  await expect(page.getByRole("status")).toContainText("APPLIED");
  await expect(page.getByRole("alert")).toHaveCount(0);

  const read = (await bot.getItem({ name: q.name })).item!;
  expect(read.state).toBe("answered");
  expect(read.fields?.f_answer).toBe("Thursday");
});

test("bob says Not yet, then approves 500 of the 5000 triage-bot proposed; the agent reads 500", async ({ page, baseURL }) => {
  bot = await askingBot(baseURL!);
  const title = `Refund ${run}`;
  const a = await proposeRefund(bot, title, 5000);
  left.push(a);

  await openInbox(page, "bob");
  await page.getByLabel("Order").selectOption("Newest waiting first");
  await page.getByRole("tab", { name: /approver/i }).click();
  await expect(row(page, title)).toContainText("Agent request · for Ana");
  await inbox(page).getByRole("link", { name: title, exact: true }).click();
  let aside = page.getByRole("complementary", { name: title });
  await expect(aside.getByRole("region", { name: "What the agent wrote" })).toContainText("5000");

  await aside.getByRole("group", { name: "Moves" }).getByRole("button", { name: "Not yet" }).click();
  await aside.getByLabel(/Note/).fill("Send me the photo first.");
  await aside.getByRole("button", { name: /confirm/i }).click();
  await expect(page.getByRole("status")).toContainText("APPLIED");
  let read = (await bot.getItem({ name: a.name })).item!;
  expect(read.state).toBe("pending");
  expect(read.fields?.f_note).toBe("Send me the photo first.");

  await page.reload();
  await page.getByRole("tab", { name: /approver/i }).click();
  await inbox(page).getByRole("link", { name: title, exact: true }).click();
  aside = page.getByRole("complementary", { name: title });
  await aside.getByRole("group", { name: "Moves" }).getByRole("button", { name: "Approve" }).click();
  await aside.getByLabel(/Approved target/).fill("order 42");
  await aside.getByLabel(/Approved amount/).fill("500");
  await aside.getByRole("button", { name: /confirm/i }).click();
  await expect(page.getByRole("status")).toContainText("APPLIED");
  await expect(page.getByRole("alert")).toHaveCount(0);

  read = (await bot.getItem({ name: a.name })).item!;
  expect(read.state).toBe("approved");
  expect(read.fields?.f_approved_amount).toBe("500");
  expect(read.fields?.f_amount).toBe("5000");
});
