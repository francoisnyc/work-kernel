// Item keys, step 2c (docs/design.md, "Item keys"): the apps show the key
// the kernel gives (Item.key). The stand-in (the space's key and the last
// 8 characters of the ID) is gone.
import { create } from "@bufbuild/protobuf";
import { ItemSchema } from "@gen/kernel/v1/kernel_pb";
import { expect, test } from "vitest";
import { containerKey, itemKey } from "./keys";
import * as labels from "./labels";
import { item, itemName, typeName } from "../test/fixtures";

test("an Item shows its key, as the kernel gives it", () => {
  const story = create(ItemSchema, { ...item("0193a1b2-0000-7000-8000-00003f9a1c2b", typeName("story", 3)), key: "PLAT-12" });
  expect(itemKey(story)).toBe("PLAT-12");
});

test("an Item without a key shows none: never a stand-in from its ID", () => {
  const story = item("0193a1b2-0000-7000-8000-00003f9a1c2b", typeName("story", 3));
  expect(itemKey(story)).toBe("");
});

test("a keyed space or desk shows its key", () => {
  const space = create(ItemSchema, { ...item("0193a1b2-0000-7000-8000-000000000001", typeName("space", 2), { fields: { f_name: "Platform" } }), key: "PLAT" });
  const desk = create(ItemSchema, { ...item("0193a1b2-0000-7000-8000-000000000002", typeName("desk", 5), { fields: { f_name: "IT" } }), key: "IT" });
  expect(containerKey(space)).toBe("PLAT");
  expect(containerKey(desk)).toBe("IT");
});

test("a space or desk of a version before keys shows its f_key", () => {
  const old = item("0193a1b2-0000-7000-8000-000000000003", typeName("space", 1), { fields: { f_key: "OLD", f_name: "Old" } });
  expect(containerKey(old)).toBe("OLD");
  expect(containerKey(item("0193a1b2-0000-7000-8000-000000000004", typeName("desk", 4), { fields: { f_name: "No key" } }))).toBe("");
});

test("the stand-in issueKey is gone", () => {
  expect("issueKey" in labels).toBe(false);
  expect(itemName("x")).toContain("/items/");
});
