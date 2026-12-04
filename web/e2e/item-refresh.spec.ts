// The browser test of the item-page refresh step (2026-12-04), against the
// compose stack: the page catches up when someone else, or a reaction,
// writes after it loaded.
//
//   ana has her incident's page open (its two goals listed). sam starts
//   it, resolves it and reopens it; reopening makes a reaction create a
//   new resolution goal a moment later. ana's page shows the new state and
//   the third goal, and says it was updated, without her pressing Refresh.
//
// Run: docker compose up -d --build --wait, then `npm run e2e` in web/.
import { expect, test, type Page } from "@playwright/test";
import { randomUUID } from "node:crypto";
import { api, idOf, seedIncident } from "./seed";

const run = Date.now().toString(36);

async function actAs(page: Page, name: string) {
  await page.goto("/");
  await page.getByLabel("Act as").selectOption(name);
  await expect(page.getByRole("banner")).toContainText(`acting as ${name}`);
}

test("ana's open incident page shows sam's moves and the goal a reaction created, without a Refresh", async ({ page, baseURL }) => {
  const seeded = await seedIncident(baseURL!, `${run}r`);
  const sam = api(baseURL!, "sam");
  const name = seeded.incident.name;

  await actAs(page, "ana");
  await page.goto(`/#/items/${idOf(seeded.incident)}`);
  await expect(page.getByTestId("item-state")).toHaveText("new");
  const goals = page.getByRole("list", { name: "Contained Items" }).getByRole("listitem").filter({ hasText: "sla_goal@1" });
  await expect(goals).toHaveCount(2);
  await expect(page.getByText(/updated \d\d:\d\d:\d\d/)).toHaveCount(0);

  // sam, elsewhere: start, resolve, reopen.
  await sam.transitionItem({ name, requestId: randomUUID(), toState: "in_progress" });
  await sam.transitionItem({ name, requestId: randomUUID(), toState: "resolved", fields: { f_resolution: "fixed" } });
  await sam.transitionItem({ name, requestId: randomUUID(), toState: "in_progress" });

  // ana's page catches up by itself: no Refresh is pressed.
  await expect(page.getByTestId("item-state")).toHaveText("in_progress", { timeout: 15_000 });
  await expect(goals).toHaveCount(3, { timeout: 15_000 });
  await expect(page.getByText(/updated \d\d:\d\d:\d\d/)).toBeVisible();
});
