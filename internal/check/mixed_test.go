// pli check on a mixed mirrored Type (Items mirrored from a workflow,
// Phase M). When the state is the Type's (state: false), its lifecycle is
// the Type's like any other's, so the checker reads it: a state no move
// reaches is found. (With state: true it still reads none:
// mirror_test.go.)
package check_test

import (
	"testing"

	"github.com/francoisnyc/work-kernel/internal/check"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

func TestMixed_TheTypesOwnState_IsChecked(t *testing.T) {
	ty, err := typedef.Parse([]byte(`id: cmreview
version: 1
initial_state: received
fields:
  - {id: f_ref, type: string}
states:
  - {id: received, category: waiting}
  - {id: review, category: waiting}
  - {id: picking, category: active}
  - {id: lost, category: done}
transitions:
  - {from: received, to: review, allowed: [mirror]}
  - {from: review, to: picking, allowed: ['role:approver'], except: [creator]}
mirror: {by: agent:assistant, state: false, owns: [f_ref]}
`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	found := false
	for _, f := range ofCode(run(ty), "cmreview", 1, check.CodeUnreachableState) {
		if f.Path == "states[3]" {
			found = true
		}
	}
	if !found {
		t.Errorf("findings = %+v, want UNREACHABLE_STATE for lost: the Type's own lifecycle is read", of(run(ty), "cmreview", 1))
	}
}
