package typedef

import (
	"slices"
	"strings"
)

// Private asks: who may read an Item of a Type version. The Type says
//
//	readers: [creator, 'field:f_to', 'role:approver']
//
// and the kernel judges it at every read, beside the scope test (it only
// narrows: a reader must still read the Item's scope):
//
//   - creator: whoever created the Item, as a whole: the person an agent
//     acted for, and that person's agents; or the service itself.
//   - field:<id>: the person the principal field holds now (any member of
//     a set).
//   - role:<name>: a person who holds the role now.
//
// field: and role: match people only (a user acting as themselves): an
// agent reads such an Item only as part of its creator. Roles and the
// field are read at each read, so nothing is kept and nothing goes stale.
// A Type without the key is read by everyone who reads its scope.

// ReadersCreator is the readers entry for the Item's creator. The other
// entries share their prefixes with `allowed`: AllowedFieldPrefix and
// AllowedRolePrefix.
const ReadersCreator = "creator"

// Private reports whether the Type version says who reads its Items.
func (t *Type) Private() bool { return len(t.Readers) > 0 }

// readerEntry splits a readers entry into its kind (creator, field or
// role) and its value (the field ID, the role name); ok is false for
// anything else. It is the one place the entries are read: the load check
// and the policy rules share it.
func readerEntry(e string) (kind, value string, ok bool) {
	if e == ReadersCreator {
		return ReadersCreator, "", true
	}
	if id, isField := strings.CutPrefix(e, AllowedFieldPrefix); isField && id != "" {
		return "field", id, true
	}
	if name, isRole := strings.CutPrefix(e, AllowedRolePrefix); isRole && name != "" {
		return "role", name, true
	}
	return "", "", false
}

// The kinds ReaderEntries returns.
const (
	ReaderKindCreator = ReadersCreator
	ReaderKindField   = "field"
	ReaderKindRole    = "role"
)

// ReaderEntry is one entry of readers: its kind and, for a field or a
// role, the field ID or the role name.
type ReaderEntry struct{ Kind, Value string }

// ReaderEntries returns the Type's readers, parsed. A loaded Type has
// only entries that parse; any other is left out (and admits nobody).
func (t *Type) ReaderEntries() []ReaderEntry {
	var out []ReaderEntry
	for _, e := range t.Readers {
		if kind, value, ok := readerEntry(e); ok {
			out = append(out, ReaderEntry{kind, value})
		}
	}
	return out
}

// checkReaders checks the key, failing closed: each entry is creator,
// field:<id> or role:<name>, once; a field is a principal field of the
// version; and the key is not on a mirrored Type (MirrorItem's readers are
// its bound user's) nor on one a customer sees (the customer rule decides
// that, by own, shared and customer_fields).
func (t *Type) checkReaders(r reporter) {
	if len(t.Readers) == 0 {
		return
	}
	if t.Mirrored() {
		r.fail(CodeConflict, "readers", "Remove readers: a mirrored Type's Items are read by their scope",
			"readers is declared on a mirrored Type")
	}
	if len(t.Own) > 0 || len(t.Shared) > 0 || len(t.CustomerFields) > 0 {
		r.fail(CodeConflict, "readers", "Remove readers, or own, shared and customer_fields: a customer never reads an Item with readers",
			"readers is declared on a Type a customer sees (own, shared or customer_fields)")
	}
	for i, e := range t.Readers {
		p := at("readers", i)
		kind, value, ok := readerEntry(e)
		switch {
		case !ok:
			r.fail(CodeInvalidValue, p, "Write creator, field:<id> or role:<name>",
				"readers entry %q is not creator, field:<id> or role:<name>", e)
			continue
		case slices.Contains(t.Readers[:i], e):
			r.fail(CodeDuplicate, p, "Remove the second one", "readers names %s twice", e)
			continue
		}
		if kind == ReaderKindRole && !roleNameRe.MatchString(value) {
			r.fail(CodeInvalidValue, p, "Write role:<name>, a role's name", "readers entry %q does not name a role", e)
		}
		if kind != ReaderKindField {
			continue
		}
		f, declared := t.Field(value)
		switch {
		case !declared:
			r.fail(CodeUnknownField, p, "Declare the field, or name another", "readers names field %q, which is not declared", value)
		case f.Type != Principal:
			r.fail(CodeWrongFieldType, p, "Name a principal field", "readers names field %s, which is not a principal field", value)
		}
	}
}
