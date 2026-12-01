// End to end: a workflow asks through askworkflow, its activities call the
// real kernel (this package's TestMain), a person decides through the API,
// and the follower's Poll, against the real ListChanges, routes the change
// to the waiting ask. Temporal's testsuite runs the workflow (as in the
// mirror's sample: no Temporal server); everything else is real.
package askperson_test

import (
	"testing"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/francoisnyc/work-kernel/pkg/askperson"
	"github.com/francoisnyc/work-kernel/pkg/askperson/askworkflow"
)

func e2eQuestion(ctx workflow.Context, pause string) (askperson.Answer, error) {
	return askworkflow.Question(ctx, pause, question(), askworkflow.Options{})
}

func e2eApproval(ctx workflow.Context, pause string) (askperson.Decision, error) {
	return askworkflow.Approval(ctx, pause, approval(), askworkflow.Options{})
}

// e2eEnv is a workflow environment whose activities call the real kernel as
// triage-bot for ana, and the follower's activities with their cursor taken
// now (before anything is asked).
func e2eEnv(t *testing.T, wfID string) (*testsuite.TestWorkflowEnvironment, *askperson.Client, *askworkflow.Activities, string) {
	t.Helper()
	c := botClient(t, startSession(t))
	acts := &askworkflow.Activities{Client: c}
	start, err := acts.Poll(testCtx(t), "")
	if err != nil {
		t.Fatalf("the follower's first poll: %v", err)
	}
	var s testsuite.WorkflowTestSuite
	e := s.NewTestWorkflowEnvironment()
	e.SetTestTimeout(time.Minute)
	askworkflow.Register(e, c)
	e.RegisterWorkflow(e2eQuestion)
	e.RegisterWorkflow(e2eApproval)
	e.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: wfID})
	return e, c, acts, start.Next
}

// follow is one turn of the follower: poll from the cursor, signal each
// waiting ask.
func follow(t *testing.T, e *testsuite.TestWorkflowEnvironment, acts *askworkflow.Activities, after string) {
	t.Helper()
	p, err := acts.Poll(testCtx(t), after)
	if err != nil {
		t.Errorf("poll: %v", err)
		return
	}
	if len(p.Signals) == 0 {
		t.Errorf("poll after the decision: no signal")
	}
	for _, s := range p.Signals {
		if err := e.SignalWorkflowByID(s.WorkflowID, askworkflow.SignalChanged, s.Heard); err != nil {
			t.Errorf("signal %s: %v", s.WorkflowID, err)
		}
	}
}

func TestEndToEnd_AWorkflowAsks_AnaAnswers(t *testing.T) {
	wfID := key()
	e, c, acts, cursor := e2eEnv(t, wfID)
	e.RegisterDelayedCallback(func() {
		// The Item the workflow asked: the same key finds it.
		q, err := c.AskQuestion(testCtx(t), askperson.RequestID(wfID, "refund-ok"), question())
		if err != nil {
			t.Errorf("find the question: %v", err)
			return
		}
		if err := move(t, asUser("tok-ana"), q, "answered", map[string]any{"f_answer": "yes"}); err != nil {
			t.Errorf("ana answers: %v", err)
			return
		}
		follow(t, e, acts, cursor)
	}, time.Hour)
	e.ExecuteWorkflow(e2eQuestion, "refund-ok")
	if !e.IsWorkflowCompleted() || e.GetWorkflowError() != nil {
		t.Fatalf("workflow: completed %v, error %v", e.IsWorkflowCompleted(), e.GetWorkflowError())
	}
	var a askperson.Answer
	if err := e.GetWorkflowResult(&a); err != nil {
		t.Fatalf("result: %v", err)
	}
	if a.Outcome != askperson.Answered || a.Text != "yes" {
		t.Errorf("answer = %+v, want Answered yes", a)
	}
}

func TestEndToEnd_AWorkflowAsksForApproval_BobApproves500(t *testing.T) {
	wfID := key()
	e, c, acts, cursor := e2eEnv(t, wfID)
	e.RegisterDelayedCallback(func() {
		a, err := c.AskApproval(testCtx(t), askperson.RequestID(wfID, "refund-ok"), approval())
		if err != nil {
			t.Errorf("find the approval: %v", err)
			return
		}
		if err := move(t, asUser("tok-bob"), a, "approved",
			map[string]any{"f_approved_target": "order 42", "f_approved_amount": "500"}); err != nil {
			t.Errorf("bob approves: %v", err)
			return
		}
		follow(t, e, acts, cursor)
	}, time.Hour)
	e.ExecuteWorkflow(e2eApproval, "refund-ok")
	if !e.IsWorkflowCompleted() || e.GetWorkflowError() != nil {
		t.Fatalf("workflow: completed %v, error %v", e.IsWorkflowCompleted(), e.GetWorkflowError())
	}
	var d askperson.Decision
	if err := e.GetWorkflowResult(&d); err != nil {
		t.Fatalf("result: %v", err)
	}
	if d.Outcome != askperson.Approved || d.Target != "order 42" || d.Amount != 500 || !d.Approved() {
		t.Errorf("decision = %+v, want Approved, order 42, 500", d)
	}
}
