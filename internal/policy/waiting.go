package policy

import (
	"cmp"
	"slices"
	"strings"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// "Waiting on me" (docs/roadmap.md, track 1, item 5, step 1): which open
// Items wait on whom, read from the moves out of an Item's state in its
// own Type version. The functions below are the one place the rule is
// written. The item service's waiting_on filter builds its SQL from
// WaitingMoves and NamedEntries, and a test holds the view to WaitsOn and
// WaitsOnRole; the reading says the same in plain language.
//
// The rule (the owner's, Phase A):
//
//   - a move counts when its `allowed` names someone: a role, a person
//     (principal:user:…, principal:agent:…) or a field (field:<id>);
//   - an empty `allowed` is nobody's queue ("anyone may" is not "someone
//     must"), and a move for nobody, for the creator only or for the
//     kernel's own actors does not count;
//   - `creator` never makes an Item wait on its requester, even beside a
//     role: the Item waits on the role's holders;
//   - a state in category done or canceled never waits: a reopen is not
//     work;
//   - guards, required and given fields are not looked at: the move may
//     still be refused when it is asked for;
//   - a state with `waits_on: requester` waits on the Item's requester
//     too, whatever its moves name (track 1 item 5, step 5): an Item sent
//     back to whoever asked for it, a customer included.

// The two state categories that never wait (typedef's fixed list).
const (
	categoryDone     = "done"
	categoryCanceled = "canceled"
)

// NamedEntries returns the entries of a move's `allowed` that name someone
// an Item can wait on: role:, field: and principal: entries, leaving out
// creator and the kernel's own actors (the timer, a hook). A move for
// nobody names no one.
func NamedEntries(tr typedef.Transition) []string {
	if slices.Contains(tr.Allowed, typedef.AllowedNobody) {
		return nil
	}
	var named []string
	for _, e := range tr.Allowed {
		// The creator, and the mirror (a workflow's move, not a person's
		// work), are named by no entry a person matches here.
		if e == typedef.AllowedCreator || e == typedef.AllowedMirror {
			continue
		}
		// CutPrefix returns the rest and whether the prefix was there.
		if p, ok := strings.CutPrefix(e, typedef.AllowedPrincipalPrefix); ok && item.IsKernelActor(p) {
			continue
		}
		named = append(named, e)
	}
	return named
}

// WaitingMoves returns the moves out of state, in ty, that count as work
// waiting on someone, in the Type's order: none for a state in category
// done or canceled, or one ty does not have.
func WaitingMoves(ty *typedef.Type, state string) []typedef.Transition {
	st, ok := ty.State(state)
	if !ok || st.Category == categoryDone || st.Category == categoryCanceled {
		return nil
	}
	var moves []typedef.Transition
	for _, tr := range ty.Transitions {
		// Giving a claim up is not work waiting on anyone.
		if tr.From == state && !tr.Release && len(NamedEntries(tr)) > 0 {
			moves = append(moves, tr)
		}
	}
	return moves
}

// WaitsOn reports whether an Item of ty, in state, waits on who: one of
// its waiting moves names them, and MayTransition would let them make it
// for who they are. It shares MayTransition's matching, so `except`, the
// rule for agents (the agent and its user both pass) and the rule for
// customers (never: they take only the creator's moves) are the move's
// own. The kernel's actors wait on nothing.
func WaitsOn(ty *typedef.Type, state string, who Who, it ItemFacts) bool {
	it.Mirror = MirrorOf(ty)
	if item.IsKernelActor(who.Actor) {
		return false
	}
	st, _ := ty.State(state)
	if WaitsOnRequester(ty, state) && IsRequester(who.Actor, who.OnBehalfOf, it.CreatedBy, it.CreatedOnBehalfOf) {
		return true
	}
	for _, tr := range WaitingMoves(ty, state) {
		// tr is a copy (range copies each element), so narrowing its list
		// to the named entries changes nothing in the Type.
		tr.Allowed = NamedEntries(tr)
		if MayTransition(tr, who, it) && MayLeaveClaimed(st, tr, who, it) {
			return true
		}
	}
	return false
}

// WaitsOnRequester reports whether an Item of ty, in state, waits on its
// requester: the state says `waits_on: requester`. Never in a state of
// category done or canceled (load refuses the key there).
// The item service's view groups exactly these states under the
// requester's condition (IsRequester, in SQL).
func WaitsOnRequester(ty *typedef.Type, state string) bool {
	st, ok := ty.State(state)
	return ok && st.WaitsOn == typedef.WaitsOnRequester && st.Category != categoryDone && st.Category != categoryCanceled
}

// WaitsOnRole reports whether an Item of ty, in state, is in the queue of
// the role (a bare name: finance): one of its waiting moves names it.
// `except` is not asked: it is judged for a person, in WaitsOn.
func WaitsOnRole(ty *typedef.Type, state, role string) bool {
	// A claimed Item waits on its claimant, not on the team: a role's queue
	// holds what nobody has claimed yet.
	if st, _ := ty.State(state); role == "" || st.Claim != "" {
		return false
	}
	for _, tr := range WaitingMoves(ty, state) {
		if slices.Contains(tr.Allowed, typedef.AllowedRolePrefix+role) {
			return true
		}
	}
	return false
}

// MayLeaveClaimed answers the claim's part of "may this principal make
// this move?" (track 1 item 5, step 2), asked besides MayTransition. st is
// the state the move leaves. While an Item is in a state with `claim`, a
// move out of it is its claimant's only: the principal's effective user
// (the user an agent acts for, else the actor) is the person the claim
// field holds. A claim field that holds nobody lets nobody through.
//
// Three moves pass whoever asks: one out of a state with no claim; a
// release, which `allowed` alone decides; and the kernel's own (the timer,
// a hook), so that an escalation can take a claim back.
func MayLeaveClaimed(st typedef.State, tr typedef.Transition, who Who, it ItemFacts) bool {
	if st.Claim == "" || tr.Release || item.IsKernelActor(who.Actor) {
		return true
	}
	claimant, _ := it.Fields[st.Claim].(string)
	return claimant != "" && claimant == cmp.Or(who.OnBehalfOf, who.Actor)
}

// MayMove answers "may this principal make this move, for who they are?":
// the transition's `allowed` and `except` (MayTransition) and the claim of
// the state it leaves (MayLeaveClaimed). It is the one answer the item
// service's authorize and an Item's Moves both read. Guards, required and
// given fields are not its business.
func MayMove(st typedef.State, tr typedef.Transition, who Who, it ItemFacts) bool {
	return MayTransition(tr, who, it) && MayLeaveClaimed(st, tr, who, it)
}

// Moves lists the to-states of the transitions out of state that who may
// make (MayMove), in the Type's order: never nil, empty when there are
// none. An agent session's powers and scopes are not its business: the
// item service checks those on the write.
func Moves(ty *typedef.Type, state string, who Who, it ItemFacts) []string {
	it.Mirror = MirrorOf(ty)
	st, _ := ty.State(state)
	moves := []string{}
	for _, tr := range ty.Transitions {
		if tr.From == state && MayMove(st, tr, who, it) {
			moves = append(moves, tr.To)
		}
	}
	return moves
}

// Why a move is withheld (Inbox PR 2a): the codes of item.WithheldMove.
const (
	// ReasonOwnRequest: the move says except: [creator], and the principal
	// (or the user an agent acts for) took part in creating the Item.
	ReasonOwnRequest = "own_request"
	// ReasonOwnContainer: the move says except: [container_creator], and
	// the principal took part in creating the Item's container.
	ReasonOwnContainer = "own_container"
	// ReasonClaimedByOther: the state has a claim, and the principal does
	// not hold it (someone else does, or nobody).
	ReasonClaimedByOther = "claimed_by_other"
)

// Withheld lists the moves out of state that who's `allowed` lets in but
// that MayMove refuses, in the Type's order, each with why: never nil,
// empty when there are none. A move `allowed` does not let them make is
// someone else's, not withheld, and is left out; so is every move for a
// customer. It shares MayMove's pieces, so it cannot disagree with Moves.
func Withheld(ty *typedef.Type, state string, who Who, it ItemFacts) []item.WithheldMove {
	it.Mirror = MirrorOf(ty)
	out := []item.WithheldMove{}
	if CustomerOf(item.Principal{Actor: who.Actor, OnBehalfOf: who.OnBehalfOf}) != "" {
		return out
	}
	st, _ := ty.State(state)
	for _, tr := range ty.Transitions {
		if tr.From != state || MayMove(st, tr, who, it) {
			continue
		}
		// What `allowed` alone says: tr is a copy, so clearing its except
		// list changes nothing in the Type.
		open := tr
		open.Except = nil
		if !MayTransition(open, who, it) {
			continue // someone else's move, not withheld from them
		}
		// The first refusal, in MayMove's order: except, then the claim.
		reason := ReasonClaimedByOther
		switch {
		case slices.Contains(tr.Except, typedef.AllowedCreator) &&
			TookPartInCreation(who.Actor, who.OnBehalfOf, it.CreatedBy, it.CreatedOnBehalfOf):
			reason = ReasonOwnRequest
		case slices.Contains(tr.Except, typedef.AllowedContainerCreator) &&
			TookPartInCreation(who.Actor, who.OnBehalfOf, it.ContainerCreatedBy, it.ContainerCreatedOnBehalfOf):
			reason = ReasonOwnContainer
		}
		out = append(out, item.WithheldMove{ToState: tr.To, Reason: reason})
	}
	return out
}

// WaitsOnWhom lists whom an Item of ty, in state, waits on (words
// everywhere: what a migrate's dry run compares under two versions):
// "role:<name>" for each role whose queue holds it (WaitsOnRole), and the
// principal ID of each person it waits on: one a waiting move names
// (principal:…), one a field entry's field holds (field:<id>), its
// claimant in a state with a claim, and its requester in a state that
// waits on them. Sorted, each once; nil when it waits on nobody.
//
// It reads the same pieces as WaitsOn and WaitsOnRole, so it cannot say
// otherwise: a claimed Item waits on its claimant only (MayLeaveClaimed
// lets nobody else make a waiting move), and a role only queues what
// nobody has claimed.
func WaitsOnWhom(ty *typedef.Type, state string, it ItemFacts) []string {
	st, ok := ty.State(state)
	if !ok {
		return nil
	}
	// A set as a map with empty values: Go has no set type, and struct{}
	// takes no room.
	whom := map[string]struct{}{}
	moves := WaitingMoves(ty, state)
	if st.Claim != "" {
		if holder, _ := it.Fields[st.Claim].(string); holder != "" && len(moves) > 0 {
			whom[holder] = struct{}{}
		}
	} else {
		for _, tr := range moves {
			for _, e := range NamedEntries(tr) {
				switch {
				case strings.HasPrefix(e, typedef.AllowedRolePrefix):
					whom[e] = struct{}{}
				case strings.HasPrefix(e, typedef.AllowedPrincipalPrefix):
					whom[strings.TrimPrefix(e, typedef.AllowedPrincipalPrefix)] = struct{}{}
				case strings.HasPrefix(e, typedef.AllowedFieldPrefix):
					for _, p := range principalsIn(it.Fields[strings.TrimPrefix(e, typedef.AllowedFieldPrefix)]) {
						whom[p] = struct{}{}
					}
				}
			}
		}
	}
	if WaitsOnRequester(ty, state) && !item.IsKernelActor(it.CreatedBy) {
		if r := cmp.Or(it.CreatedOnBehalfOf, it.CreatedBy); r != "" {
			whom[r] = struct{}{}
		}
	}
	if len(whom) == 0 {
		return nil
	}
	out := make([]string, 0, len(whom))
	for w := range whom {
		out = append(out, w)
	}
	// Map order is random in Go: sort for a stable answer.
	slices.Sort(out)
	return out
}

// principalsIn is the principal IDs a field's value holds: one, or each of
// a multi-valued field's.
func principalsIn(v any) []string {
	switch v := v.(type) {
	case string:
		if v != "" {
			return []string{v}
		}
	case []any:
		var out []string
		for _, x := range v {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return v
	}
	return nil
}
