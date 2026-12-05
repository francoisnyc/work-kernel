package policy

import "github.com/francoisnyc/work-kernel/internal/typedef"

// RoleOps is the role that may skip an incident, and retry any.
const RoleOps = "ops"

// MayRetryIncident answers "may who retry an incident on this Item?" (an
// action hook that gave up): a person who may make a move out of the
// Item's state (Moves), or who holds ops. Stub: Phase B.
func MayRetryIncident(ty *typedef.Type, state string, who Who, it ItemFacts) bool {
	return false
}

// MaySkipIncident answers "may who skip an incident?": a person holding
// ops, acting for themselves. Stub: Phase B.
func MaySkipIncident(who Who) bool {
	return false
}
