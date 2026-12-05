// Tests for "an enrich hook follows its input", in the Item workflow with
// fake activities. An update whose EnrichInputs (the relay's, from
// lifecycle.EnrichInputs) name an input of an enrich hook of the current
// state runs that hook again, caused by the update, under the update's key
// (hook:<item>:<update seq>:<hook>). Per hook, only the latest change is
// queued; entering a state drops the queue. A run loaded with reruns owed
// (LoadItem's PendingReruns) runs them. Giving up is as for an entry: the
// fallback, or EnrichGaveUp.
//
// A run started before the change keeps the old rule (workflow.GetVersion,
// change ID "enrich-follows-input"): an update runs nothing.
package workflow_test

import (
	"reflect"
	"testing"
	"time"

	"go.temporal.io/sdk/workflow"

	wf "github.com/francoisnyc/work-kernel/internal/workflow"
)

// followSnapshot is orderSnapshot with the enrich hooks' reads: both of
// `new`'s hooks read f_customer.
func followSnapshot(state string, itemSeq, enteredSeq int64) wf.Snapshot {
	s := orderSnapshot(state, itemSeq, enteredSeq)
	s.Enrich = map[string][]wf.HookSpec{
		"new": {
			{ID: "get_plan", HasFallback: true, Reads: []string{"f_customer"}},
			{ID: "get_status", Reads: []string{"f_customer"}},
		},
	}
	return s
}

// inputChange is an update by a person that changed the given inputs.
func inputChange(seq int64, corr string, inputs ...string) wf.Event {
	return wf.Event{Seq: seq, Op: "update", CorrelationID: corr, EnrichInputs: inputs}
}

// causes lists the cause of each run, for a short failure message.
func causes(ins []wf.HookInput) []int64 {
	var out []int64
	for _, in := range ins {
		out = append(out, in.CauseSeq)
	}
	return out
}

func enrichCalls(calls []hookCall, hook string) []wf.HookInput {
	var out []wf.HookInput
	for _, c := range calls {
		if c.In.HookID == hook {
			out = append(out, c.In)
		}
	}
	return out
}

// The ticket example: the entry's hooks have settled and the run has gone
// on (here it is alive because the update arrives with the start). The
// customer is set: both hooks run again, caused by the update, one hop
// below it, under the update's key.
func TestEnrichFollows_AChangedInputRunsTheStatesHooksAgain(t *testing.T) {
	h := newGaveUpHarness(t, followSnapshot("new", 5, 1))
	h.deliver(0, inputChange(6, "corr-6", "f_customer"))
	h.runToCompletion()

	got := sortedByHook(h.enrich)
	want := []wf.HookInput{enrichInput("get_plan", 6, "corr-6", 1), enrichInput("get_status", 6, "corr-6", 1)}
	if len(got) != 2 || !reflect.DeepEqual(got[0].In, want[0]) || !reflect.DeepEqual(got[1].In, want[1]) {
		t.Errorf("RunEnrich calls = %+v\nwant %+v", got, want)
	}
}

// An update later in the run, while it is still alive (a hook of the entry
// still retrying), runs the hooks again too.
func TestEnrichFollows_AChangeWhileTheEntrysHooksRun(t *testing.T) {
	s := followSnapshot("new", 5, 5)
	s.PendingEnrich = []string{"get_plan", "get_status"}
	h := newGaveUpHarness(t, s)
	h.enrichErr["get_status"] = failing() // retries for its budget
	h.deliver(time.Minute, inputChange(6, "corr-6", "f_customer"))
	h.runToCompletion()

	if got := enrichCalls(h.enrich, "get_plan"); len(got) != 2 || got[0].CauseSeq != 5 || got[1].CauseSeq != 6 {
		t.Errorf("get_plan's runs are caused by %v, want one by the entry (5), then one by the change (6)", causes(got))
	}
	var forChange int
	for _, in := range enrichCalls(h.enrich, "get_status") {
		if in.CauseSeq == 6 {
			forChange++
		}
	}
	if forChange == 0 {
		t.Errorf("get_status never ran for the change: its runs are caused by %v", causes(enrichCalls(h.enrich, "get_status")))
	}
}

// Nothing runs for an update that names no input of the current state's
// hooks: one with no EnrichInputs (every update before this step), or one
// whose inputs no hook of the state reads.
func TestEnrichFollows_NothingRunsForAnotherChange(t *testing.T) {
	for _, c := range []struct {
		name  string
		state string
		ev    wf.Event
	}{
		{"no inputs", "new", updateEvent(6)},
		{"an input of another state", "open", inputChange(6, "", "f_customer")},
		{"a field no hook of the state reads", "new", inputChange(6, "", "f_region")},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newGaveUpHarness(t, followSnapshot(c.state, 5, 1))
			h.deliver(0, c.ev)
			h.runToCompletion()
			if len(h.enrich) != 0 {
				t.Errorf("RunEnrich calls = %+v, want none", h.enrich)
			}
		})
	}
}

// Two changes before the run gets to them: only the latest runs.
func TestEnrichFollows_OnePendingRerunPerHook_TheLatest(t *testing.T) {
	h := newGaveUpHarness(t, followSnapshot("new", 5, 1))
	h.deliver(0, inputChange(6, "corr-6", "f_customer"))
	h.deliver(0, inputChange(7, "corr-7", "f_customer"))
	h.runToCompletion()

	for _, hook := range []string{"get_plan", "get_status"} {
		got := enrichCalls(h.enrich, hook)
		if len(got) != 1 || !reflect.DeepEqual(got[0], enrichInput(hook, 7, "corr-7", 1)) {
			t.Errorf("%s's runs = %+v, want one, for the latest change (7)", hook, got)
		}
	}
}

// A change followed by leaving the state before the run gets to it: the
// rerun is dropped. (The item service would refuse its write anyway.)
func TestEnrichFollows_EnteringAStateDropsThePendingReruns(t *testing.T) {
	h := newGaveUpHarness(t, followSnapshot("new", 5, 1))
	h.deliver(0, inputChange(6, "corr-6", "f_customer"))
	h.deliver(0, transitionEvent(7, "new", "open"))
	h.runToCompletion()

	if len(h.enrich) != 0 {
		t.Errorf("RunEnrich calls = %+v, want none: the Item left new first", h.enrich)
	}
}

// A run loaded with reruns owed (it was started by the very update, which
// it loads as already applied, or a worker died) runs them, under the
// change's key, and gives up as for an entry: get_plan's fallback, and
// EnrichGaveUp for get_status, both for the change.
func TestEnrichFollows_LoadedRerunsRunAndGiveUpAsAnEntryDoes(t *testing.T) {
	s := followSnapshot("new", 6, 1)
	s.PendingReruns = []wf.PendingRerun{
		{HookID: "get_plan", CauseSeq: 6, CorrelationID: "corr-6", Hop: 0},
		{HookID: "get_status", CauseSeq: 6, CorrelationID: "corr-6", Hop: 0},
	}
	h := newGaveUpHarness(t, s)
	h.enrichErr["get_plan"] = failedForGood()
	h.enrichErr["get_status"] = failedForGood()
	h.runToCompletion()

	if got := sortedByHook(h.enrich); len(got) != 2 ||
		!reflect.DeepEqual(got[0].In, enrichInput("get_plan", 6, "corr-6", 1)) ||
		!reflect.DeepEqual(got[1].In, enrichInput("get_status", 6, "corr-6", 1)) {
		t.Errorf("RunEnrich calls = %+v, want both hooks for the change (6)", got)
	}
	if len(h.fallback) != 1 || !reflect.DeepEqual(h.fallback[0].In, enrichInput("get_plan", 6, "corr-6", 1)) {
		t.Errorf("EnrichFallback calls = %+v, want get_plan's, for the change", h.fallback)
	}
	want := wf.HookFailedInput{Hook: enrichInput("get_status", 6, "corr-6", 1), Reason: "action_failed"}
	if len(h.gaveUp) != 1 || !reflect.DeepEqual(h.gaveUp[0].In, want) {
		t.Errorf("EnrichGaveUp calls = %+v, want one: %+v", h.gaveUp, want)
	}
}

// A run started before the change keeps the old rule: a changed input runs
// nothing.
func TestEnrichFollows_ARunFromBeforeTheChangeRunsNothing(t *testing.T) {
	h := newGaveUpHarness(t, followSnapshot("new", 5, 1))
	h.env.OnGetVersion("enrich-follows-input", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	h.deliver(0, inputChange(6, "corr-6", "f_customer"))
	h.runToCompletion()

	if len(h.enrich) != 0 {
		t.Errorf("RunEnrich calls = %+v, want none: this run started under the old rule", h.enrich)
	}
}
