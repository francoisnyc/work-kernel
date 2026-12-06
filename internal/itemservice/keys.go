package itemservice

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
)

// Item keys (docs/design.md, "Item keys"). A keyed container has a key
// (PAY); an Item below it a number from the nearest keyed container above
// it (PAY-123). Keys are names, never the identity, and never in events.

// ErrKeyTaken means the key a create gives a keyed container is held, or
// was once held, by another container in the namespace (the API's
// ALREADY_EXISTS / KEY_TAKEN). It is a named exception to "hidden and
// missing look the same".
var ErrKeyTaken = errors.New("itemservice: key taken")

// CodeRenumberLimit refuses a move that would renumber more Items than
// MaxRenumber (metadata: limit, count).
const CodeRenumberLimit = "renumber_limit"

// MaxRenumber is how many Items one move may renumber. Until moves renumber
// (item keys, step 3) it is 0: a move that would change any Item's nearest
// keyed container is refused.
const MaxRenumber = 0

// errKeysNotBuilt stands in until item keys are built (step 2, PR 2).
var errKeysNotBuilt = fmt.Errorf("%w: item keys are not built yet", ErrInvalid)

// ResolveKey finds the Item a key names for p: PAY-123 (a current or a
// former number) or PAY (a keyed container), in canonical upper case.
// A key p cannot see, or that names nothing, is ErrNotFound; a malformed
// one an InvalidError on "key".
func (k *Service) ResolveKey(ctx context.Context, p item.Principal, key string) (uuid.UUID, error) {
	return uuid.Nil, errKeysNotBuilt
}
