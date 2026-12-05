package lifecycle

import (
	"slices"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// An enrich hook follows its input (docs/design.md): while an Item is in an
// enrich hook's state, an update by a person, an agent, a service or a
// customer that sets or clears one of the hook's reads runs the hook again
// for that entry, caused by the update. The relay (EnrichInputs), the item
// service (RerunsEnrich, over the Item's history) and the workflow
// (ReadsChanged, over what the relay sent) all ask these functions.

// InputChange is an event as far as following inputs is concerned: its op,
// who wrote it, and the fields it set or cleared (IDs, never values).
type InputChange struct {
	Op       string
	Actor    string
	FieldIDs []string
}

// isInputChange is the guard: only an update can change an input, and
// only one by a person, an agent, a service or a customer. A hook's,
// reaction's or the timer's write never does, so hooks cannot set each
// other off. A mirrored Type follows nothing (Later: a mirrored entry is
// not read as an entry yet).
func isInputChange(t *typedef.Type, c InputChange) bool {
	if t.Mirrored() || c.Op != "update" {
		return false
	}
	return item.IsKind(c.Actor, item.KindUser, item.KindAgent, item.KindService, item.KindCustomer)
}

// ReadsChanged reports whether any of reads is among changed.
func ReadsChanged(reads, changed []string) bool {
	for _, f := range reads {
		if slices.Contains(changed, f) {
			return true
		}
	}
	return false
}

// EnrichInputs returns the fields among c's that any enrich hook of t reads,
// sorted; nil when there are none, or when c is not a change of input. It
// is the relay's half: the relay knows the Type, not the Item's state.
func EnrichInputs(t *typedef.Type, c InputChange) []string {
	if !isInputChange(t, c) {
		return nil
	}
	var out []string
	for _, h := range t.Hooks {
		if h.Kind != typedef.HookEnrich || h.On != typedef.OnEnter {
			continue
		}
		for _, f := range h.Reads {
			if slices.Contains(c.FieldIDs, f) && !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	slices.Sort(out)
	return out
}

// RerunsEnrich returns the enrich hooks of state that c reruns, in the
// Type's order; nil when none.
func RerunsEnrich(t *typedef.Type, state string, c InputChange) []string {
	if !isInputChange(t, c) {
		return nil
	}
	var out []string
	for _, h := range EnrichHooks(t, state) {
		if ReadsChanged(h.Reads, c.FieldIDs) {
			out = append(out, h.ID)
		}
	}
	return out
}
