package lifecycle

import "github.com/francoisnyc/work-kernel/internal/typedef"

// Incidents for action hooks (docs/design.md, "Next step: incidents"):
// when an action hook gives up, an incident opens on the Item so that
// nothing is dropped and someone can act. Two moves close it: a retry runs
// the hook again under its own key, reading its inputs again; a skip (ops
// only) gives the effect up on purpose. The pure rules are here.

// The ops of the events the two moves write.
const (
	OpIncidentRetried = "incident_retried" // someone asked for an action hook to run again
	OpHookSkipped     = "hook_skipped"     // ops gave an action hook's effect up on purpose
)

// IncidentNotOpen is the Rejection code for a retry or a skip of an
// incident that is not open (a retry is running, or it is closed).
const IncidentNotOpen Code = "incident_not_open"

// The codes a skip takes, never free text.
const (
	SkipDoneByHand = "done_by_hand" // someone made the effect by hand
	SkipNotNeeded  = "not_needed"   // the effect is no longer wanted
)

// OpensIncident says whether a hook that gave up with this hook_failed
// reason opens an incident. Stub: Phase B.
func OpensIncident(h typedef.Hook, reason string) bool {
	return false
}

// ValidSkipReason says whether code is one a skip takes. Stub: Phase B.
func ValidSkipReason(code string) bool {
	return false
}

// RetryFailedKey is the key of the hook_failed a retry records when it
// gives up too. Stub: Phase B.
func RetryFailedKey(item string, cause int64, hook string, retry int64) string {
	return ""
}
