// Tests for closing the older asks (the owner's answers at Phase A,
// 2026-12-04, as the coordinator relayed them): question@5 and
// action_approval@5 are @4 without its start block, so a new ask names @5
// and is private. @1 to @4 are closed to new Items; the Items on them stay
// as they are (no migrate block).
package typedef_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// The repository's question@5 and action_approval@5 are @4 with no start
// block and nothing else changed: the same readers, no migrate block.
func TestCloseOldAsks_TheRepositorysTypes(t *testing.T) {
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
	for _, id := range []string{"question", "action_approval"} {
		v4, v5 := stored[id+"@4"], stored[id+"@5"]
		if v4 == nil || v5 == nil {
			t.Errorf("%s: want versions 4 and 5 in types/", id)
			continue
		}
		if id == "question" && stored[fmt.Sprintf("%s@6", id)] != nil {
			t.Errorf("%s: want @5 the latest version", id)
		}
		if s, ok := v5["start"]; ok {
			t.Errorf("%s@5 start = %v, want no start block (no older version stays open)", id, s)
		}
		if _, ok := v5["migrate"]; ok {
			t.Errorf("%s@5 has a migrate block; want none", id)
		}
		if !reflect.DeepEqual(v5["readers"], v4["readers"]) {
			t.Errorf("%s@5 readers = %v, want @4's %v", id, v5["readers"], v4["readers"])
		}
		for _, m := range []map[string]any{v4, v5} {
			delete(m, "start")
			delete(m, "version")
		}
		if !reflect.DeepEqual(v4, v5) {
			t.Errorf("%s@5 differs from @4 in more than start and version:\n@4 %v\n@5 %v", id, v4, v5)
		}
	}
}

// Only @5 may be created: @5's start block keeps no older version open.
func TestCloseOldAsks_OnlyTheLatestIsCreatable(t *testing.T) {
	types, err := typedef.ParseDir("../../types")
	if err != nil {
		t.Fatalf("ParseDir: %v", err)
	}
	latest := map[string]*typedef.Type{}
	for _, ty := range types {
		if l := latest[ty.ID]; l == nil || ty.Version > l.Version {
			latest[ty.ID] = ty
		}
	}
	for _, id := range []string{"question", "action_approval"} {
		l := latest[id]
		if l == nil {
			t.Errorf("%s: not in types/", id)
			continue
		}
		want := map[string]int{"question": 5, "action_approval": 6}[id]
		if l.Version != want {
			t.Errorf("%s: the latest version in types/ is @%d, want @%d", id, l.Version, want)
			continue
		}
		for v := 1; v < want; v++ {
			if l.Start.Creatable(v, l.Version) {
				t.Errorf("%s@%d is creatable while @%d is the latest; want it closed", id, v, want)
			}
		}
		if !l.Start.Creatable(want, l.Version) {
			t.Errorf("%s@%d is not creatable", id, want)
		}
	}
}
