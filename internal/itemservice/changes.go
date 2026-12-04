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
	// Phase M: how a workflow hears a person decide. Mine: only the Items
	// the caller created (this actor, acting for this user). SkipOwn:
	// leave out an Item whose changes in the window are all the caller's
	// own (the kernel's are not). Wait: when nothing changed, how long to
	// wait for a change, at most MaxChangesWait; never on a call from now.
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
	if req.Wait < 0 || req.Wait > MaxChangesWait {
		return ListChangesResult{}, &InvalidError{Path: "wait_seconds",
			Reason: fmt.Sprintf("a wait is 0 to %d seconds", int(MaxChangesWait/time.Second))}
	}
	// Ask; when nothing came and the caller waits, ask again from the new
	// cursor every changesPoll until something does or the wait is over.
	// The time is the server's own, not a workflow's: this is no workflow
	// code.
	// The caller as a reader: its roles are read once, for every statement
	// of the call and for policy.Project (a Type's readers). A role given
	// while the call waits counts from the next call.
	reader, err := k.asReader(ctx, p)
	if err != nil {
		return ListChangesResult{}, err
	}
	p, req.Principal = reader, reader
	// An agent session's scopes, read once for the call: the window takes
	// them, so a page fills, and a cursor names, only Items inside them.
	c, err := loadCaps(ctx, k.pool, p)
	if err != nil {
		return ListChangesResult{}, err
	}
	deadline := time.Now().Add(req.Wait)
	after := req.After
	for {
		found, next, err := k.changesOnce(ctx, req, c, after, limit)
		if err != nil {
			return ListChangesResult{}, err
		}
		var out []Change
		var read []*uuid.UUID
		var priv []uuid.UUID
		for _, c := range found {
			// Visibility, the agent session's scopes, then Project: the
			// one door out. An Item the caller cannot read is not there.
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
			it, ok := policy.Project(reader, []uuid.UUID{*it.ScopeID}, it, ty)
			if !ok {
				continue
			}
			out = append(out, Change{Item: it, CommitSeq: c.commit})
			read = append(read, policyScope)
			if ty.Private() {
				priv = append(priv, it.ID)
			}
		}
		// An agent's read is recorded for the write rule, as for any read.
		if err := recordReads(ctx, k.pool, p, read, priv); err != nil {
			return ListChangesResult{}, err
		}
		res := ListChangesResult{Changes: out, Next: next}
		left := time.Until(deadline)
		if len(out) > 0 || req.After == "" || left <= 0 {
			return res, nil
		}
		after = next
		// A timer, not time.Sleep, so a canceled call stops waiting.
		t := time.NewTimer(min(changesPoll, left))
		select {
		case <-ctx.Done():
			t.Stop()
			return res, nil
		case <-t.C:
		}
	}
}

// changesPoll is how often a waiting ListChanges asks again.
const changesPoll = 500 * time.Millisecond

// windowChange is one Item that changed in a window, before visibility.
type windowChange struct {
	id     uuid.UUID
	commit int64
	x      int64
}

// changesOnce reads one window from the cursor after: the Items that
// changed, each once, among those the caller reads inside the agent
// session's scopes c (nil: no session), and the next cursor. ListChanges
// still checks each one (visibleItem) and projects it.
func (k *Service) changesOnce(ctx context.Context, req ListChangesRequest, c *caps, after string, limit int) ([]windowChange, string, error) {
	p := req.Principal
	key := requestKey("changes", p, nil)
	// The watermark now: every transaction with an ID below it has
	// finished, and no later commit can carry one.
	var now uint64
	if err := k.pool.QueryRow(ctx, `select pg_snapshot_xmin(pg_current_snapshot())::text::numeric::bigint`).Scan(&now); err != nil {
		return nil, "", fmt.Errorf("read the watermark: %w", err)
	}
	if after == "" {
		return nil, changesToken{Key: key, Lo: now}.encode(), nil
	}
	t, err := decodeChanges(after, key, legacyRequestKey("changes", p, nil))
	if err != nil {
		return nil, "", err
	}
	hi := t.Hi
	if hi == 0 {
		hi = now
	}
	// Each Item once, at its latest event in the window [lo, hi), ordered
	// by that event's transaction, then the Item: a fixed order, since
	// every transaction in the window has finished.
	// Only the Items the caller reads enter the window (seeCondition: the
	// scope test, the customer rule, the service rule, a Type's readers),
	// and of an agent session's, only those inside its scopes (the session
	// filter, as Search and List take it), both before the limit: a page
	// fills with them, and a cursor that continues inside the window never
	// names an Item the caller cannot read (private asks) or one outside
	// the session. ListChanges still passes each one through visibleItem
	// and Project.
	args, err := k.seeArgs(ctx, p)
	if err != nil {
		return nil, "", err
	}
	with, inSession := "", ""
	if cte, cond := sessionFilter(c, "i", args); cte != "" {
		with, inSession = "with recursive "+cte+"\n", cond
	}
	args["ns"], args["lo"], args["hi"] = nsOf(p), strconv.FormatUint(t.Lo, 10), strconv.FormatUint(hi, 10)
	args["after_x"], args["after_id"], args["limit"] = int64(t.AfterXid), t.AfterID, limit+1
	args["mine"], args["skip_own"], args["c_actor"], args["c_behalf"] = req.Mine, req.SkipOwn, p.Actor, p.OnBehalfOf
	rows, err := k.pool.Query(ctx,
		with+`select id, commit_seq, x from (
		     select distinct on (e.item_id) e.item_id as id, e.commit_seq, e.xid::text::numeric::bigint as x
		       from item_events e join items i on i.id = e.item_id join scopes s on s.id = i.scope_id
		      where i.namespace_id = @ns
		        and e.xid >= @lo::text::xid8 and e.xid < @hi::text::xid8
		        and (not @mine or (i.created_by = @c_actor and i.created_on_behalf_of is not distinct from nullif(@c_behalf, '')))
		        and (not @skip_own or not (e.actor = @c_actor and coalesce(e.on_behalf_of, '') = @c_behalf))
		        and `+seeCondition("i")+inSession+`
		      order by e.item_id, e.item_seq desc
		 ) latest
		 where (x, id) > (@after_x, @after_id::uuid)
		 order by x, id
		 limit @limit`, args)
	if err != nil {
		return nil, "", fmt.Errorf("read changes: %w", err)
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (windowChange, error) {
		var c windowChange
		return c, r.Scan(&c.id, &c.commit, &c.x)
	})
	if err != nil {
		return nil, "", fmt.Errorf("read changes: %w", err)
	}
	next := changesToken{Key: key, Lo: hi}
	if len(found) > limit {
		found = found[:limit]
		last := found[len(found)-1]
		next = changesToken{Key: key, Lo: t.Lo, Hi: hi, AfterXid: uint64(last.x), AfterID: last.id}
	}
	return found, next.encode(), nil
}

// decodeChanges reads a cursor and checks it is this caller's (key, or the
// legacy key).
func decodeChanges(token, key, legacy string) (changesToken, error) {
	bad := &InvalidError{Path: "after", Reason: "not a cursor of this caller"}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return changesToken{}, bad
	}
	var t changesToken
	if err := json.Unmarshal(b, &t); err != nil || (t.Key != key && t.Key != legacy) || t.Lo == 0 {
		return changesToken{}, bad
	}
	return t, nil
}
