package policy

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// Readers (private asks). A Type version may say who reads its Items:
//
//	readers: [creator, 'field:f_to', 'role:approver']
//
// The rule is judged at every read, beside the scope test, and only
// narrows: a reader must still read the Item's scope.
//
//   - creator: the caller's effective user (the user an agent acts for,
//     else the actor) is the Item's effective creator (IsRequester). So
//     the person an agent asked for reads it, and so do that person's
//     agents; a service reads what it created.
//   - field:<id>: the caller is a person acting as themselves (user:<id>,
//     for nobody), and the principal field holds them now.
//   - role:<name>: the caller is a person acting as themselves who holds
//     the role now.
//
// An agent therefore reads a private Item only as part of its creator.
// Nothing is kept per Item: the roles and the field are read at each read.
//
// The rule has two forms of one meaning, as the customers' and the
// services' have: ReadersCondition, a predicate over an Item row for the
// item service's SQL, and Reads, the pure rule Project applies. The
// property test holds both to one naive evaluator.

// ReaderRules is what the registered Types say about readers, as the
// arrays the SQL reads: one row per entry of each private Type version.
type ReaderRules struct {
	Types    []string
	Versions []int32
	Kinds    []string // creator, field, role
	Values   []string // "", the field ID, the role name
}

// ReaderRulesOf reads the readers of a set of Type versions.
func ReaderRulesOf(types []*typedef.Type) ReaderRules {
	var r ReaderRules
	for _, t := range types {
		for _, e := range t.ReaderEntries() {
			r.Types, r.Versions = append(r.Types, t.ID), append(r.Versions, int32(t.Version))
			r.Kinds, r.Values = append(r.Kinds, e.Kind), append(r.Values, e.Value)
		}
	}
	return r
}

// isPerson reports whether the principal is a person acting as
// themselves: the only caller a field: or role: entry admits.
func isPerson(p item.Principal) bool {
	return item.IsKind(p.Actor, item.KindUser) && (p.OnBehalfOf == "" || p.OnBehalfOf == p.Actor)
}

// ReadersArgs adds the named arguments ReadersCondition reads: the rule
// rows, the caller's effective user (@rd_user), whether they are a person
// acting as themselves (@rd_person, with @rd_actor) and the roles the
// actor holds in the namespace, read now (@rd_roles).
func ReadersArgs(p item.Principal, roles []string, r ReaderRules, args pgx.NamedArgs) {
	// A nil slice is sent as NULL, and unnest(NULL) is no rows: send empty
	// arrays instead.
	orEmpty := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	versions := r.Versions
	if versions == nil {
		versions = []int32{}
	}
	args["rd_t"], args["rd_v"], args["rd_k"], args["rd_x"] = orEmpty(r.Types), versions, orEmpty(r.Kinds), orEmpty(r.Values)
	args["rd_user"], args["rd_actor"] = cmp.Or(p.OnBehalfOf, p.Actor), p.Actor
	args["rd_person"], args["rd_roles"] = isPerson(p), orEmpty(roles)
	// The kernel's own actors are nobody's requester (IsRequester).
	if item.IsKernelActor(p.Actor) {
		args["rd_user"] = ""
	}
}

const readersOf = `(select * from unnest(@rd_t::text[], @rd_v::int[], @rd_k::text[], @rd_x::text[]) as rd(t, v, k, x))`

// ReadersCondition is the rule as a predicate over the Item row alias m
// (true for an Item whose Type version has no readers). Use it beside
// VisibleCondition.
func ReadersCondition(m string) string {
	return fmt.Sprintf(`(not exists (select 1 from `+readersOf+` where rd.t = %[1]s.type_id and rd.v = %[1]s.type_version)
	or exists (select 1 from `+readersOf+` where rd.t = %[1]s.type_id and rd.v = %[1]s.type_version and (
	    (rd.k = 'creator' and @rd_user <> '' and coalesce(%[1]s.created_on_behalf_of, %[1]s.created_by) = @rd_user)
	 or (rd.k = 'field' and @rd_person and (
	        (jsonb_typeof(%[1]s.fields -> rd.x) = 'string' and %[1]s.fields ->> rd.x = @rd_actor)
	     or (jsonb_typeof(%[1]s.fields -> rd.x) = 'array' and %[1]s.fields -> rd.x ? @rd_actor)))
	 or (rd.k = 'role' and @rd_person and rd.x = any(@rd_roles::text[])))))`, m)
}

// Reads reports whether the Type version's readers admit the principal
// for the Item. roles are the roles the actor holds in the namespace. A
// Type version without readers admits everyone; the scope test is the
// caller's, made before.
func Reads(p item.Principal, roles []string, it item.Item, ty *typedef.Type) bool {
	if ty == nil || !ty.Private() {
		return true
	}
	person := isPerson(p)
	for _, e := range ty.ReaderEntries() {
		switch e.Kind {
		case typedef.ReaderKindCreator:
			if IsRequester(p.Actor, p.OnBehalfOf, it.CreatedBy, it.CreatedOnBehalfOf) {
				return true
			}
		case typedef.ReaderKindField:
			if person && matchesEntry([]string{typedef.AllowedFieldPrefix + e.Value}, p.Actor, nil, it.Fields) {
				return true
			}
		case typedef.ReaderKindRole:
			if person && slices.Contains(roles, e.Value) {
				return true
			}
		}
	}
	return false
}
