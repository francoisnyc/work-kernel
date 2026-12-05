package lifecycle

import "github.com/francoisnyc/work-kernel/internal/typedef"

// An enrich hook follows its input (docs/design.md): while an Item is in an
// enrich hook's state, an update by a person, an agent, a service or a
// customer that sets or clears one of the hook's reads runs the hook again
// for that entry. Phase B: stubs only.

// InputChange is an event as far as following inputs is concerned: its op,
// who wrote it, and the fields it set or cleared (IDs, never values).
type InputChange struct {
	Op       string
	Actor    string
	FieldIDs []string
}

// EnrichInputs returns the fields among c's that any enrich hook of t reads,
// sorted; nil when there are none, or when c is not a change of input.
func EnrichInputs(t *typedef.Type, c InputChange) []string {
	return nil // not built
}

// RerunsEnrich returns the enrich hooks of state that c reruns, in the
// Type's order; nil when none.
func RerunsEnrich(t *typedef.Type, state string, c InputChange) []string {
	return nil // not built
}
