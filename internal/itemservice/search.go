package itemservice

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/policy"
)

const (
	// defaultSearchWait bounds how long Search waits for min_seq.
	defaultSearchWait = 2 * time.Second
	// catchUpPoll is how often Search looks at the commit counter while it waits.
	catchUpPoll = 20 * time.Millisecond
)

// SearchRequest asks for the Items whose string field values match Query.
type SearchRequest struct {
	Principal item.Principal
	Query     string // words; an Item must contain all of them
	// MinSeq is optional: "do not answer from a state older than this
	// commit_seq". Pass the commit_seq a write returned to read that write.
	MinSeq int64
	// Wait bounds how long to wait for MinSeq; zero means the default (2 s).
	// time.Duration is a count of nanoseconds with units in its type, so
	// callers write 500*time.Millisecond.
	Wait  time.Duration
	Limit int // the page size: zero means 50; more than 500 is read as 500
	// Filter narrows the search; a filter alone (no words) is a search.
	Filter Filter
	// PageToken is the previous page's NextPageToken, sent with the same
	// request; with any other request, caller or namespace it is ErrInvalid.
	PageToken string
	// OrderBy sorts by a declared field instead of newest first; nil keeps
	// newest first.
	OrderBy *OrderBy
}

// OrderBy sorts Search and List by one declared field: ascending unless
// Desc, Items without a value last in both directions, ties by Item ID
// ascending. The field must be a string, int, date or enum, with one type
// across the selected Types (or across every registered Type that declares
// it when none is selected); else an InvalidError on order_by. Strings and
// enum names compare byte by byte, never by locale. Items whose Type does
// not declare the field sort as unset.
// OrderWaitingSince is the one order that is no field: oldest waiting
// first, by when the Item entered its state. Only with Filter.WaitingOn.
const OrderWaitingSince = "waiting_since"

// OrderIncidentOpened is the other order that is no field: by when the
// Item's oldest incident not yet closed opened. Only with Filter.Incident.
const OrderIncidentOpened = "incident_opened"

type OrderBy struct {
	Field string
	Desc  bool
}

// SearchResult holds the matching Items, newest first or in the request's
// order, as the principal may see them.
type SearchResult struct {
	Items         []item.Item
	NextPageToken string // empty on the last page
}

// Search returns the Items that match the query and that the principal can
// see. If MinSeq is set it first waits, up to Wait, until that write and
// every older transaction are visible (see waitForCommit), and returns
// ErrNotCaughtUp if they are not.
//
// Today search reads the same Postgres the writes go to, so the wait ends at
// once. The contract is here so it still holds when search has its own index.
func (k *Service) Search(ctx context.Context, req SearchRequest) (SearchResult, error) {
	// The caller as a reader, first: its roles are read once, and every
	// statement of the request uses them (private asks).
	reader, err := k.asReader(ctx, req.Principal)
	if err != nil {
		return SearchResult{}, err
	}
	req.Principal = reader
	q, err := k.searchQuery(ctx, req)
	if err != nil {
		return SearchResult{}, err
	}
	if err := k.waitForCommit(ctx, req.MinSeq, req.Wait); err != nil {
		return SearchResult{}, err
	}
	found, next, err := k.page(ctx, q)
	if err != nil {
		return SearchResult{}, err
	}
	// The ops list: each row with its incidents not yet closed, before
	// Project, which decides who is shown them.
	if req.Filter.Incident != nil {
		if err := fillIncidents(ctx, k.pool, found); err != nil {
			return SearchResult{}, err
		}
	}
	// Every outbound path goes through Project, with each Item's own Type
	// version (a customer sees its customer fields only). Any count or
	// total is taken from what Project returns, never before it. An
	// agent's read of every result is recorded for the write rule.
	items := make([]item.Item, 0, len(found))
	var read []*uuid.UUID
	var priv []uuid.UUID
	for _, h := range found {
		ty, err := k.loadType(ctx, k.pool, h.it.TypeID, h.it.TypeVersion)
		if err != nil {
			return SearchResult{}, err
		}
		if projected, ok := policy.Project(reader, []uuid.UUID{*h.it.ScopeID}, h.it, ty); ok {
			items = append(items, projected)
			read = append(read, h.policyScope)
			if ty.Private() {
				priv = append(priv, h.it.ID)
			}
		}
	}
	if err := recordReads(ctx, k.pool, req.Principal, read, priv); err != nil {
		return SearchResult{}, err
	}
	if req.Filter.WaitingOn != "" {
		if err := k.fillMoves(ctx, req.Principal, items); err != nil {
			return SearchResult{}, err
		}
	}
	return SearchResult{Items: items, NextPageToken: next}, nil
}

// searchQuery checks a search and resolves it into the page query that
// Search runs (pageSQL): the same for the read and for the plan test.
func (k *Service) searchQuery(ctx context.Context, req SearchRequest) (itemQuery, error) {
	if req.Principal.Actor == "" || (strings.TrimSpace(req.Query) == "" && req.Filter.empty()) {
		return itemQuery{}, fmt.Errorf("%w: actor and words or a filter are required", ErrInvalid)
	}
	if err := checkPublicPrincipal(req.Principal); err != nil {
		return itemQuery{}, err
	}
	if err := checkSession(ctx, k.pool, req.Principal); err != nil {
		return itemQuery{}, err
	}
	if req.MinSeq < 0 || req.Wait < 0 {
		return itemQuery{}, fmt.Errorf("%w: min_seq and wait cannot be negative", ErrInvalid)
	}
	// A customer never sees commit_seq, so never sends it (Jira part 2,
	// step 4a review): refused whatever its value, so it probes nothing.
	if req.MinSeq != 0 && policy.CustomerOf(req.Principal) != "" {
		return itemQuery{}, &InvalidError{Path: "min_seq", Reason: "a customer does not send min_seq"}
	}
	limit, err := pageSize(req.Limit)
	if err != nil {
		return itemQuery{}, err
	}
	filter, err := k.resolveFilter(ctx, req.Principal, req.Filter)
	if err != nil {
		return itemQuery{}, err
	}
	order, err := k.resolveOrder(ctx, req.Principal, req.Filter, req.OrderBy)
	if err != nil {
		return itemQuery{}, err
	}
	// The order is part of what a token is bound to: a token of one order
	// names a place that means nothing in another.
	params := struct {
		Query   string
		Filter  Filter
		OrderBy *OrderBy
	}{strings.TrimSpace(req.Query), req.Filter, req.OrderBy}
	key := requestKey("search", req.Principal, params)
	after, err := decodeToken(req.PageToken, key, legacyRequestKey("search", req.Principal, params))
	if err != nil {
		return itemQuery{}, err
	}
	return itemQuery{
		p: req.Principal, words: strings.TrimSpace(req.Query), filter: filter, order: order,
		limit: limit, after: after, key: key,
	}, nil
}

// waitForCommit returns once the write named by minSeq is visible and every
// transaction older than it has finished: the write's transaction ID is below
// the snapshot xmin, the oldest transaction still running. A commit_seq whose
// event cannot be found yet (still committing, or rolled back) is not reached.
// It gives up with ErrNotCaughtUp after wait, or with the context's error if
// the caller goes away first.
//
// It does not promise every lower commit_seq: a younger transaction may hold
// a lower number and still be running. commit_seq names a write; it is not a
// cursor (docs/design.md, Write path).
func (k *Service) waitForCommit(ctx context.Context, minSeq int64, wait time.Duration) error {
	if minSeq == 0 {
		return nil
	}
	if wait == 0 {
		wait = defaultSearchWait
	}
	deadline := time.Now().Add(wait)
	for {
		var reached bool
		err := k.pool.QueryRow(ctx,
			`select xid < pg_snapshot_xmin(pg_current_snapshot()) from item_events where commit_seq = $1`,
			minSeq).Scan(&reached)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read the watermark: %w", err)
		}
		if reached {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%w: write %d and the transactions before it are not all visible yet", ErrNotCaughtUp, minSeq)
		}
		// select waits on several channels at once and takes whichever is
		// ready first: here, the caller giving up or the next poll.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(catchUpPoll):
		}
	}
}
