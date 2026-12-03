package typedef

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

// checkReaders checks the key, failing closed.
//
// STUB (private asks, Phase B): the load checks are not written yet; the
// tests in readers_test.go say what they are.
func (t *Type) checkReaders(r reporter) {}
