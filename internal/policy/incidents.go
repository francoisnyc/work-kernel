package policy

import (
	"slices"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// RoleOps is the role that may skip an incident, and retry any.
const RoleOps = "ops"

// MayRetryIncident answers "may who retry an incident on this Item?" (an
// action hook that gave up): a person acting for themselves who may make
// a move out of the Item's state (Moves: allowed, except, the claim), or
// who holds ops. Never an agent, whoever it acts for, a service, a
// customer or the kernel's own actors: closed by default.
func MayRetryIncident(ty *typedef.Type, state string, who Who, it ItemFacts) bool {
	if !actsAsPerson(who) {
		return false
	}
	return slices.Contains(who.ActorRoles, RoleOps) || len(Moves(ty, state, who, it)) > 0
}

// MaySkipIncident answers "may who skip an incident?": a person holding
// ops, acting for themselves. Skipping gives an effect up on purpose.
func MaySkipIncident(who Who) bool {
	return actsAsPerson(who) && slices.Contains(who.ActorRoles, RoleOps)
}

// actsAsPerson: a user acting for themselves.
func actsAsPerson(who Who) bool {
	return item.IsKind(who.Actor, item.KindUser) && (who.OnBehalfOf == "" || who.OnBehalfOf == who.Actor)
}
