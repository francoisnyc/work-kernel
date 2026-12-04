// Tests for private asks (the owner's answers at Phase A, 2026-12-03, as
// the coordinator relayed them): the Type key readers, which says who may
// read an Item of a Type version, on top of its scope.
//
//	readers: [creator, 'field:f_to', 'role:approver']
//
// The load checks, failing closed, with existing codes:
//
//   - Each entry is creator, field:<id> or role:<name> (INVALID_VALUE):
//     no principal:, no people or agents, no service, no bare word.
//   - field:<id> names a field of the version (UNKNOWN_FIELD), of type
//     principal (WRONG_FIELD_TYPE).
//   - An entry once (DUPLICATE, on the second).
//   - Not on a mirrored Type, nor on one a customer sees (own, shared,
//     customer_fields): CONFLICT.
//
// An empty list is no key. The repository's question@4 and
// action_approval@4 are @3 plus the key and start.older_versions:
// [1, 2, 3], and nothing else; no other Type in types/ has the key.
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

// trAsk is a sound Type with someone asked and someone who decides; each
// case adds readers to it.
const trAsk = `id: trask
version: 1
initial_state: asked
fields:
  - {id: f_q, type: string, writable_by: [people, agents]}
  - {id: f_to, type: principal, writable_by: [people, agents]}
  - {id: f_watchers, type: principal, multiple: true, max: 5}
  - {id: f_a, type: string}
states:
  - {id: asked, category: waiting}
  - {id: answered, category: done}
  - {id: withdrawn, category: canceled}
transitions:
  - {from: asked, to: answered, required: [f_a], given: [f_a], allowed: ['field:f_to']}
  - {from: asked, to: withdrawn, allowed: [creator]}
`

func TestReaders_ParsesTheKey(t *testing.T) {
	ty, err := typedef.Parse([]byte(trAsk + "readers: [creator, 'field:f_to', 'role:approver']\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if want := []string{"creator", "field:f_to", "role:approver"}; !slices.Equal(ty.Readers, want) {
		t.Errorf("Readers = %v, want %v", ty.Readers, want)
	}
	if !ty.Private() {
		t.Errorf("Private() = false for a Type with readers")
	}
	plain, err := typedef.Parse([]byte(trAsk))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(plain.Readers) != 0 || plain.Private() {
		t.Errorf("a Type without the key: Readers = %v, Private = %v; want none, false", plain.Readers, plain.Private())
	}
}

func TestReaders_StoredAsWritten(t *testing.T) {
	ty, err := typedef.Parse([]byte(trAsk + "readers: [creator, 'field:f_to']\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	data, err := json.Marshal(ty)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(data), `"readers":["creator","field:f_to"]`) {
		t.Errorf("stored definition = %s, want the key as written", data)
	}
	back, err := typedef.FromJSON(data)
	if err != nil {
		t.Fatalf("FromJSON: %v", err)
	}
	if !slices.Equal(back.Readers, []string{"creator", "field:f_to"}) {
		t.Errorf("read back: Readers = %v", back.Readers)
	}
	// A Type without the key stores none (the stored form of every
	// registered version stays as it was).
	plain, _ := typedef.Parse([]byte(trAsk))
	if data, _ := json.Marshal(plain); strings.Contains(string(data), `"readers"`) {
		t.Errorf("a Type without the key stores one: %s", data)
	}
}

// readersRefusals: each source must be refused with a problem of this code
// at this path (other problems the change causes may come with it).
var readersRefusals = []struct {
	name, src string
	code      typedef.Code
	path      string
}{
	{"a principal by name", trAsk + "readers: [creator, 'principal:user:ana']\n", typedef.CodeInvalidValue, "readers[1]"},
	{"a user by ID", trAsk + "readers: ['user:ana']\n", typedef.CodeInvalidValue, "readers[0]"},
	{"people", trAsk + "readers: [people]\n", typedef.CodeInvalidValue, "readers[0]"},
	{"agents", trAsk + "readers: [creator, agents]\n", typedef.CodeInvalidValue, "readers[1]"},
	{"a service", trAsk + "readers: ['service:ask-worker']\n", typedef.CodeInvalidValue, "readers[0]"},
	{"nobody", trAsk + "readers: [nobody]\n", typedef.CodeInvalidValue, "readers[0]"},
	{"container_creator", trAsk + "readers: [container_creator]\n", typedef.CodeInvalidValue, "readers[0]"},
	{"a bare word", trAsk + "readers: [approver]\n", typedef.CodeInvalidValue, "readers[0]"},
	{"a role with no name", trAsk + "readers: ['role:']\n", typedef.CodeInvalidValue, "readers[0]"},
	{"a field with no name", trAsk + "readers: ['field:']\n", typedef.CodeInvalidValue, "readers[0]"},
	{"a field the version does not have", trAsk + "readers: [creator, 'field:f_nope']\n", typedef.CodeUnknownField, "readers[1]"},
	{"a field that holds no principal", trAsk + "readers: ['field:f_q']\n", typedef.CodeWrongFieldType, "readers[0]"},
	{"creator twice", trAsk + "readers: [creator, creator]\n", typedef.CodeDuplicate, "readers[1]"},
	{"a field twice", trAsk + "readers: ['field:f_to', creator, 'field:f_to']\n", typedef.CodeDuplicate, "readers[2]"},
	{"a role twice", trAsk + "readers: ['role:approver', 'role:approver']\n", typedef.CodeDuplicate, "readers[1]"},
	{"on a mirrored Type", tmOrder + "mirror: {by: agent:assistant, state: true, owns: all}\nreaders: [creator]\n",
		typedef.CodeConflict, "readers"},
	{"on a mixed mirrored Type", tmOrder + "mirror: {by: agent:assistant, state: false, owns: [f_ref]}\nreaders: [creator]\n",
		typedef.CodeConflict, "readers"},
	{"on a Type with customer_fields", trAsk + "customer_fields: [f_q]\nreaders: [creator]\n", typedef.CodeConflict, "readers"},
	{"on a portal (own)", trAsk + "own: [trask]\nreaders: [creator]\n", typedef.CodeConflict, "readers"},
	{"on a Type that shares (shared)", trAsk + "shared: [trask]\nreaders: [creator]\n", typedef.CodeConflict, "readers"},
}

func TestReaders_Refusals(t *testing.T) {
	for _, c := range readersRefusals {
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

// readersLoads: forms the key allows.
var readersLoads = []struct{ name, src string }{
	{"creator alone", trAsk + "readers: [creator]\n"},
	{"creator and the person asked", trAsk + "readers: [creator, 'field:f_to']\n"},
	{"creator and a role", trAsk + "readers: [creator, 'role:approver']\n"},
	{"two roles and a field", trAsk + "readers: ['role:approver', 'role:auditor', 'field:f_to']\n"},
	{"a principal field of several", trAsk + "readers: [creator, 'field:f_watchers']\n"},
	{"without creator", trAsk + "readers: ['field:f_to']\n"},
	{"an empty list, which is no key", trAsk + "readers: []\n"},
	{"with exchanged and services", strings.Replace(trAsk, "[people, agents]", "[people, agents, 'service:ask-worker']", 2) +
		"exchanged: [create, withdraw]\nservices: ['service:ask-worker']\nreaders: [creator, 'field:f_to']\n"},
}

func TestReaders_Loads(t *testing.T) {
	for _, c := range readersLoads {
		t.Run(c.name, func(t *testing.T) {
			if _, err := typedef.Parse([]byte(c.src)); err != nil {
				t.Errorf("want it to load; got %v", err)
			}
		})
	}
}

// The repository's Types: question@4 and action_approval@4 are @3 plus
// the key and start.older_versions: [1, 2, 3], and nothing else; no other
// Type in types/ has the key.
func TestReaders_TheRepositorysTypes(t *testing.T) {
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
		isNew := (ty.ID == "question" || ty.ID == "action_approval") && ty.Version >= 4
		if isNew != ty.Private() {
			t.Errorf("%s: Readers = %v; only question and action_approval, from @4, have the key", key, ty.Readers)
		}
	}
	want := map[string][]any{
		"question":        {"creator", "field:f_to"},
		"action_approval": {"creator", "role:approver"},
	}
	for id, readers := range want {
		v3, v4 := stored[id+"@3"], stored[id+"@4"]
		if v3 == nil || v4 == nil {
			t.Fatalf("%s: @3 or @4 is missing from types/", id)
		}
		if !reflect.DeepEqual(v4["readers"], readers) {
			t.Errorf("%s@4 readers = %v, want %v", id, v4["readers"], readers)
		}
		if got := fmt.Sprint(v4["start"]); got != "map[older_versions:[1 2 3]]" {
			t.Errorf("%s@4 start = %s, want older_versions [1 2 3] alone", id, got)
		}
		// Nothing else differs from @3.
		for _, m := range []map[string]any{v3, v4} {
			delete(m, "readers")
			delete(m, "start")
			delete(m, "version")
		}
		if !reflect.DeepEqual(v3, v4) {
			t.Errorf("%s@4 differs from @3 in more than readers, start and version:\n@3 %v\n@4 %v", id, v3, v4)
		}
	}
}
