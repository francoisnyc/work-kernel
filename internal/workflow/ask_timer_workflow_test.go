// "Ask a person", step 1, acceptance 9 in the workflow: the timers of
// question@1 and action_approval@1 only expire, from the moment the Item
// entered its waiting state, and "Not yet" (action_approval's move from
// pending to pending) enters pending again, so the day starts over (the
// owner's answer at Phase A). The timer table is read from the Type files
// as LoadItem reads it (lifecycle.TimerFor); the workflow runs under
// Temporal's testsuite, with the clock skipped.
package workflow_test

import (
	"os"
	"testing"
	"time"

	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/typedef"
	wf "github.com/francoisnyc/work-kernel/internal/workflow"
)

// askSnapshot is what LoadItem would report for an Item of the Type in
// file, in state since t0, entered by event 1.
func askSnapshot(t *testing.T, file, state string) wf.Snapshot {
	t.Helper()
	data, err := os.ReadFile("../../types/" + file)
	if err != nil {
		t.Fatal(err)
	}
	ty, err := typedef.Parse(data)
	if err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
	timers := map[string]wf.TimerSpec{}
	for _, s := range ty.States {
		if timer, ok := lifecycle.TimerFor(ty, s.ID); ok {
			timers[s.ID] = wf.TimerSpec{After: timer.Duration, To: timer.To}
		}
	}
	return wf.Snapshot{TypeID: ty.ID, TypeVersion: ty.Version, Timers: timers,
		State: state, LastAppliedSeq: 1, EnteredSeq: 1, EnteredAt: t0, CorrelationID: "corr-1", Hop: 0}
}

func TestAskTimer_AQuestion_ExpiresAfterThreeDays(t *testing.T) {
	h := newHarness(t, askSnapshot(t, "question.v1.yaml", "asked"))
	back := h.deliver(72*time.Hour+time.Minute, transitionEvent(2, "asked", "expired")) // the timer's own write
	h.runToCompletion()
	if len(h.fires) != 1 {
		t.Fatalf("FireTimer calls = %+v, want exactly one", h.fires)
	}
	got := h.fires[0]
	if !got.At.Equal(t0.Add(72*time.Hour)) || got.In.FromState != "asked" || got.In.ToState != "expired" {
		t.Errorf("FireTimer = %+v at %v, want asked -> expired at +72h", got.In, got.At)
	}
	h.wantApplied("the timer's move", back, true)
}

func TestAskTimer_AnApproval_ExpiresAfterADay(t *testing.T) {
	h := newHarness(t, askSnapshot(t, "action_approval.v1.yaml", "pending"))
	h.deliver(24*time.Hour+time.Minute, transitionEvent(2, "pending", "expired"))
	h.runToCompletion()
	if len(h.fires) != 1 {
		t.Fatalf("FireTimer calls = %+v, want exactly one", h.fires)
	}
	if got := h.fires[0]; !got.At.Equal(t0.Add(24*time.Hour)) || got.In.ToState != "expired" {
		t.Errorf("FireTimer = %+v at %v, want pending -> expired at +24h", got.In, got.At)
	}
}

// "Not yet" at +20h: the day counts again from it, so the approval expires
// at +44h, not +24h, and the timer names the entry "Not yet" made.
func TestAskTimer_NotYet_StartsTheDayOver(t *testing.T) {
	h := newHarness(t, askSnapshot(t, "action_approval.v1.yaml", "pending"))
	h.deliver(20*time.Hour, transitionEvent(2, "pending", "pending"))
	h.deliver(44*time.Hour+time.Minute, transitionEvent(3, "pending", "expired"))
	h.runToCompletion()
	if len(h.fires) != 1 {
		t.Fatalf("FireTimer calls = %+v, want exactly one (none at +24h)", h.fires)
	}
	got := h.fires[0]
	if !got.At.Equal(t0.Add(44*time.Hour)) || got.In.EnteredSeq != 2 || got.In.ExpectedItemSeq != 2 {
		t.Errorf("FireTimer = %+v at %v, want at +44h, entered and expected seq 2", got.In, got.At)
	}
}

// Decided before the day is over: no timer fires.
func TestAskTimer_ADecision_EndsTheTimer(t *testing.T) {
	h := newHarness(t, askSnapshot(t, "action_approval.v1.yaml", "pending"))
	h.deliver(3*time.Hour, transitionEvent(2, "pending", "approved"))
	h.runToCompletion()
	if len(h.fires) != 0 {
		t.Errorf("FireTimer calls = %+v, want none", h.fires)
	}
}
