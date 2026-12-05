package lifecycle

import (
	"fmt"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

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
// reason opens an incident: an action hook run by entering a state or by
// an applied reaction, whose budget ran out (budget_exhausted) or that
// failed for good (action_failed). Not a key conflict (the duplicate exists;
// running again cannot help), nobody to tell (by design), a cause not
// confirmed (forged), an acting timer's run (Later), an enrich hook (it
// follows its input) or a check (it fails closed).
func OpensIncident(h typedef.Hook, reason string) bool {
	if h.Kind != typedef.HookAction || (h.On != typedef.OnEnter && h.On != typedef.OnReaction) {
		return false
	}
	return reason == "budget_exhausted" || reason == "action_failed"
}

// ValidSkipReason says whether code is one a skip takes.
func ValidSkipReason(code string) bool {
	return code == SkipDoneByHand || code == SkipNotNeeded
}

// RetryFailedKey is the key of the hook_failed a retry records when it
// gives up too: one per retry. The first run's record took
// hook_failed:<item>:<cause>:<hook>, and the hook's own key stays free for
// its write-back.
func RetryFailedKey(item string, cause int64, hook string, retry int64) string {
	return fmt.Sprintf("hook_failed:%s:%d:%s:r%d", item, cause, hook, retry)
}
