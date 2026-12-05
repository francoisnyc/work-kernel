package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// Private asks, gap 5: MOVER_CANNOT_READ. A Type version's readers says who
// reads its Items; anyone else is answered NOT_FOUND on every path, a move
// included. So a move whose allowed names someone readers leaves out can
// never be theirs, unless another readers entry admits them (a WARNING
// that depends on the entry).
//
// It compares entries, as written: role:, field: and creator must be in
// readers themselves, and a named user (principal:user:<id>) never is
// (readers has no principal: entry). The kernel's own actors (the timer,
// a hook) are not judged as readers; a service reads only what it
// created, by the service rule, not by readers; an empty allowed names
// nobody. Agents are not judged (Later): role: and field: in readers
// admit people only. It is a fact of the Type, not a path: no witness.

// moverCannotRead returns the MOVER_CANNOT_READ findings of the Type, one
// per allowed entry readers leaves out.
func (c *typeCheck) moverCannotRead() []Finding {
	if !c.ty.Private() {
		return nil
	}
	var out []Finding
	for ti, tr := range c.ty.Transitions {
		for _, e := range tr.Allowed {
			if !namesAPerson(e) || slices.Contains(c.ty.Readers, e) {
				continue
			}
			out = append(out, Finding{Type: c.ty.ID, Version: c.ty.Version, Code: CodeMoverCannotRead,
				Severity: SeverityWarning, Path: fmt.Sprintf("transitions[%d]", ti),
				DependsOn: []string{e}, Witness: []Step{},
				Message: fmt.Sprintf("`allowed` names %s, whom readers leaves out: unless another readers entry admits them, they never read it, so they can never move it from %s to %s.",
					e, tr.From, tr.To)})
		}
	}
	return out
}

// namesAPerson reports whether an allowed entry names people: creator, a
// role, a principal field, or a user by ID.
func namesAPerson(e string) bool {
	return e == typedef.ReadersCreator ||
		strings.HasPrefix(e, typedef.AllowedRolePrefix) ||
		strings.HasPrefix(e, typedef.AllowedFieldPrefix) ||
		strings.HasPrefix(e, typedef.AllowedPrincipalPrefix+"user:")
}
