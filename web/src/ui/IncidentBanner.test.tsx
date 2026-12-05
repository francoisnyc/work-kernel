// One incident's banner (docs/design.md, "Incidents for action hooks, as
// built"): what did not finish and why, in words; Retry while it is open;
// Skip with a reason for ops only; nothing to press while a retry runs; a
// refusal in words, or as it came.
import { create } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import { IncidentSchema, IncidentStatus, SkipReason } from "../gen/kernel/v1/kernel_pb";
import { refusal } from "../test/fixtures";
import { IncidentBanner } from "./IncidentBanner";

const open = create(IncidentSchema, {
  name: "namespaces/acme/items/i/incidents/n",
  hook: "create_invoice",
  status: IncidentStatus.OPEN,
  reason: "BUDGET_EXHAUSTED",
  causeSeq: 5n,
});
const retrying = create(IncidentSchema, { ...open, status: IncidentStatus.RETRYING });

function show(props: Partial<Parameters<typeof IncidentBanner>[0]> = {}) {
  const onRetry = vi.fn(async () => {});
  const onSkip = vi.fn(async (_r: SkipReason) => {});
  render(<IncidentBanner incident={open} canSkip={false} onRetry={onRetry} onSkip={onSkip} {...props} />);
  return { onRetry, onSkip };
}

const banner = () => screen.getByRole("region", { name: "Create invoice did not finish (budget exhausted)" });

test("an open incident: what did not finish and why, and Retry", async () => {
  const { onRetry } = show();
  expect(banner()).toBeInTheDocument();
  await userEvent.click(within(banner()).getByRole("button", { name: "Retry" }));
  expect(onRetry).toHaveBeenCalledTimes(1);
});

test("Skip is not offered to someone without ops", () => {
  show();
  expect(within(banner()).queryByRole("button", { name: "Skip" })).not.toBeInTheDocument();
  expect(within(banner()).queryByRole("combobox")).not.toBeInTheDocument();
});

test("ops skips with a reason, chosen from the two", async () => {
  const { onSkip, onRetry } = show({ canSkip: true });
  const reason = within(banner()).getByRole("combobox", { name: "Why skip it" });
  expect(within(reason).getAllByRole("option").map((o) => o.textContent)).toEqual(["Done by hand", "Not needed"]);
  await userEvent.selectOptions(reason, "Not needed");
  await userEvent.click(within(banner()).getByRole("button", { name: "Skip" }));
  expect(onSkip).toHaveBeenCalledWith(SkipReason.NOT_NEEDED);
  expect(onRetry).not.toHaveBeenCalled();
});

test("while a retry runs: it says so, and offers nothing to press", () => {
  show({ incident: retrying, canSkip: true });
  const b = screen.getByRole("region", { name: "Create invoice is running again" });
  expect(within(b).queryByRole("button")).not.toBeInTheDocument();
});

test("a refusal it knows is said in words", async () => {
  show({ onRetry: vi.fn(async () => Promise.reject(refusal(Code.FailedPrecondition, "INCIDENT_NOT_OPEN"))) });
  await userEvent.click(within(banner()).getByRole("button", { name: "Retry" }));
  expect(await within(banner()).findByRole("alert")).toHaveTextContent(
    "Someone has already retried or closed this. The page shows it as it is now.",
  );
});

test("any other refusal is shown as it came", async () => {
  show({ onRetry: vi.fn(async () => Promise.reject(refusal(Code.Internal, "INTERNAL"))) });
  await userEvent.click(within(banner()).getByRole("button", { name: "Retry" }));
  expect(await within(banner()).findByRole("alert")).toHaveTextContent("INTERNAL");
});

test("Retry is pressed once: it is disabled until the answer", async () => {
  let done = () => {};
  const onRetry = vi.fn(() => new Promise<void>((r) => (done = r)));
  show({ onRetry });
  const retry = within(banner()).getByRole("button", { name: "Retry" });
  await userEvent.click(retry);
  expect(retry).toBeDisabled();
  done();
});
