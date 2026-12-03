// Tests for "Ask a person", step 3 (the owner's answers at Phase A,
// 2026-12-02): the Type key exchanged, which lets a session the user's own
// credential started (the token exchange: an assistant on the user's
// machine) create Items of the Type and withdraw the ones it created.
//
//	exchanged: [create, withdraw]
//
// The load checks, failing closed, with existing codes:
//
//   - Not on a mirrored Type (CONFLICT): its Items are MirrorItem's.
//   - Each value is create or withdraw (INVALID_VALUE).
//   - withdraw needs a withdraw move (REQUIRED): a move whose allowed is
//     exactly [creator], which gives and requires no field, sets and clears
//     nothing, into a state whose category is canceled. Nothing else is a
//     withdraw, so the key can never open a decision.
//
// The repository's question@2 and action_approval@2 are @1 with the key
// and start.older_versions: [1].
package typedef_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// teAsk is a sound Type an assistant may ask with; each case changes it.
const teAsk = `id: teask
version: 1
initial_state: asked
fields:
  - {id: f_q, type: string, writable_by: [people, agents]}
  - {id: f_a, type: string}
states:
  - {id: asked, category: waiting}
  - {id: answered, category: done}
  - {id: withdrawn, category: canceled}
transitions:
  - {from: asked, to: answered, required: [f_a], given: [f_a], allowed: ['role:approver'], except: [creator]}
  - {from: asked, to: withdrawn, allowed: [creator]}
`

const teKey = "exchanged: [create, withdraw]\n"

func TestExchanged_ParsesTheKey(t *testing.T) {
	ty, err := typedef.Parse([]byte(teAsk + teKey))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !slices.Equal(ty.Exchanged, []string{"create", "withdraw"}) {
		t.Errorf("Exchanged = %v, want [create withdraw]", ty.Exchanged)
	}
	plain, err := typedef.Parse([]byte(teAsk))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(plain.Exchanged) != 0 {
		t.Errorf("a Type without the key: Exchanged = %v, want none", plain.Exchanged)
	}
}

func TestExchanged_StoredAsWritten(t *testing.T) {
	ty, err := typedef.Parse([]byte(teAsk + teKey))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	data, err := json.Marshal(ty)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(data), `"exchanged":["create","withdraw"]`) {
		t.Errorf("stored definition = %s, want the key as written", data)
	}
	back, err := typedef.FromJSON(data)
	if err != nil {
		t.Fatalf("FromJSON: %v", err)
	}
	if !slices.Equal(back.Exchanged, []string{"create", "withdraw"}) {
		t.Errorf("read back: Exchanged = %v", back.Exchanged)
	}
}

// exchangedRefusals: each source must be refused with a problem of this
// code at this path (other problems the change causes may come with it).
var exchangedRefusals = []struct {
	name, src string
	code      typedef.Code
	path      string
}{
	{"another word", teAsk + "exchanged: [create, answer]\n", typedef.CodeInvalidValue, "exchanged[1]"},
	{"a decision named", teAsk + "exchanged: [approve]\n", typedef.CodeInvalidValue, "exchanged[0]"},
	{"every move", teAsk + "exchanged: [all]\n", typedef.CodeInvalidValue, "exchanged[0]"},
	{"on a mirrored Type", tmOrder + "mirror: {by: agent:assistant, state: true, owns: all}\nexchanged: [create]\n",
		typedef.CodeConflict, "exchanged"},
	{"on a mixed mirrored Type", tmOrder + "mirror: {by: agent:assistant, state: false, owns: [f_ref]}\nexchanged: [create]\n",
		typedef.CodeConflict, "exchanged"},
	{"withdraw with no withdraw move", strings.Replace(teAsk, "  - {from: asked, to: withdrawn, allowed: [creator]}\n", "", 1) + teKey,
		typedef.CodeRequired, "exchanged"},
	{"withdraw whose move is not the creator's alone", strings.Replace(teAsk, "allowed: [creator]}", "allowed: [creator, 'role:approver']}", 1) + teKey,
		typedef.CodeRequired, "exchanged"},
	{"withdraw whose move gives a field", strings.Replace(teAsk, "to: withdrawn, allowed: [creator]}", "to: withdrawn, required: [f_q], given: [f_q], allowed: [creator]}", 1) + teKey,
		typedef.CodeRequired, "exchanged"},
	{"withdraw whose move requires a field", strings.Replace(teAsk, "to: withdrawn, allowed: [creator]}", "to: withdrawn, required: [f_q], allowed: [creator]}", 1) + teKey,
		typedef.CodeRequired, "exchanged"},
	{"withdraw whose move clears a field", strings.Replace(teAsk, "to: withdrawn, allowed: [creator]}", "to: withdrawn, clears: [f_q], allowed: [creator]}", 1) + teKey,
		typedef.CodeRequired, "exchanged"},
	{"withdraw whose move enters a done state", strings.Replace(teAsk, "{id: withdrawn, category: canceled}", "{id: withdrawn, category: done}", 1) + teKey,
		typedef.CodeRequired, "exchanged"},
	{"withdraw whose move enters a waiting state", strings.Replace(teAsk, "{id: withdrawn, category: canceled}", "{id: withdrawn, category: waiting}", 1) + teKey,
		typedef.CodeRequired, "exchanged"},
}

func TestExchanged_Refusals(t *testing.T) {
	for _, c := range exchangedRefusals {
		t.Run(c.name, func(t *testing.T) {
			_, err := typedef.Parse([]byte(c.src))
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

// exchangedLoads: forms the key allows.
var exchangedLoads = []struct{ name, src string }{
	{"create and withdraw", teAsk + teKey},
	{"create alone, with no withdraw move", strings.Replace(teAsk, "  - {from: asked, to: withdrawn, allowed: [creator]}\n", "", 1) +
		"exchanged: [create]\n"},
	{"an empty list", teAsk + "exchanged: []\n"},
}

func TestExchanged_Loads(t *testing.T) {
	for _, c := range exchangedLoads {
		t.Run(c.name, func(t *testing.T) {
			if _, err := typedef.Parse([]byte(c.src)); err != nil {
				t.Errorf("want it to load; got %v", err)
			}
		})
	}
}

// The repository's Types: question@2 and action_approval@2 are @1 plus the
// key and start.older_versions: [1], and nothing else; no other Type in
// types/ has the key.
func TestExchanged_TheRepositorysTypes(t *testing.T) {
	stored := map[string]map[string]any{}
	types, err := typedef.ParseDir("../../types")
	if err != nil {
		t.Fatalf("ParseDir: %v", err)
	}
	for _, ty := range types {
		key := fmt.Sprintf("%s@%d", ty.ID, ty.Version)
		data, err := json.Marshal(ty)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		stored[key] = m
		isNew := (ty.ID == "question" || ty.ID == "action_approval") && ty.Version >= 2
		if isNew != (len(ty.Exchanged) > 0) {
			t.Errorf("%s@%d: Exchanged = %v; only question and action_approval, from @2, have the key", ty.ID, ty.Version, ty.Exchanged)
		}
	}
	for _, id := range []string{"question", "action_approval"} {
		was, now := stored[id+"@1"], stored[id+"@2"]
		if was == nil || now == nil {
			t.Errorf("%s: want versions 1 and 2 in types/", id)
			continue
		}
		if got, _ := json.Marshal(now["exchanged"]); string(got) != `["create","withdraw"]` {
			t.Errorf("%s@2 exchanged = %s, want [create, withdraw]", id, got)
		}
		start, _ := now["start"].(map[string]any)
		if got, _ := json.Marshal(start["older_versions"]); string(got) != "[1]" {
			t.Errorf("%s@2 start.older_versions = %s, want [1]", id, got)
		}
		delete(now, "exchanged")
		delete(start, "older_versions")
		if len(start) == 0 {
			delete(now, "start")
		}
		delete(now, "version")
		delete(was, "version")
		a, _ := json.Marshal(was)
		b, _ := json.Marshal(now)
		if string(a) != string(b) {
			t.Errorf("%s@2 differs from @1 in more than exchanged and start.older_versions:\n@1 %s\n@2 %s", id, a, b)
		}
	}
}
