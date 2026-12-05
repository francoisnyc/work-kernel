// Tests for gap 2 of private asks, ex-approvers (the owner's answers at
// Phase A, 2026-12-05, as the coordinator relayed them): a transition's
// `sets` may name `mover`, the move's effective user (the user an agent
// acts for, else the actor), so the kernel records who made the move:
//
//	sets: {f_decided_by: mover}
//
// The load checks, failing closed, with existing codes:
//
//   - mover is a plain reference, so it sets a field that holds one
//     principal (WRONG_FIELD_TYPE otherwise: a string, a number, a
//     principal field of several);
//   - only a transition's sets reads it: a guard or a reaction's sets does
//     not know it (EXPRESSION_INVALID), nor does an expression around it.
//
// The repository's action_approval@6 is @5 plus f_decided_by (a principal
// only the kernel writes, frozen once decided), which Approve and Refuse
// set to mover and "Not yet" does not, and readers gains
// field:f_decided_by. It has no start block (only @6 is creatable) and no
// migrate block. question stays at @5.
package typedef_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// tdDecide: whoever decides is recorded in f_by. f_s, f_n and f_all are
// fields mover may not set.
const tdDecide = `id: tddecide
version: 1
initial_state: open
fields:
  - {id: f_by, type: principal, writable_by: kernel}
  - {id: f_s, type: string}
  - {id: f_n, type: int}
  - {id: f_all, type: principal, multiple: true, max: 5}
states:
  - {id: open, category: waiting}
  - {id: approved, category: done, frozen: [f_by]}
  - {id: refused, category: done, frozen: [f_by]}
transitions:
  - {from: open, to: approved, allowed: ['role:approver'], sets: {f_by: mover}}
  - {from: open, to: refused, allowed: ['role:approver']}
readers: [creator, 'role:approver', 'field:f_by']
`

func TestDecidedBy_MoverSetsAPrincipalField(t *testing.T) {
	ty, err := typedef.Parse([]byte(tdDecide))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	tr := ty.Transitions[0]
	if tr.Sets["f_by"] != "mover" {
		t.Errorf("sets = %v, want f_by: mover", tr.Sets)
	}
	if tr.SetPrograms["f_by"] == nil {
		t.Errorf("no program compiled for f_by: mover")
	}
	// The stored form keeps it as written.
	data, err := json.Marshal(ty)
	if err != nil {
		t.Fatal(err)
	}
	back, err := typedef.FromJSON(data)
	if err != nil {
		t.Fatalf("FromJSON: %v", err)
	}
	if back.Transitions[0].Sets["f_by"] != "mover" {
		t.Errorf("read back: sets = %v", back.Transitions[0].Sets)
	}
}

// decidedByRefusals: each source must be refused with a problem of this
// code at this path.
var decidedByRefusals = []struct {
	name, src string
	code      typedef.Code
	path      string
}{
	{"into a string field", strings.Replace(tdDecide, "to: refused, allowed: ['role:approver']}",
		"to: refused, allowed: ['role:approver'], sets: {f_s: mover}}", 1), typedef.CodeWrongFieldType, "transitions[1].sets.f_s"},
	{"into a number", strings.Replace(tdDecide, "to: refused, allowed: ['role:approver']}",
		"to: refused, allowed: ['role:approver'], sets: {f_n: mover}}", 1), typedef.CodeWrongFieldType, "transitions[1].sets.f_n"},
	{"into a principal field of several", strings.Replace(tdDecide, "to: refused, allowed: ['role:approver']}",
		"to: refused, allowed: ['role:approver'], sets: {f_all: mover}}", 1), typedef.CodeWrongFieldType, "transitions[1].sets.f_all"},
	{"inside an expression", strings.Replace(tdDecide, "to: refused, allowed: ['role:approver']}",
		"to: refused, allowed: ['role:approver'], sets: {f_n: 'size(mover)'}}", 1), typedef.CodeExpressionInvalid, "transitions[1].sets.f_n"},
	{"in a guard", strings.Replace(tdDecide, "to: refused, allowed: ['role:approver']}",
		"to: refused, allowed: ['role:approver'], guard: 'mover != \"\"'}", 1), typedef.CodeExpressionInvalid, "transitions[1].guard"},
}

func TestDecidedBy_Refusals(t *testing.T) {
	for _, c := range decidedByRefusals {
		t.Run(c.name, func(t *testing.T) {
			_, err := typedef.Parse([]byte(c.src))
			if err == nil {
				t.Fatalf("it loads; want %s at %s", c.code, c.path)
			}
			ps := problemsOf(t, err)
			for _, p := range ps {
				if p.Code == c.code && p.Path == c.path {
					return
				}
			}
			t.Errorf("want %s at %s; got %v", c.code, c.path, ps)
		})
	}
}

// storedOf reads the repository's Types as their stored (JSON) forms.
func storedOf(t *testing.T) map[string]map[string]any {
	t.Helper()
	types, err := typedef.ParseDir("../../types")
	if err != nil {
		t.Fatalf("ParseDir: %v", err)
	}
	stored := map[string]map[string]any{}
	for _, ty := range types {
		data, err := json.Marshal(ty)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		stored[fmt.Sprintf("%s@%d", ty.ID, ty.Version)] = m
	}
	return stored
}

// The repository's action_approval@6: @5 plus the decider, and nothing
// else; question stays at @5.
func TestDecidedBy_TheRepositorysApprovalV6(t *testing.T) {
	stored := storedOf(t)
	v5, v6 := stored["action_approval@5"], stored["action_approval@6"]
	if v5 == nil || v6 == nil {
		t.Fatalf("want action_approval@5 and @6 in types/")
	}
	if stored["action_approval@7"] != nil {
		t.Errorf("want @6 the latest action_approval")
	}
	if stored["question@6"] != nil {
		t.Errorf("want question to stay at @5")
	}
	if s, ok := v6["start"]; ok {
		t.Errorf("action_approval@6 start = %v, want none (only @6 is creatable)", s)
	}
	if _, ok := v6["migrate"]; ok {
		t.Errorf("action_approval@6 has a migrate block; want none")
	}
	want := []any{"creator", "role:approver", "field:f_decided_by"}
	if !reflect.DeepEqual(v6["readers"], want) {
		t.Errorf("action_approval@6 readers = %v, want %v", v6["readers"], want)
	}

	ty := latestApproval(t)
	f, ok := ty.Field("f_decided_by")
	if !ok || f.Type != typedef.Principal || f.Multiple || f.WritableBy != typedef.WritableByKernel {
		t.Errorf("f_decided_by = %+v (declared %v), want one principal only the kernel writes", f, ok)
	}
	for _, s := range []string{"approved", "refused"} {
		st, _ := ty.State(s)
		if !slices.Contains(st.Frozen, "f_decided_by") {
			t.Errorf("state %s freezes %v, want f_decided_by too", s, st.Frozen)
		}
	}
	for _, tr := range ty.Transitions {
		decides := tr.From == "pending" && (tr.To == "approved" || tr.To == "refused")
		got := tr.Sets["f_decided_by"]
		switch {
		case decides && got != "mover":
			t.Errorf("%s -> %s sets %v, want f_decided_by: mover", tr.From, tr.To, tr.Sets)
		case !decides && len(tr.Sets) > 0:
			t.Errorf("%s -> %s sets %v, want nothing (only Approve and Refuse record the decider)", tr.From, tr.To, tr.Sets)
		}
	}

	// Nothing else changed: drop what @6 adds and compare with @5.
	strip := func(m map[string]any) map[string]any {
		data, _ := json.Marshal(m)
		var c map[string]any
		_ = json.Unmarshal(data, &c)
		delete(c, "version")
		delete(c, "readers")
		fields, _ := c["fields"].([]any)
		c["fields"] = slices.DeleteFunc(slices.Clone(fields), func(f any) bool {
			return f.(map[string]any)["id"] == "f_decided_by"
		})
		for _, s := range c["states"].([]any) {
			st := s.(map[string]any)
			if fr, ok := st["frozen"].([]any); ok {
				st["frozen"] = slices.DeleteFunc(slices.Clone(fr), func(x any) bool { return x == "f_decided_by" })
			}
		}
		for _, x := range c["transitions"].([]any) {
			delete(x.(map[string]any), "sets")
		}
		return c
	}
	if a, b := strip(v5), strip(v6); !reflect.DeepEqual(a, b) {
		t.Errorf("action_approval@6 differs from @5 in more than the decider:\n@5 %v\n@6 %v", a, b)
	}
}

func latestApproval(t *testing.T) *typedef.Type {
	t.Helper()
	types, err := typedef.ParseDir("../../types")
	if err != nil {
		t.Fatalf("ParseDir: %v", err)
	}
	var latest *typedef.Type
	for _, ty := range types {
		if ty.ID == "action_approval" && (latest == nil || ty.Version > latest.Version) {
			latest = ty
		}
	}
	if latest == nil || latest.Version != 6 {
		t.Fatalf("latest action_approval = %v, want @6", latest)
	}
	return latest
}
