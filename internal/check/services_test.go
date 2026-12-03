// Tests for "Ask a person", step 4 in pli check (the owner's answers at
// Phase A, 2026-12-03): a service, service:<id>, is one more mover in the
// reachability model. It holds no role and acts only where a Type names
// it: it creates a Type whose services lists it, writes the fields whose
// writable_by names it, and makes the moves whose allowed lets it in. A
// new WARNING, SERVICE_DECIDES, is AGENT_DECIDES's twin: a service may
// make a move into a decision state. As for agents, a move whose allowed
// names the service itself (principal:service:<id>) or creator is the
// Type's intent, not a finding.
package check_test

import (
	"strings"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/check"
)

// tsvDecides: the service creates it, names itself in f_owner (which it
// may write), and the decision is field:f_owner's.
const tsvDecides = `
id: tsv_decides
version: 1
initial_state: open
fields:
  - {id: f_owner, type: principal, writable_by: [people, 'service:ask-worker']}
states:
  - {id: open, category: waiting}
  - {id: approved, category: done}
  - {id: refused, category: canceled}
transitions:
  - {from: open, to: approved, allowed: ['field:f_owner']}
  - {from: open, to: refused, allowed: ['role:lead']}
services: ['service:ask-worker']
`

func TestServiceDecides_ByAFieldItWrites(t *testing.T) {
	r := run(parse(t, tsvDecides))
	fs := ofCode(r, "tsv_decides", 1, check.CodeServiceDecides)
	sameKeys(t, "tsv_decides", fs, []key{
		{check.CodeServiceDecides, check.SeverityWarning, "transitions[0]", "field:f_owner"},
	})
	for _, f := range fs {
		if !strings.Contains(f.Message, "service") {
			t.Errorf("message %q does not say a service decides", f.Message)
		}
		if last := f.Witness[len(f.Witness)-1]; !strings.Contains(last.Who, "service") || last.To != "approved" {
			t.Errorf("witness ends with %+v, want the service moving it to approved", last)
		}
		if first := f.Witness[0]; first.Kind != check.StepCreate || !strings.Contains(first.Who, "service") {
			t.Errorf("witness starts with %+v, want the service creating it", first)
		}
	}
}

// Without services, no service creates it, so none ever decides.
func TestServiceDecides_NotWhereNoServiceCreates(t *testing.T) {
	src := strings.Replace(tsvDecides, "services: ['service:ask-worker']\n", "", 1)
	src = strings.Replace(src, "writable_by: [people, 'service:ask-worker']", "writable_by: [people]", 1)
	if fs := ofCode(run(parse(t, src)), "tsv_decides", 1, check.CodeServiceDecides); len(fs) > 0 {
		t.Errorf("SERVICE_DECIDES on a Type no service creates: %+v", fs)
	}
}

// A role never lets a service in, and the field it may not write never
// holds it: closed by default, no finding.
func TestServiceDecides_NotByARoleOrAFieldItCannotWrite(t *testing.T) {
	src := strings.Replace(tsvDecides, "writable_by: [people, 'service:ask-worker']", "writable_by: [people, agents]", 1)
	if fs := ofCode(run(parse(t, src)), "tsv_decides", 1, check.CodeServiceDecides); len(fs) > 0 {
		t.Errorf("SERVICE_DECIDES where the service writes no field and holds no role: %+v", fs)
	}
}

// The repository's question@3 and action_approval@3: the service asks,
// and every decision gives a field it may not write (the answer, the
// approver's values), so it never decides, though question@3's answer is
// field:f_to's and the service writes f_to.
func TestServiceDecides_NeverOnTheAskTypes(t *testing.T) {
	r := runDir(t, "../../types")
	for _, id := range []string{"question", "action_approval"} {
		if fs := ofCode(r, id, 3, check.CodeServiceDecides); len(fs) > 0 {
			t.Errorf("%s@3: SERVICE_DECIDES %+v, want none", id, fs)
		}
		if len(of(r, id, 3)) == 0 && id == "question" {
			t.Errorf("question@3: no findings, want @1's REQUESTER_DECIDES (the reading of field:f_to)")
		}
	}
}
