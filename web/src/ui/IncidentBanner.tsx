// One incident on the item page: an action hook that gave up, in words,
// with Retry (the kernel decides who may) and, for ops, Skip with a
// reason. A refusal is said in words (incidentRefusalWords), else shown as
// it came (RefusalView). While a retry runs there is nothing to press.
import { useState, type ReactElement } from "react";
import { IncidentStatus, SkipReason, type Incident } from "../gen/kernel/v1/kernel_pb";
import { incidentHeadline, incidentRefusalWords, skipChoices } from "../model/incidents";
import { RefusalView } from "./RefusalView";

export type IncidentBannerProps = {
  incident: Incident;
  // The caller holds ops: Skip is offered.
  canSkip: boolean;
  onRetry: () => Promise<void>;
  onSkip: (reason: SkipReason) => Promise<void>;
};

export function IncidentBanner({ incident, canSkip, onRetry, onSkip }: IncidentBannerProps): ReactElement {
  const headline = incidentHeadline(incident);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>();
  const [reason, setReason] = useState<SkipReason>(skipChoices[0]!.reason);
  const open = incident.status === IncidentStatus.OPEN;

  async function act(call: () => Promise<void>) {
    setBusy(true);
    setError(undefined);
    try {
      await call();
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }

  const words = error === undefined ? undefined : incidentRefusalWords(error);
  return (
    <section aria-label={headline} className="incident">
      <p>
        <strong>{headline}</strong>
      </p>
      {open && (
        <p>
          <button type="button" disabled={busy} onClick={() => act(onRetry)}>
            Retry
          </button>
          {canSkip && (
            <>
              {" "}
              <label>
                Why skip it{" "}
                <select value={reason} disabled={busy} onChange={(e) => setReason(Number(e.target.value) as SkipReason)}>
                  {skipChoices.map((c) => (
                    <option key={c.reason} value={c.reason}>
                      {c.label}
                    </option>
                  ))}
                </select>
              </label>{" "}
              <button type="button" disabled={busy} onClick={() => act(() => onSkip(reason))}>
                Skip
              </button>
            </>
          )}
        </p>
      )}
      {error !== undefined &&
        (words !== undefined ? (
          <p role="alert" className="refusal">
            {words}
          </p>
        ) : (
          <RefusalView error={error} />
        ))}
    </section>
  );
}
