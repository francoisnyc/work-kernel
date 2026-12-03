// Tests for private asks: what pli check says of a Type's readers.
//
// The checker follows who moves an Item, not who reads it. A Type's
// readers key is worded by the reading and checked by nothing here, and
// every report says so, in the line that already spoke of scopes.
package check_test

import (
	"slices"
	"strings"
	"testing"
)

const notCheckedReaders = "who reads it: scopes decide, and a Type's readers (read, not checked)"

func TestNotChecked_SaysReadersAreNotChecked(t *testing.T) {
	r := run(parse(t, `
id: t_private
version: 1
initial_state: open
fields:
  - {id: f_to, type: principal}
states:
  - {id: open, category: todo}
  - {id: done, category: done}
transitions:
  - {from: open, to: done}
readers: [creator, 'field:f_to']
`))
	if !slices.Contains(r.NotChecked, notCheckedReaders) {
		t.Errorf("NotChecked %q: missing %q", r.NotChecked, notCheckedReaders)
	}
	for _, line := range r.NotChecked {
		if strings.HasPrefix(line, "who reads it") && line != notCheckedReaders {
			t.Errorf("NotChecked still says %q", line)
		}
	}
	// The key changes no finding: a Type with it is checked as without.
	if len(r.Findings) != 0 {
		t.Errorf("findings on a clean Type with readers: %+v", keys(r.Findings))
	}
}

// The repository's question@4 and action_approval@4 are found as @3 is:
// readers changes who reads, never who decides.
func TestReaders_TheAskTypesAreFoundAsBefore(t *testing.T) {
	r := runDir(t, "../../types")
	for _, id := range []string{"question", "action_approval"} {
		v3, v4 := keys(of(r, id, 3)), keys(of(r, id, 4))
		if !slices.Equal(v3, v4) {
			t.Errorf("%s@4 findings = %+v, want @3's %+v", id, v4, v3)
		}
	}
}
