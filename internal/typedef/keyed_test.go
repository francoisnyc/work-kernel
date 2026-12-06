// Tests for item keys, step 2 (docs/design.md, "Item keys"): a Type
// version may say `keyed: true`, and an Item of it is a keyed container,
// given its key (PAY) when it is created. The load checks, failing closed:
//
//   - keyed is a bool (WRONG_SHAPE);
//   - not on a mirrored Type (CONFLICT): MirrorItem cannot give a key;
//   - not with readers (CONFLICT): nothing is created inside such an
//     Item, so nothing would ever be numbered;
//   - no create reaction, and no own or shared entry, names a keyed Type
//     (CONFLICT, on the Type that names it): nothing there gives a key.
package typedef_test

import (
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// tkSpace is a sound keyed container.
const tkSpace = `id: tkspace
version: 1
fields:
  - {id: f_name, type: string}
keyed: true
`

func TestKeyed_Parses(t *testing.T) {
	ty, err := typedef.Parse([]byte(tkSpace))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !ty.Keyed {
		t.Error("Keyed = false, want true")
	}
	plain, err := typedef.Parse([]byte("id: tkplain\nversion: 1\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if plain.Keyed {
		t.Error("a Type without the key: Keyed = true, want false")
	}
}

// The stored form (the types table's JSON) keeps it, and a Type without
// it stores nothing new.
func TestKeyed_StoredForm(t *testing.T) {
	ty, err := typedef.Parse([]byte(tkSpace))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	m := storedMap(t, ty)
	if m["keyed"] != true {
		t.Errorf("stored keyed = %v, want true", m["keyed"])
	}
	back, err := typedef.FromJSON(storedJSON(t, tkSpace))
	if err != nil {
		t.Fatalf("FromJSON: %v", err)
	}
	if !back.Keyed {
		t.Error("read back from its stored form: Keyed = false")
	}
	plain, err := typedef.Parse([]byte("id: tkplain\nversion: 1\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, ok := storedMap(t, plain)["keyed"]; ok {
		t.Error("a Type without keyed stores the key")
	}
}

// Stage 1 and 2: the Type on its own.
func TestKeyed_TheTypeAlone(t *testing.T) {
	cases := []struct {
		name, src, path string
		code            typedef.Code
	}{
		{"not a bool", "id: tkbad\nversion: 1\nkeyed: often\n", "keyed", typedef.CodeWrongShape},
		{"with mirror", `id: tkmirror
version: 1
initial_state: received
states:
  - {id: received, category: waiting}
  - {id: shipped, category: done}
mirror: {by: agent:assistant, state: true, owns: all}
keyed: true
`, "keyed", typedef.CodeConflict},
		{"with readers", "id: tkprivate\nversion: 1\nreaders: [creator]\nkeyed: true\n", "keyed", typedef.CodeConflict},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := typedef.Parse([]byte(c.src))
			ps := problemsOf(t, err)
			for _, p := range ps {
				if p.Code == c.code && p.Path == c.path {
					if p.Message == "" {
						t.Error("the problem has no message")
					}
					return
				}
			}
			t.Errorf("want %s at %s; got %v", c.code, c.path, ps)
		})
	}
}

// tkHallMakes creates a tkspace inside itself when it opens.
const tkHallMakes = `id: tkhall
version: 1
initial_state: draft
states:
  - {id: draft, category: todo}
  - {id: open, category: active}
transitions:
  - {from: draft, to: open}
reactions:
  - {id: make, kind: create, on: enter, state: open, type: tkspace, version: 1, fields: {f_name: '"made"'}}
`

const tkSpaceConsents = "accepts_reactions:\n  tkhall:make: {creates: [f_name]}\n"

const tkRoom = "id: tkroom\nversion: 1\nfields:\n  - {id: f_note, type: string}\n"

// Stage 3: the Types together. A create reaction, an own entry or a
// shared entry that names a keyed Type is CONFLICT on the Type naming it:
// nothing there gives the key.
func TestKeyed_TheTypesTogether(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		path  string
		on    string
	}{
		{"a create reaction makes a keyed Type",
			[]string{tkHallMakes, tkSpace + tkSpaceConsents}, "reactions[0]", "tkhall"},
		{"own names a keyed Type",
			[]string{tkRoom + "own: [tkspace]\n", tkSpace}, "own[0]", "tkroom"},
		{"shared names a keyed Type",
			[]string{tkRoom + "shared: [tkspace]\n", tkSpace}, "shared[0]", "tkroom"},
		{"own names a Type whose latest version is keyed",
			[]string{tkRoom + "own: [tkspace]\n",
				"id: tkspace\nversion: 1\nfields:\n  - {id: f_name, type: string}\n",
				"id: tkspace\nversion: 2\nfields:\n  - {id: f_name, type: string}\nkeyed: true\n"},
			"own[0]", "tkroom"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := c.files
			wantOne(t, checkProblems(t, srcs(files...), nil), typedef.CodeConflict, c.path, c.on, 1)
		})
	}
}

// What loads: a keyed container with children of any Type, a keyed Type
// that creates others by reaction, and an unkeyed Type a reaction creates
// inside a keyed one.
func TestKeyed_Loads(t *testing.T) {
	keyedHall := tkHallMakes[:len("id: tkhall\nversion: 1\n")] + "keyed: true\n" + tkHallMakes[len("id: tkhall\nversion: 1\n"):]
	plainSpace := "id: tkspace\nversion: 1\nfields:\n  - {id: f_name, type: string}\n" + tkSpaceConsents
	checkClean(t, srcs(keyedHall, plainSpace), nil)
	checkClean(t, srcs(tkSpace, tkRoom), nil)
}
