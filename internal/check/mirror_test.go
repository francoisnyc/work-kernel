// pli check on a mirrored Type (Items mirrored from a workflow, Phase B).
// Its source sets its state outside any transition, so no state is stuck
// or out of reach for want of a transition, and nobody in the kernel
// decides anything on it: the checker reports nothing about its
// lifecycle. order_case@1 of types/ is the case in the repository.
package check_test

import (
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

func TestMirror_AMirroredTypeHasNoLifecycleFindings(t *testing.T) {
	ty, err := typedef.Parse([]byte(`id: cmorder
version: 1
initial_state: received
fields:
  - {id: f_ref, type: string}
states:
  - {id: received, category: waiting}
  - {id: picking, category: active}
  - {id: shipped, category: done}
  - {id: canceled, category: canceled}
mirror: {by: agent:assistant, state: true, owns: all}
`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if fs := of(run(ty), "cmorder", 1); len(fs) != 0 {
		t.Errorf("findings on a mirrored Type = %+v, want none: its source sets every state", fs)
	}
}
