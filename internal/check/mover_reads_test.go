// Tests for gap 5 of private asks (the owner's answers at Phase A,
// 2026-12-05, as the coordinator relayed them): pli check warns when a
// move's `allowed` names someone the Type's `readers` leaves out. They are
// answered NOT_FOUND on the Item, so the move can never be theirs, unless
// another readers entry admits them (hence a WARNING).
//
// The rule compares entries, one finding per entry left out:
//   - role:<name>, field:<id>, creator and principal:user:<id> name people,
//     and readers must admit them by the same entry (a named user: by none,
//     since readers has no principal: entry);
//   - the kernel's own actors (principal:system:timer, principal:hook:<id>)
//     are not judged as readers, so never a finding;
//   - an empty allowed names nobody: no finding;
//   - a Type without readers: no finding;
//   - agents are not judged (Later): role: in readers admits people only,
//     but an agent holding a role readers names is not a finding.
//
// No witness: like a dead rule, it is a fact of the Type, not a path; so no
// witness run either.
package check_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/francoisnyc/work-kernel/internal/check"
	"github.com/francoisnyc/work-kernel/internal/contracts"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// codeMoverCannotRead is the new code, spelled out so that these tests
// compile, and fail, before check.go declares it.
const codeMoverCannotRead = check.Code("MOVER_CANNOT_READ")

// tMoverReads: the creator and whoever f_to names read it. The lead
// decides (transitions[0]), whoever f_owner names hands it back
// (transitions[1]), f_to answers (transitions[2]), the creator withdraws
// (transitions[3]), the timer expires it (transitions[4]).
const tMoverReads = `
id: t_mover_reads
version: 1
initial_state: open
fields:
  - {id: f_to, type: principal, writable_by: [people, agents]}
  - {id: f_owner, type: principal, writable_by: [people, agents]}
states:
  - {id: open, category: waiting, timer: {after: 24h, to: expired}}
  - {id: approved, category: done}
  - {id: answered, category: done}
  - {id: withdrawn, category: canceled}
  - {id: expired, category: canceled}
transitions:
  - {from: open, to: approved, allowed: ['role:lead']}
  - {from: open, to: open, allowed: ['field:f_owner']}
  - {from: open, to: answered, allowed: ['field:f_to']}
  - {from: open, to: withdrawn, allowed: [creator]}
  - {from: open, to: expired, allowed: ['principal:system:timer']}
readers: [creator, 'field:f_to']
`

func TestMoverCannotRead_ARoleAndAFieldReadersLeaveOut(t *testing.T) {
	fs := ofCode(run(parse(t, tMoverReads)), "t_mover_reads", 1, codeMoverCannotRead)
	sameKeys(t, "t_mover_reads", fs, []key{
		{codeMoverCannotRead, check.SeverityWarning, "transitions[0]", "role:lead"},
		{codeMoverCannotRead, check.SeverityWarning, "transitions[1]", "field:f_owner"},
	})
	for _, f := range fs {
		entry := f.DependsOn[0]
		if !strings.Contains(f.Message, entry) || !strings.Contains(f.Message, "readers") {
			t.Errorf("%s: message %q, want it to name %s and readers", f.Path, f.Message, entry)
		}
		if len(f.Witness) != 0 {
			t.Errorf("%s: witness %+v, want none (a fact of the Type, not a path)", f.Path, f.Witness)
		}
	}
}

// Everyone readers admits by the same entry may make their moves: f_to
// answers, the creator withdraws, and the timer is the kernel's.
func TestMoverCannotRead_NotForWhomReadersAdmitsNorTheKernel(t *testing.T) {
	fs := ofCode(run(parse(t, tMoverReads)), "t_mover_reads", 1, codeMoverCannotRead)
	for _, f := range fs {
		if f.Path != "transitions[0]" && f.Path != "transitions[1]" {
			t.Errorf("finding on %s (%v): readers admits who moves there, or it is the kernel's", f.Path, f.DependsOn)
		}
	}
}

// Adding the role and the field to readers clears both findings.
func TestMoverCannotRead_ClearedWhenReadersNamesThem(t *testing.T) {
	src := strings.Replace(tMoverReads, "readers: [creator, 'field:f_to']",
		"readers: [creator, 'field:f_to', 'field:f_owner', 'role:lead']", 1)
	if fs := ofCode(run(parse(t, src)), "t_mover_reads", 1, codeMoverCannotRead); len(fs) > 0 {
		t.Errorf("findings %+v, want none: readers names every mover", keys(fs))
	}
}

// Without readers, everyone who reads the scope reads it: no finding.
func TestMoverCannotRead_NotWithoutReaders(t *testing.T) {
	src := strings.Replace(tMoverReads, "readers: [creator, 'field:f_to']\n", "", 1)
	if fs := ofCode(run(parse(t, src)), "t_mover_reads", 1, codeMoverCannotRead); len(fs) > 0 {
		t.Errorf("findings %+v on a Type without readers, want none", keys(fs))
	}
}

// A readers list without creator leaves the creator out; a named user is
// never a reader (readers has no principal: entry).
func TestMoverCannotRead_TheCreatorAndANamedUser(t *testing.T) {
	ty := parse(t, `
id: t_keepers
version: 1
initial_state: open
states:
  - {id: open, category: waiting}
  - {id: closed, category: done}
  - {id: withdrawn, category: canceled}
transitions:
  - {from: open, to: closed, allowed: ['role:keeper', 'principal:user:ana']}
  - {from: open, to: withdrawn, allowed: [creator]}
readers: ['role:keeper']
`)
	sameKeys(t, "t_keepers", ofCode(run(ty), "t_keepers", 1, codeMoverCannotRead), []key{
		{codeMoverCannotRead, check.SeverityWarning, "transitions[0]", "principal:user:ana"},
		{codeMoverCannotRead, check.SeverityWarning, "transitions[1]", "creator"},
	})
}

// An empty allowed names nobody, and a hook is the kernel's: no finding.
// (TestNotChecked_SaysReadersAreNotChecked holds the empty case on a whole
// report too.)
func TestMoverCannotRead_NotForAnEmptyAllowedNorAHook(t *testing.T) {
	ty := parse(t, `
id: t_open_move
version: 1
initial_state: open
states:
  - {id: open, category: waiting}
  - {id: done, category: done}
  - {id: canceled, category: canceled}
transitions:
  - {from: open, to: done}
  - {from: open, to: canceled, allowed: ['principal:hook:t_open_move:h_sweep']}
readers: [creator]
`)
	if fs := ofCode(run(ty), "t_open_move", 1, codeMoverCannotRead); len(fs) > 0 {
		t.Errorf("findings %+v, want none", keys(fs))
	}
}

// Agents are not judged (Later): role:lead in readers admits only people,
// so an agent holding lead never reads it, though every field here is
// agent-writable; that is not a finding yet.
func TestMoverCannotRead_AgentsByRoleAreNotJudged(t *testing.T) {
	src := strings.Replace(tMoverReads, "readers: [creator, 'field:f_to']",
		"readers: [creator, 'field:f_to', 'field:f_owner', 'role:lead']", 1)
	if fs := ofCode(run(parse(t, src)), "t_mover_reads", 1, codeMoverCannotRead); len(fs) > 0 {
		t.Errorf("findings %+v, want none: agents by role are Later", keys(fs))
	}
}

// No witness, so no witness run: CheckStories writes no story for it.
func TestMoverCannotRead_NoStory(t *testing.T) {
	r := check.CheckStories([]*typedef.Type{parse(t, tMoverReads)}, contracts.Default())
	n := 0
	for _, f := range r.Findings {
		if f.Code != codeMoverCannotRead {
			continue
		}
		n++
		if f.Story != "" {
			t.Errorf("%s has a story:\n%s", f.Path, f.Story)
		}
	}
	if n == 0 {
		t.Errorf("CheckStories found no %s", codeMoverCannotRead)
	}
}

// The repository's Types and the bake-offs' trigger none: every mover of
// question and action_approval reads them, and no other Type has readers.
// So the golden lists stay as they are.
func TestMoverCannotRead_NoneInTheRepository(t *testing.T) {
	for _, dir := range []string{typesDir, camundaDir, camundaV2Dir, blindDir, staffRoleDir} {
		for _, f := range runDir(t, dir).Findings {
			if f.Code == codeMoverCannotRead {
				t.Errorf("%s: %s@%d %s %v", dir, f.Type, f.Version, f.Path, f.DependsOn)
			}
		}
	}
}

// The report's text names the code, as for every finding.
func TestMoverCannotRead_InTheText(t *testing.T) {
	text := run(parse(t, tMoverReads)).Text()
	if !strings.Contains(text, string(codeMoverCannotRead)) {
		t.Errorf("text does not name %s:\n%s", codeMoverCannotRead, text)
	}
	if !slices.Contains(run(parse(t, tMoverReads)).NotChecked, "who reads it: scopes decide, and a Type's readers (read, not checked)") {
		t.Errorf("the not-checked line changed")
	}
}
