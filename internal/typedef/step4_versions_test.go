// Track 1, item 6, step 4: the four new versions in types/, each the
// version before plus only what the owner agreed at Phase A:
//
//   - ticket@10: ticket@9 plus labels (the Type, fields, states, moves)
//     and primary moves;
//   - vacation_request@6: vacation_request@5 plus labels, primary moves and
//     migrate.allowed: [role:hr_admin];
//   - incident@10: incident@9 plus migrate.allowed: [role:desk_admin];
//   - equipment_request@4: equipment_request@3 plus migrate.allowed:
//     [role:desk_admin], and start.older_versions keeping version 3 open
//     beside 1 and 2.
//
// The comparison is on the stored definitions (JSON): with the agreed keys
// taken out of both, and the version number set aside, they are equal.
package typedef_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// stripKeys removes the keys in drop from v at any depth.
func stripKeys(v any, drop map[string]bool) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			if !drop[k] {
				out[k] = stripKeys(e, drop)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = stripKeys(e, drop)
		}
		return out
	}
	return v
}

func storedMap(t *testing.T, ty *typedef.Type) map[string]any {
	t.Helper()
	b, err := json.Marshal(ty)
	if err != nil {
		t.Fatalf("%s@%d: %v", ty.ID, ty.Version, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s@%d: %v", ty.ID, ty.Version, err)
	}
	return m
}

func TestStep4Versions_ThePreviousVersionPlusOnlyWhatWasAgreed(t *testing.T) {
	types, err := typedef.ParseDir("../../types")
	if err != nil {
		t.Fatalf("ParseDir: %v", err)
	}
	byName := map[string]*typedef.Type{}
	for _, ty := range types {
		byName[fmt.Sprintf("%s@%d", ty.ID, ty.Version)] = ty
	}
	hints := map[string]bool{"label": true, "primary": true}
	for _, c := range []struct {
		id         string
		old, new   int
		labels     bool   // the new version adds labels and primary moves
		migrate    string // the role the new version's migrate block names
		olderAfter string // start.older_versions on the new version, as stored
	}{
		{"ticket", 9, 10, true, "role:ticket_admin", `"all"`},
		{"vacation_request", 5, 6, true, "role:hr_admin", `"all"`},
		{"incident", 9, 10, false, "role:desk_admin", `"all"`},
		{"equipment_request", 3, 4, false, "role:desk_admin", `[1,2,3]`},
	} {
		what := fmt.Sprintf("%s@%d", c.id, c.new)
		oldT, newT := byName[fmt.Sprintf("%s@%d", c.id, c.old)], byName[what]
		if oldT == nil || newT == nil {
			t.Errorf("%s: %s@%d or %s is not in types/", what, c.id, c.old, what)
			continue
		}
		if newT.Migrate == nil || len(newT.Migrate.Allowed) != 1 || newT.Migrate.Allowed[0] != c.migrate {
			t.Errorf("%s: migrate = %+v, want allowed [%s]", what, newT.Migrate, c.migrate)
		}
		if got := storedMap(t, newT)["start"].(map[string]any)["older_versions"]; jsonOf(t, got) != c.olderAfter {
			t.Errorf("%s: start.older_versions = %s, want %s", what, jsonOf(t, got), c.olderAfter)
		}
		if c.labels && (newT.Label == "" || oldT.Label != "") {
			t.Errorf("%s: Type label %q (was %q), want one added", what, newT.Label, oldT.Label)
		}
		if !c.labels && newT.Label != oldT.Label {
			t.Errorf("%s: Type label %q, want %q as before", what, newT.Label, oldT.Label)
		}
		// Everything else is as before.
		drop := map[string]bool{"version": true, "migrate": true}
		if c.labels {
			for k := range hints {
				drop[k] = true
			}
		}
		a, b := storedMap(t, oldT), storedMap(t, newT)
		if c.id == "equipment_request" {
			delete(a["start"].(map[string]any), "older_versions")
			delete(b["start"].(map[string]any), "older_versions")
		}
		if sa, sb := stripKeys(a, drop), stripKeys(b, drop); !reflect.DeepEqual(sa, sb) {
			t.Errorf("%s differs from %s@%d by more than what was agreed:\n new %s\n old %s", what, c.id, c.old, jsonOf(t, sb), jsonOf(t, sa))
		}
		// Hints come only where agreed: no help, summary or due anywhere.
		if c.labels {
			for _, k := range []string{"help", "summary", "due"} {
				if fmt.Sprint(stripKeys(b, map[string]bool{k: true})) != fmt.Sprint(b) {
					t.Errorf("%s stores %q; only labels and primary were agreed", what, k)
				}
			}
		}
	}
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
