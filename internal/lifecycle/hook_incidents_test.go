// Tests for incidents (docs/design.md, "Next step: incidents"): the pure
// rules. Which action hooks that gave up open an incident, the codes a skip
// takes, the key of a retry's own hook_failed, and the two new events.
package lifecycle_test

import (
	"testing"

	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// An action hook run by entering a state, or by an applied reaction, opens
// an incident when it gave up as budget_exhausted or action_failed. Not for
// a key conflict (the duplicate exists; a retry cannot help), nobody to
// tell (by design), a cause not confirmed (forged), an acting timer's run
// (Later), an enrich hook (it follows its input) or a check (it fails
// closed).
func TestOpensIncident(t *testing.T) {
	action := typedef.Hook{ID: "invoice", On: typedef.OnEnter, State: "approved", Kind: typedef.HookAction}
	reaction := typedef.Hook{ID: "refund_mail", On: typedef.OnReaction, Reaction: "reserve", Kind: typedef.HookAction}
	timerRun := typedef.Hook{ID: "breach_mail", On: typedef.OnTimer, Kind: typedef.HookAction}
	enrich := typedef.Hook{ID: "get_status", On: typedef.OnEnter, State: "new", Kind: typedef.HookEnrich}
	check := typedef.Hook{ID: "erp_check", On: typedef.OnTransition, From: "a", To: "b", Kind: typedef.HookCheck}
	cases := []struct {
		name   string
		h      typedef.Hook
		reason string
		want   bool
	}{
		{"an action, budget ran out", action, "budget_exhausted", true},
		{"an action, failed for good", action, "action_failed", true},
		{"an action, a key conflict", action, "key_conflict", false},
		{"an action, nobody to tell", action, "no_recipient", false},
		{"an action, a cause not confirmed", action, "cause_not_confirmed", false},
		{"an action, no reason", action, "", false},
		{"a reaction's action, budget ran out", reaction, "budget_exhausted", true},
		{"a reaction's action, failed for good", reaction, "action_failed", true},
		{"an acting timer's run", timerRun, "budget_exhausted", false},
		{"an enrich hook", enrich, "budget_exhausted", false},
		{"a check", check, "budget_exhausted", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := lifecycle.OpensIncident(c.h, c.reason); got != c.want {
				t.Errorf("OpensIncident(%s %s, %q) = %v, want %v", c.h.Kind, c.h.On, c.reason, got, c.want)
			}
		})
	}
}

func TestValidSkipReason(t *testing.T) {
	for code, want := range map[string]bool{
		"done_by_hand": true, "not_needed": true,
		"": false, "DONE_BY_HAND": false, "budget_exhausted": false, "the ERP was down": false,
	} {
		if got := lifecycle.ValidSkipReason(code); got != want {
			t.Errorf("ValidSkipReason(%q) = %v, want %v", code, got, want)
		}
	}
	if lifecycle.SkipDoneByHand != "done_by_hand" || lifecycle.SkipNotNeeded != "not_needed" {
		t.Errorf("skip codes = %q, %q", lifecycle.SkipDoneByHand, lifecycle.SkipNotNeeded)
	}
}

// A retry that gives up records hook_failed under a key of its own, one per
// retry: the first run's record already took hook_failed:<item>:<cause>:<hook>.
func TestRetryFailedKey(t *testing.T) {
	got := lifecycle.RetryFailedKey("i-1", 5, "invoice", 9)
	if got != "hook_failed:i-1:5:invoice:r9" {
		t.Errorf("RetryFailedKey = %q, want hook_failed:i-1:5:invoice:r9", got)
	}
	if lifecycle.RetryFailedKey("i-1", 5, "invoice", 9) == lifecycle.RetryFailedKey("i-1", 5, "invoice", 12) {
		t.Error("two retries share a key")
	}
}

// A retry starts the Item's workflow, even in a final state with no other
// behavior: the run that gave up has completed. A skip starts nothing.
func TestIncidentEvents_StartsWorkflow(t *testing.T) {
	ty := parseInvoiced(t)
	if lifecycle.OpIncidentRetried != "incident_retried" || lifecycle.OpHookSkipped != "hook_skipped" {
		t.Errorf("ops = %q, %q", lifecycle.OpIncidentRetried, lifecycle.OpHookSkipped)
	}
	if !lifecycle.StartsWorkflow(ty, lifecycle.Event{Op: lifecycle.OpIncidentRetried}) {
		t.Error("StartsWorkflow(incident_retried) = false, want true")
	}
	if lifecycle.StartsWorkflow(ty, lifecycle.Event{Op: lifecycle.OpHookSkipped}) {
		t.Error("StartsWorkflow(hook_skipped) = true, want false")
	}
	if lifecycle.IncidentNotOpen != "incident_not_open" {
		t.Errorf("IncidentNotOpen = %q", lifecycle.IncidentNotOpen)
	}
}
