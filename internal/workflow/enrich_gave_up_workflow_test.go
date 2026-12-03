// Tests for the ticket triage step, in the Item workflow with fake
// activities: an enrich hook with no fallback that gives up has the item
// service record it (the EnrichGaveUp activity writes hook_failed under
// the hook's own key), which settles what the hook owed for its entry.
//
// Before this step the workflow called nothing for such a hook, so nothing
// said it had given up. A run started before the change keeps that rule
// (workflow.GetVersion, change ID "enrich-gave-up-recorded").
package workflow_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	wf "github.com/francoisnyc/work-kernel/internal/workflow"
)

type gaveUpCall struct {
	In wf.HookFailedInput
	At time.Time
}

// gaveUpHarness is hookHarness plus a fake for EnrichGaveUp.
type gaveUpHarness struct {
	*hookHarness
	gaveUp []gaveUpCall
}

func newGaveUpHarness(t *testing.T, loaded wf.Snapshot) *gaveUpHarness {
	t.Helper()
	h := &gaveUpHarness{hookHarness: newHookHarness(t, loaded)}
	h.env.RegisterActivityWithOptions(func(ctx context.Context, in wf.HookFailedInput) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.gaveUp = append(h.gaveUp, gaveUpCall{In: in, At: h.env.Now()})
		return nil
	}, activity.RegisterOptions{Name: wf.ActivityEnrichGaveUp})
	return h
}

// failedForGood is what a hook activity returns when retrying cannot help
// (hooks.ErrPermanent: a ticket with no customer ID).
func failedForGood() error {
	return temporal.NewNonRetryableApplicationError("the customer ID must be a non-empty string", wf.ErrTypeHookFailed, nil)
}

// --- what records nothing ---

// A hook that wrote records nothing more.
func TestEnrichGaveUp_AHookThatWroteRecordsNothing(t *testing.T) {
	h := newGaveUpHarness(t, orderSnapshot("open", 5, 5))
	h.deliver(0, transitionEvent(6, "open", "new"))
	h.runToCompletion()

	if len(h.enrich) != 2 {
		t.Fatalf("RunEnrich calls = %+v, want two", h.enrich)
	}
	if len(h.gaveUp) != 0 || len(h.fallback) != 0 {
		t.Errorf("EnrichGaveUp calls = %+v, EnrichFallback calls = %+v; want none of either", h.gaveUp, h.fallback)
	}
}

// A hook with a fallback writes it, as before, and records nothing else:
// the fallback is its record.
func TestEnrichGaveUp_AHookWithAFallbackWritesItAndRecordsNothing(t *testing.T) {
	h := newGaveUpHarness(t, orderSnapshot("open", 5, 5))
	h.enrichErr["get_plan"] = failing()
	h.deliver(0, transitionEvent(6, "open", "new"))
	h.runToCompletion()

	if len(h.fallback) != 1 || h.fallback[0].In.HookID != "get_plan" {
		t.Errorf("EnrichFallback calls = %+v, want one, for get_plan", h.fallback)
	}
	if len(h.gaveUp) != 0 {
		t.Errorf("EnrichGaveUp calls = %+v, want none", h.gaveUp)
	}
}

// A run started before the change keeps the old rule: a hook without a
// fallback that gives up calls nothing. (TestReplay_EnrichGaveUpBeforeTheChange
// replays a history recorded before it.)
func TestEnrichGaveUp_ARunFromBeforeTheChangeRecordsNothing(t *testing.T) {
	h := newGaveUpHarness(t, orderSnapshot("open", 5, 5))
	h.env.OnGetVersion("enrich-gave-up-recorded", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	h.enrichErr["get_plan"] = failing()
	h.enrichErr["get_status"] = failing()
	h.deliver(0, transitionEvent(6, "open", "new"))
	h.runToCompletion()

	if len(h.gaveUp) != 0 {
		t.Errorf("EnrichGaveUp calls = %+v, want none: this run started under the old rule", h.gaveUp)
	}
	if len(h.fallback) != 1 || h.fallback[0].In.HookID != "get_plan" {
		t.Errorf("EnrichFallback calls = %+v, want one, for get_plan, as before", h.fallback)
	}
}

// --- what is recorded ---

// The budget runs out: the hook without a fallback is recorded once, as
// budget_exhausted, for the same hook, entry and key, when it gives up.
func TestEnrichGaveUp_BudgetRunsOut_IsRecorded(t *testing.T) {
	h := newGaveUpHarness(t, orderSnapshot("open", 5, 5))
	h.enrichErr["get_plan"] = failing()
	h.enrichErr["get_status"] = failing()
	h.deliver(0, transitionEvent(6, "open", "new"))
	h.runToCompletion()

	if len(h.gaveUp) != 1 {
		t.Fatalf("EnrichGaveUp calls = %+v, want one, for get_status", h.gaveUp)
	}
	want := wf.HookFailedInput{Hook: enrichInput("get_status", 6, "", 1), Reason: "budget_exhausted"}
	if !reflect.DeepEqual(h.gaveUp[0].In, want) {
		t.Errorf("EnrichGaveUp input = %+v\nwant %+v", h.gaveUp[0].In, want)
	}
	assertGaveUpAtTheBudget(t, "the record", h.gaveUp[0].At)
	if len(h.fallback) != 1 || h.fallback[0].In.HookID != "get_plan" {
		t.Errorf("EnrichFallback calls = %+v, want one, for get_plan", h.fallback)
	}
}

// The hook fails for good (nothing to read: no customer ID): it is recorded
// at once, as action_failed, without using up the budget.
func TestEnrichGaveUp_FailsForGood_IsRecordedAtOnce(t *testing.T) {
	h := newGaveUpHarness(t, orderSnapshot("open", 5, 5))
	h.enrichErr["get_status"] = failedForGood()
	h.deliver(0, transitionEvent(6, "open", "new"))
	h.runToCompletion()

	if len(h.gaveUp) != 1 {
		t.Fatalf("EnrichGaveUp calls = %+v, want one, for get_status", h.gaveUp)
	}
	want := wf.HookFailedInput{Hook: enrichInput("get_status", 6, "", 1), Reason: "action_failed"}
	if !reflect.DeepEqual(h.gaveUp[0].In, want) {
		t.Errorf("EnrichGaveUp input = %+v\nwant %+v", h.gaveUp[0].In, want)
	}
	if at := h.gaveUp[0].At; at.After(t0.Add(time.Minute)) {
		t.Errorf("recorded at %v, want at once (the run started at %v): failing for good does not wait for the budget", at, t0)
	}
	var runs int
	for _, c := range h.enrich {
		if c.In.HookID == "get_status" {
			runs++
		}
	}
	if runs != 1 {
		t.Errorf("get_status ran %d times, want once: failing for good is not retried", runs)
	}
}

// A run loaded with the hook still owed (LoadItem's PendingEnrich) records
// it the same way when it gives up.
func TestEnrichGaveUp_LoadedAsOwed_IsRecorded(t *testing.T) {
	s := orderSnapshot("new", 5, 5)
	s.PendingEnrich = []string{"get_status"}
	h := newGaveUpHarness(t, s)
	h.enrichErr["get_status"] = failedForGood()
	h.runToCompletion()

	if len(h.gaveUp) != 1 {
		t.Fatalf("EnrichGaveUp calls = %+v, want one, for get_status", h.gaveUp)
	}
	want := wf.HookFailedInput{Hook: enrichInput("get_status", 5, "corr-1", 3), Reason: "action_failed"}
	if !reflect.DeepEqual(h.gaveUp[0].In, want) {
		t.Errorf("EnrichGaveUp input = %+v\nwant %+v", h.gaveUp[0].In, want)
	}
}
