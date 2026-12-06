// Tests for incidents in the Item workflow, with fake activities: a retry
// of an action hook that gave up (docs/design.md, "Next step: incidents").
//
// An incident_retried event (the relay's Event.Hook and Event.CauseSeq)
// runs the action hook again for the event it is bound to, under the
// hook's own key, with RetrySeq naming the retry; one hop below the retry,
// in its correlation. It runs whatever the Item's state, as any action.
// If it gives up, HookFailed is called as for a first run, with RetrySeq
// (the activity derives the retry's own key). A run loaded with retries
// asked for (LoadItem's PendingRetries: a run started by the retry loads
// it as applied) runs them; the same retry delivered and loaded runs once.
//
// A run started before the change keeps the old rule (workflow.GetVersion,
// change ID "incident-retry"): a retry event runs nothing.
package workflow_test

import (
	"reflect"
	"slices"
	"testing"

	"go.temporal.io/sdk/workflow"

	wf "github.com/francoisnyc/work-kernel/internal/workflow"
)

// retryEvent is a person's retry (seq) of the invoice action bound to the
// entry at cause.
func retryEvent(seq, cause int64, corr string) wf.Event {
	return wf.Event{Seq: seq, Op: "incident_retried", Hook: "invoice", CauseSeq: cause, CorrelationID: corr}
}

// retryInput is what RunAction gets for that retry: the entry's key, the
// retry's correlation, one hop below it.
func retryInput(cause, retry int64, corr string) wf.HookInput {
	in := actionInput(cause, corr, 1)
	in.RetrySeq = retry
	return in
}

// The run is alive in done (a later event arrives with the start); the
// retry of the action bound to the entry at 6 runs it once, under the
// entry's key, with the retry named.
func TestIncidentRetry_RunsTheActionAgainForItsCause(t *testing.T) {
	h := newActionHarness(t, invoicedSnapshot("done", 7, 7))
	h.deliver(0, retryEvent(8, 6, "corr-8"))
	h.runToCompletion()

	if len(h.action) != 1 || !reflect.DeepEqual(h.action[0].In, retryInput(6, 8, "corr-8")) {
		t.Errorf("RunAction calls = %+v\nwant one: %+v", h.action, retryInput(6, 8, "corr-8"))
	}
	if len(h.failed) != 0 {
		t.Errorf("HookFailed calls = %+v, want none", h.failed)
	}
}

// A retry that gives up records hook_failed as a first run does, for the
// same input: the activity keys it by the retry.
func TestIncidentRetry_GivingUpRecordsHookFailedForTheRetry(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		reason string
	}{
		"budget ran out":  {failing(), "budget_exhausted"},
		"failed for good": {failedForGood(), "action_failed"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newActionHarness(t, invoicedSnapshot("done", 7, 7))
			h.actionErr["invoice"] = c.err
			h.deliver(0, retryEvent(8, 6, "corr-8"))
			h.runToCompletion()

			want := wf.HookFailedInput{Hook: retryInput(6, 8, "corr-8"), Reason: c.reason}
			if len(h.failed) != 1 || !reflect.DeepEqual(h.failed[0], want) {
				t.Errorf("HookFailed calls = %+v\nwant one: %+v", h.failed, want)
			}
		})
	}
}

// A run started by the retry loads it as applied; LoadItem reports it in
// PendingRetries, and the run runs it.
func TestIncidentRetry_LoadedRetriesRun(t *testing.T) {
	s := invoicedSnapshot("done", 8, 7)
	s.PendingRetries = []wf.PendingRetry{{HookID: "invoice", CauseSeq: 6, RetrySeq: 8, CorrelationID: "corr-8"}}
	h := newActionHarness(t, s)
	h.runToCompletion()

	if len(h.action) != 1 || !reflect.DeepEqual(h.action[0].In, retryInput(6, 8, "corr-8")) {
		t.Errorf("RunAction calls = %+v\nwant one: %+v", h.action, retryInput(6, 8, "corr-8"))
	}
}

// A retry both loaded and delivered (the run was started by an earlier
// event, and the relay redelivers) runs once.
func TestIncidentRetry_LoadedAndDelivered_RunsOnce(t *testing.T) {
	s := invoicedSnapshot("done", 7, 7)
	s.PendingRetries = []wf.PendingRetry{{HookID: "invoice", CauseSeq: 6, RetrySeq: 8, CorrelationID: "corr-8"}}
	h := newActionHarness(t, s)
	h.deliver(0, retryEvent(8, 6, "corr-8"))
	h.runToCompletion()

	if len(h.action) != 1 {
		t.Errorf("RunAction calls = %+v, want one", h.action)
	}
}

// Two retries of the same incident, one after the other (the first gave
// up): each runs, each named.
func TestIncidentRetry_TwoRetries_EachRuns(t *testing.T) {
	h := newActionHarness(t, invoicedSnapshot("done", 7, 7))
	h.actionErr["invoice"] = failedForGood()
	h.deliver(0, retryEvent(8, 6, "corr-8"))
	h.deliver(0, wf.Event{Seq: 9, Op: "hook_failed"})
	h.deliver(0, retryEvent(10, 6, "corr-10"))
	h.runToCompletion()

	var retries []int64
	for _, c := range h.action {
		retries = append(retries, c.In.RetrySeq)
	}
	// Both retries are delivered at once, so their RunAction calls may run
	// in either order: each runs once, whatever the order.
	slices.Sort(retries)
	if !reflect.DeepEqual(retries, []int64{8, 10}) {
		t.Errorf("RunAction for retries %v, want 8 and 10, each once", retries)
	}
}

// Entering another state does not drop a retry, as it drops no action.
func TestIncidentRetry_EnteringAStateDoesNotDropIt(t *testing.T) {
	h := newActionHarness(t, invoicedSnapshot("approved", 7, 6))
	h.deliver(0, retryEvent(8, 6, "corr-8"))
	h.deliver(0, entering(9, "approved", "done", "corr-9", 0))
	h.runToCompletion()

	if len(h.action) != 1 || !reflect.DeepEqual(h.action[0].In, retryInput(6, 8, "corr-8")) {
		t.Errorf("RunAction calls = %+v\nwant the retry: %+v", h.action, retryInput(6, 8, "corr-8"))
	}
}

// A run started before the change keeps the old rule: a retry event runs
// nothing.
func TestIncidentRetry_ARunFromBeforeTheChangeRunsNothing(t *testing.T) {
	h := newActionHarness(t, invoicedSnapshot("done", 7, 7))
	h.env.OnGetVersion("incident-retry", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	h.deliver(0, retryEvent(8, 6, "corr-8"))
	h.runToCompletion()

	if len(h.action) != 0 {
		t.Errorf("RunAction calls = %+v, want none: this run started under the old rule", h.action)
	}
}
