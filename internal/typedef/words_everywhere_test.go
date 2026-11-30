// Words everywhere: three new versions in types/, each the version before
// plus words for people and what the owner chose, and nothing else.
//
//   - fulfilment_task@2: label "Fulfilment task"; Resource, Assignee; To
//     do, In progress, Done; Start and Finish, both primary; migrate by
//     desk_admin; version 1 kept open.
//   - leave_balance@2: label "Leave balance"; a first field f_title
//     ("Balance", a string HR writes, optional); Person, Days allowed,
//     Days used; Open, Closed; Close, primary; summary owner, used,
//     allowance; migrate by hr_admin; version 1 kept open.
//   - access_request@5: migrate by access_admin; versions 1 to 4 kept
//     open; its fulfil reaction creates fulfilment_task@2.
package typedef_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

func typesByName(t *testing.T) map[string]*typedef.Type {
	t.Helper()
	types, err := typedef.ParseDir("../../types")
	if err != nil {
		t.Fatalf("ParseDir: %v", err)
	}
	byName := map[string]*typedef.Type{}
	for _, ty := range types {
		byName[fmt.Sprintf("%s@%d", ty.ID, ty.Version)] = ty
	}
	return byName
}

func mustType(t *testing.T, all map[string]*typedef.Type, at string) *typedef.Type {
	t.Helper()
	ty, ok := all[at]
	if !ok {
		t.Fatalf("types/ has no %s", at)
	}
	return ty
}

// words is a Type's words, in the Type's order: its label, then each
// field, state and move as "id=label", a move marked * when primary.
func words(ty *typedef.Type) []string {
	out := []string{"type=" + ty.Label}
	for _, f := range ty.Fields {
		out = append(out, f.ID+"="+f.Label)
	}
	for _, s := range ty.States {
		out = append(out, s.ID+"="+s.Label)
	}
	for _, tr := range ty.Transitions {
		w := tr.From + ">" + tr.To + "=" + tr.Label
		if tr.Primary {
			w += "*"
		}
		out = append(out, w)
	}
	return out
}

func TestWordsEverywhere_TheNewVersionsWords(t *testing.T) {
	all := typesByName(t)
	cases := map[string][]string{
		"fulfilment_task@2": {"type=Fulfilment task", "f_resource=Resource", "f_assignee=Assignee",
			"open=To do", "in_progress=In progress", "done=Done", "open>in_progress=Start*", "in_progress>done=Finish*"},
		"leave_balance@2": {"type=Leave balance", "f_title=Balance", "f_owner=Person", "f_allowance=Days allowed",
			"f_used=Days used", "open=Open", "closed=Closed", "open>closed=Close*"},
	}
	for at, want := range cases {
		if got := words(mustType(t, all, at)); !slices.Equal(got, want) {
			t.Errorf("%s's words = %q, want %q", at, got, want)
		}
	}
	lb := mustType(t, all, "leave_balance@2")
	if got, want := lb.Summary, []string{"f_owner", "f_used", "f_allowance"}; !slices.Equal(got, want) {
		t.Errorf("leave_balance@2's summary = %q, want %q", got, want)
	}
	title := lb.Fields[0]
	if title.ID != "f_title" || title.Type != "string" || !slices.Equal(title.WritableByRoles, []string{"hr_admin"}) {
		t.Errorf("leave_balance@2's first field = %+v; want f_title, a string only hr_admin writes", title)
	}
}

func TestWordsEverywhere_WhoMigratesAndWhatStaysOpen(t *testing.T) {
	all := typesByName(t)
	cases := []struct {
		at, migrator string
		open         []int
	}{
		{"fulfilment_task@2", "role:desk_admin", []int{1}},
		{"leave_balance@2", "role:hr_admin", []int{1}},
		{"access_request@5", "role:access_admin", []int{1, 2, 3, 4}},
	}
	for _, c := range cases {
		ty := mustType(t, all, c.at)
		if ty.Migrate == nil || !slices.Equal(ty.Migrate.Allowed, []string{c.migrator}) {
			t.Errorf("%s: migrate = %+v, want %s only", c.at, ty.Migrate, c.migrator)
		}
		if ty.Start == nil || ty.Start.OlderVersions == nil || ty.Start.OlderVersions.All ||
			!slices.Equal(ty.Start.OlderVersions.Versions, c.open) {
			t.Errorf("%s: start = %+v, want older_versions %v", c.at, ty.Start, c.open)
		}
	}
	fulfil, ok := mustType(t, all, "access_request@5").Reaction("fulfil")
	if !ok || fulfil.Type != "fulfilment_task" || fulfil.Version != 2 {
		t.Errorf("access_request@5's fulfil = %+v, want a create of fulfilment_task@2", fulfil)
	}
}

// Nothing else changed: each new version, without its words (labels,
// helps, primary, summary), its version, start and migrate blocks and
// what the owner chose (leave_balance's f_title, the fulfil reaction's
// version), is the version before, the same way.
func TestWordsEverywhere_NothingElseChanged(t *testing.T) {
	all := typesByName(t)
	for _, pair := range [][2]string{
		{"fulfilment_task@1", "fulfilment_task@2"},
		{"leave_balance@1", "leave_balance@2"},
		{"access_request@4", "access_request@5"},
	} {
		before, after := bare(t, mustType(t, all, pair[0])), bare(t, mustType(t, all, pair[1]))
		if pair[1] == "leave_balance@2" {
			fields := after["fields"].([]any)
			after["fields"] = fields[1:] // f_title, checked above
		}
		if pair[1] == "access_request@5" {
			for _, r := range after["reactions"].([]any) {
				if r := r.(map[string]any); r["id"] == "fulfil" {
					r["version"] = float64(1) // fulfilment_task@2, checked above
				}
			}
		}
		if !reflect.DeepEqual(before, after) {
			b, _ := json.Marshal(before)
			a, _ := json.Marshal(after)
			t.Errorf("%s is not %s plus words:\n%s\n%s", pair[1], pair[0], b, a)
		}
	}
}

// bare is a Type as JSON, without its words, version, start and migrate.
func bare(t *testing.T, ty *typedef.Type) map[string]any {
	t.Helper()
	raw, err := json.Marshal(ty)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"version", "start", "migrate", "summary"} {
		delete(m, k)
	}
	var strip func(v any)
	strip = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			delete(v, "label")
			delete(v, "help")
			delete(v, "primary")
			for _, x := range v {
				strip(x)
			}
		case []any:
			for _, x := range v {
				strip(x)
			}
		}
	}
	strip(m)
	return m
}
