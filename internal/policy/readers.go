package policy

import (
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
//
// STUB (private asks, Phase B): returns no rules.
func ReaderRulesOf(types []*typedef.Type) ReaderRules { return ReaderRules{} }

// ReadersArgs adds the named arguments ReadersCondition reads. roles are
// the roles the actor holds in the namespace, read now.
//
// STUB (private asks, Phase B): adds nothing.
func ReadersArgs(p item.Principal, roles []string, r ReaderRules, args pgx.NamedArgs) {}

// ReadersCondition is the rule as a predicate over the Item row alias m
// (true for an Item whose Type version has no readers). Use it beside
// VisibleCondition.
//
// STUB (private asks, Phase B): always true.
func ReadersCondition(m string) string { return "true" }

// Reads reports whether the Type version's readers admit the principal
// for the Item. roles are the roles the actor holds in the namespace. A
// Type version without readers admits everyone; the scope test is the
// caller's, made before.
//
// STUB (private asks, Phase B): always true.
func Reads(p item.Principal, roles []string, it item.Item, ty *typedef.Type) bool { return true }
