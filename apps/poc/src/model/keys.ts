// Item keys, step 2c (docs/design.md, "Item keys"): the key an Item shows,
// as the kernel gives it (Item.key). Stubs until the build.
import type { Item } from "@gen/kernel/v1/kernel_pb";

// itemKey is the key an issue, a request or any Item shows: PLAT-12.
export function itemKey(_it: Item): string {
  return "";
}

// containerKey is a space's or a desk's key: PLAT. A container of a
// version before keys (space@1, desk@1 to @4) shows its f_key instead.
export function containerKey(_it: Item): string {
  return "";
}
