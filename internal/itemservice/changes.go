package itemservice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/policy"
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
	// Phase M (stub: not read yet). Mine: only the Items the caller
	// created (this actor, acting for this user). SkipOwn: leave out an
	// Item whose changes in the window are all the caller's own. Wait:
	// when nothing changed, how long to wait for a change, at most
	// MaxChangesWait.
	Mine    bool
	SkipOwn bool
	Wait    time.Duration
}

// MaxChangesWait is the longest a ListChanges call waits for a change.
const MaxChangesWait = 30 * time.Second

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

// changesToken is a ListChanges cursor: the window's low end (the
// watermark the last call reached) and, inside a window too large for one
// page, its high end and the last Item given.
type changesToken struct {
	Key string `json:"k"`
	Lo  uint64 `json:"lo"`
	// Hi, AfterXid and AfterID: set only to continue a window.
	Hi       uint64    `json:"hi,omitempty"`
	AfterXid uint64    `json:"ax,omitempty"`
	AfterID  uuid.UUID `json:"ai,omitzero"`
}

func (t changesToken) encode() string {
	b, _ := json.Marshal(t)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ListChanges returns the Items the caller can read that changed after
// req.After, each once, through policy.Project. Customers, and agents
// acting for one, are refused (ErrForbidden).
func (k *Service) ListChanges(ctx context.Context, req ListChangesRequest) (ListChangesResult, error) {
	p := req.Principal
	if err := requireNamespace(p); err != nil {
		return ListChangesResult{}, err
	}
	if err := checkPublicPrincipal(p); err != nil {
		return ListChangesResult{}, err
	}
	if policy.CustomerOf(p) != "" {
		return ListChangesResult{}, fmt.Errorf("%w: a customer does not list changes", ErrForbidden)
	}
	if err := checkSession(ctx, k.pool, p); err != nil {
		return ListChangesResult{}, err
	}
	limit, err := pageSize(req.PageSize)
	if err != nil {
		return ListChangesResult{}, err
	}
	key := requestKey("changes", p, nil)
	// The watermark now: every transaction with an ID below it has
	// finished, and no later commit can carry one.
	var now uint64
	if err := k.pool.QueryRow(ctx, `select pg_snapshot_xmin(pg_current_snapshot())::text::numeric::bigint`).Scan(&now); err != nil {
		return ListChangesResult{}, fmt.Errorf("read the watermark: %w", err)
	}
	if req.After == "" {
		return ListChangesResult{Next: changesToken{Key: key, Lo: now}.encode()}, nil
	}
	t, err := decodeChanges(req.After, key)
	if err != nil {
		return ListChangesResult{}, err
	}
	hi := t.Hi
	if hi == 0 {
		hi = now
	}
	// Each Item once, at its latest event in the window [lo, hi), ordered
	// by that event's transaction, then the Item: a fixed order, since
	// every transaction in the window has finished.
	rows, err := k.pool.Query(ctx,
		`select id, commit_seq, x from (
		     select distinct on (e.item_id) e.item_id as id, e.commit_seq, e.xid::text::numeric::bigint as x
		       from item_events e join items i on i.id = e.item_id
		      where i.namespace_id = $1
		        and e.xid >= $2::text::xid8 and e.xid < $3::text::xid8
		      order by e.item_id, e.item_seq desc
		 ) latest
		 where (x, id) > ($4, $5::uuid)
		 order by x, id
		 limit $6`,
		nsOf(p), strconv.FormatUint(t.Lo, 10), strconv.FormatUint(hi, 10), int64(t.AfterXid), t.AfterID, limit+1)
	if err != nil {
		return ListChangesResult{}, fmt.Errorf("read changes: %w", err)
	}
	type change struct {
		id     uuid.UUID
		commit int64
		x      int64
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (change, error) {
		var c change
		return c, r.Scan(&c.id, &c.commit, &c.x)
	})
	if err != nil {
		return ListChangesResult{}, fmt.Errorf("read changes: %w", err)
	}
	next := changesToken{Key: key, Lo: hi}
	if len(found) > limit {
		found = found[:limit]
		last := found[len(found)-1]
		next = changesToken{Key: key, Lo: t.Lo, Hi: hi, AfterXid: uint64(last.x), AfterID: last.id}
	}
	var out []Change
	var read []*uuid.UUID
	for _, c := range found {
		// Visibility, the agent session's scopes, then Project: the one
		// door out. An Item the caller cannot read is not there.
		it, policyScope, err := k.visibleItem(ctx, p, c.id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return ListChangesResult{}, err
		}
		ty, err := k.loadType(ctx, k.pool, it.TypeID, it.TypeVersion)
		if err != nil {
			return ListChangesResult{}, err
		}
		it, ok := policy.Project(p, []uuid.UUID{*it.ScopeID}, it, ty)
		if !ok {
			continue
		}
		out = append(out, Change{Item: it, CommitSeq: c.commit})
		read = append(read, policyScope)
	}
	// An agent's read is recorded for the write rule, as for any read.
	if err := recordReads(ctx, k.pool, p, read); err != nil {
		return ListChangesResult{}, err
	}
	return ListChangesResult{Changes: out, Next: next.encode()}, nil
}

// decodeChanges reads a cursor and checks it is this caller's.
func decodeChanges(token, key string) (changesToken, error) {
	bad := &InvalidError{Path: "after", Reason: "not a cursor of this caller"}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return changesToken{}, bad
	}
	var t changesToken
	if err := json.Unmarshal(b, &t); err != nil || t.Key != key || t.Lo == 0 {
		return changesToken{}, bad
	}
	return t, nil
}
