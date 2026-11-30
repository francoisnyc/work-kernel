package itemservice

import (
	"context"
	"errors"

	"github.com/francoisnyc/work-kernel/internal/item"
)

// ListChanges (Phase B): the Items a caller can read that changed after a
// point, for a poller.
//
// commit_seq is not a cursor (docs/design.md, "Write path"): numbers are
// taken in one order and committed in another. The cursor is the
// transaction watermark instead, pg_snapshot_xmin of the reader's
// snapshot: every event whose transaction ID is below it has finished, and
// no later commit can carry one. A call returns the events with an ID in
// [the cursor sent, the current watermark), and that watermark is the next
// cursor, so every committed event falls in exactly one window.

// ListChangesRequest asks for the changes after a cursor.
type ListChangesRequest struct {
	Principal item.Principal
	// After is a cursor from an earlier result's Next; empty means from
	// now: no change, only a cursor.
	After    string
	PageSize int
}

// Change is one Item that changed, as the caller may see it now, with the
// commit_seq of its latest change in the window.
type Change struct {
	Item      item.Item
	CommitSeq int64
}

// ListChangesResult holds the changes, oldest first, and the next cursor
// (always set).
type ListChangesResult struct {
	Changes []Change
	Next    string
}

// ListChanges returns the Items the caller can read that changed after
// req.After, each once, through policy.Project. Customers, and agents
// acting for one, are refused (ErrForbidden).
func (k *Service) ListChanges(ctx context.Context, req ListChangesRequest) (ListChangesResult, error) {
	return ListChangesResult{}, errNotBuilt
}

// errNotBuilt marks the Phase B stub of ListChanges.
var errNotBuilt = errors.New("itemservice: not built yet (Phase B: tests first)")
