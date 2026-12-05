// One incident on the item page: an action hook that gave up, in words,
// with Retry (the kernel decides who may) and, for ops, Skip with a
// reason. A refusal is said in words (incidentRefusalWords), else shown as
// it came (RefusalView).
import type { ReactElement } from "react";
import type { Incident, SkipReason } from "../gen/kernel/v1/kernel_pb";

export type IncidentBannerProps = {
  incident: Incident;
  // The caller holds ops: Skip is offered.
  canSkip: boolean;
  onRetry: () => Promise<void>;
  onSkip: (reason: SkipReason) => Promise<void>;
};

// Stub: Phase B.
export function IncidentBanner(_props: IncidentBannerProps): ReactElement {
  return <></>;
}
