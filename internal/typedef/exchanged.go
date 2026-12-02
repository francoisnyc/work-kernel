package typedef

import "slices"

// Ask a person, step 3: what a session the user's own credential started
// (the token exchange: an assistant on the user's machine) may do with
// Items of a Type. The Type consents with
//
//	exchanged: [create, withdraw]
//
// create: such a session may create Items of the Type (within its grant,
// and the Type's rules on fields: the agent-closed ones stay closed).
// withdraw: it may make a withdraw move on the Items it created, and no
// other move. A Type without the key gives it nothing but reads.

// The words exchanged takes.
const (
	ExchangedCreate   = "create"
	ExchangedWithdraw = "withdraw"
)

// Exchanges reports whether the Type lets an exchanged session do op
// (ExchangedCreate or ExchangedWithdraw).
func (t *Type) Exchanges(op string) bool { return slices.Contains(t.Exchanged, op) }

// IsWithdraw reports whether the move is a withdraw: allowed to creator
// alone, giving, requiring, clearing and setting nothing, into a state
// whose category is canceled. Nothing else is, so the key can never open a
// decision to an assistant.
func (t *Type) IsWithdraw(tr Transition) bool {
	if !slices.Equal(tr.Allowed, []string{AllowedCreator}) || len(tr.Given) > 0 || len(tr.Required) > 0 ||
		len(tr.Clears) > 0 || len(tr.Sets) > 0 {
		return false
	}
	to, ok := t.State(tr.To)
	return ok && to.Category == "canceled"
}

// checkExchanged checks the key, failing closed: not on a mirrored Type
// (MirrorItem alone writes its Items), each value a word it knows, and
// withdraw only where a withdraw move exists.
func (t *Type) checkExchanged(r reporter) {
	if len(t.Exchanged) == 0 {
		return
	}
	if t.Mirrored() {
		r.fail(CodeConflict, "exchanged", "Remove exchanged: a mirrored Type's Items are written by MirrorItem only",
			"exchanged is declared on a mirrored Type")
	}
	for i, w := range t.Exchanged {
		if w != ExchangedCreate && w != ExchangedWithdraw {
			r.fail(CodeInvalidValue, at("exchanged", i), "Write create or withdraw",
				"exchanged names %q, which is neither create nor withdraw", w)
		}
	}
	if t.Exchanges(ExchangedWithdraw) && !slices.ContainsFunc(t.Transitions, t.IsWithdraw) {
		r.fail(CodeRequired, "exchanged",
			"Add a move allowed only to creator, giving nothing, into a canceled state, or drop withdraw",
			"exchanged names withdraw, but the Type has no withdraw move")
	}
}
