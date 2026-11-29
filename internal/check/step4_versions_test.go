// Track 1, item 6, step 4: the four new versions add words or a migrate
// block, nothing a check reads, so pli check finds on each exactly what it
// finds on the version before: the same codes, severities, paths, what
// they depend on, and the same messages.
package check_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/check"
)

func TestStep4Versions_FindingsAsTheVersionBefore(t *testing.T) {
	r := runDir(t, typesDir)
	line := func(f check.Finding) string {
		return fmt.Sprintf("%s %s %s %v %q", f.Code, f.Severity, f.Path, f.DependsOn, f.Message)
	}
	for _, c := range []struct {
		id       string
		old, new int
	}{
		{"ticket", 9, 10},
		{"vacation_request", 5, 6},
		{"incident", 9, 10},
		{"equipment_request", 3, 4},
	} {
		var before, after []string
		for _, f := range of(r, c.id, c.old) {
			before = append(before, line(f))
		}
		for _, f := range of(r, c.id, c.new) {
			after = append(after, line(f))
		}
		slices.Sort(before)
		slices.Sort(after)
		if len(of(r, c.id, c.new)) == 0 && len(loadOne(t, c.id, c.new)) == 0 {
			t.Errorf("%s@%d is not in types/", c.id, c.new)
			continue
		}
		if !slices.Equal(before, after) {
			t.Errorf("%s@%d findings\n got %v\nwant %v (those of %s@%d)", c.id, c.new, after, before, c.id, c.old)
		}
	}
}

// loadOne is the Type version from types/, if it is there (none or one).
func loadOne(t *testing.T, id string, version int) []string {
	t.Helper()
	var out []string
	for _, ty := range loadDir(t, typesDir) {
		if ty.ID == id && ty.Version == version {
			out = append(out, fmt.Sprintf("%s@%d", id, version))
		}
	}
	return out
}
