package itemservice

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
)

// Incidents (docs/design.md, "Next step: incidents"): an action hook that
// gave up (budget_exhausted, action_failed) opens an incident on the Item,
// in the transaction that records its hook_failed. A retry runs the hook
// again under its own key, reading its inputs again; a skip (ops only)
// closes it without running the hook, and the action counts as complete
// for its entry. While an incident is open the Item says so (Get) and
// refuses a migrate.

// errNotBuilt is the stubs' answer until the step is built.
var errNotBuilt = errors.New("incidents: not built yet")

// RetryIncidentRequest asks for an incident's hook to run again.
type RetryIncidentRequest struct {
	IdempotencyKey string
	Principal      item.Principal
	ItemID         uuid.UUID
	IncidentID     uuid.UUID
	// ExpectedItemSeq and ExpectedContentSeq are the optional if-matches,
	// as on an update; zero means no check.
	ExpectedItemSeq    int64 `json:",omitempty"`
	ExpectedContentSeq int64 `json:",omitempty"`
}

// SkipIncidentRequest closes an incident without running its hook.
type SkipIncidentRequest struct {
	IdempotencyKey     string
	Principal          item.Principal
	ItemID             uuid.UUID
	IncidentID         uuid.UUID
	Reason             string // lifecycle.SkipDoneByHand or SkipNotNeeded
	ExpectedItemSeq    int64  `json:",omitempty"`
	ExpectedContentSeq int64  `json:",omitempty"`
}

// PendingRetry is a retry asked for and not yet ended: what the workflow
// needs to run the hook again, opaque IDs only.
type PendingRetry struct {
	Hook          string
	CauseSeq      int64 // the event the action is bound to
	RetrySeq      int64 // the incident_retried event
	CorrelationID string
	Hop           int // of the incident_retried event
}

// RetryIncident runs an incident's hook again. Stub: Phase B.
func (k *Service) RetryIncident(ctx context.Context, req RetryIncidentRequest) (WriteResult, error) {
	return WriteResult{}, errNotBuilt
}

// SkipIncident closes an incident without running its hook. Stub: Phase B.
func (k *Service) SkipIncident(ctx context.Context, req SkipIncidentRequest) (WriteResult, error) {
	return WriteResult{}, errNotBuilt
}
