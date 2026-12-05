package itemservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// ListEventsRequest asks for one page of an Item's history.
type ListEventsRequest struct {
	Principal item.Principal
	ItemID    uuid.UUID
	Limit     int    // as SearchRequest.Limit
	PageToken string // as SearchRequest.PageToken
}

// ListEventsResult is one page, oldest first by item_seq.
type ListEventsResult struct {
	Events        []Event
	NextPageToken string
	// The Item's Type version, which reads its field values.
	TypeID      string
	TypeVersion int
}

// Event is one accepted operation as a principal may see it: the event's
// shape, its values from item_event_values, and every other Item it names
// passed through visibility.
type Event struct {
	ItemID    uuid.UUID
	ItemSeq   int64
	CommitSeq int64
	// Op: create, update, transition, transition_requested,
	// transition_denied, transition_failed, hook_failed, link_added or
	// link_removed.
	Op        string
	CreatedAt time.Time

	// Attribution; the agent session is never shown.
	Actor, OnBehalfOf, OriginatingHook, CausationID, CorrelationID string
	Hop                                                            int

	TypeID      string // create
	TypeVersion int    // create; migrated: the version the Item is on from here
	// PreviousVersion is the version a migrated event left.
	PreviousVersion int
	// SourceSeq is the source's order number a mirror write carried
	// (mirrored, and a create by MirrorItem); 0 otherwise.
	SourceSeq   int64
	From        string // the state left (transition) or held in
	To          string // the state entered (transition; create: the first state)
	RequestedTo string // a held transition's requested state
	HoldID      *uuid.UUID
	Hook        string // hook_failed, incident_retried, hook_skipped
	Reason      string // a code: transition_denied, transition_failed, hook_failed, hook_skipped
	// Incident is the incident an incident_retried or a hook_skipped
	// event closes or retries; nil for every other event.
	Incident *uuid.UUID

	// Values are the fields this event set, with their values; a cleared
	// field is present with a nil value. A field whose value was erased
	// from item_event_values is not here but in Erased.
	Values map[string]any
	Erased []string

	// SetOps: for each multi-value field the write changed with a set
	// operation, what it asked for ("add" and "remove"); Values holds the
	// resulting sets.
	SetOps map[string]map[string][]any

	Readers []string // a narrowing: the new readers
	Inherit bool     // the Item dropped its own readers

	Container     *ItemRef // create in a container
	Moved         bool
	ContainerFrom *ItemRef // a move; nil is the top level
	ContainerTo   *ItemRef

	LinkType   string   // link_added, link_removed: the declared name
	LinkTarget *ItemRef // link_added, link_removed: the target
	// A transition that set a resolved link (Step 2, part 2) also names
	// LinkType and LinkTarget; LinkReplaced is the target it replaced.
	LinkReplaced *ItemRef

	// Added: the fields a reaction added to, with the amounts (the delta;
	// Values holds the results). A cleared or erased value is in neither.
	Added map[string]any
	// Reaction: reaction_failed's reaction (<type>:<id>); Reason its code.
	// Also reaction_applied's.
	Reaction string
	// ReactionTarget (Jira part 2, step 3b): the Item a reaction's outcome
	// record names (the Item it wrote, created or was refused by), through
	// visibility; nil when the record names none.
	ReactionTarget *ItemRef
	// Timer and Run: hook_ran and hook_failed of an acting timer's run
	// (Step 2, part 3).
	Timer string
	Run   int
}

// ItemRef is another Item named by an event: its ID, or Restricted (and no
// ID) when the principal cannot see it.
type ItemRef struct {
	ID         uuid.UUID
	Restricted bool
}

// ListEvents returns one page of an Item's history, projected for the
// principal. An Item the principal cannot see (or outside an agent
// session's scopes) is ErrNotFound. Anyone who sees the Item sees its whole
// history, reader lists included; a container named by an event that the
// principal cannot see now is Restricted.
func (k *Service) ListEvents(ctx context.Context, req ListEventsRequest) (ListEventsResult, error) {
	if err := requireNamespace(req.Principal); err != nil {
		return ListEventsResult{}, err
	}
	limit, err := pageSize(req.Limit)
	if err != nil {
		return ListEventsResult{}, err
	}
	key := requestKey("events", req.Principal, req.ItemID)
	after, err := decodeToken(req.PageToken, key, legacyRequestKey("events", req.Principal, req.ItemID))
	if err != nil {
		return ListEventsResult{}, err
	}
	// The Item is read like Get reads it (visibility, session scopes,
	// namespace), for the caller as a reader; an agent's read of it is
	// recorded below, once Project let it out.
	reader, err := k.asReader(ctx, req.Principal)
	if err != nil {
		return ListEventsResult{}, err
	}
	req.Principal = reader
	it, ty, read, err := k.load(ctx, reader, req.ItemID)
	if err != nil {
		return ListEventsResult{}, err
	}
	// The one door out: the history belongs to an Item the principal may
	// see, as Project says.
	it, ok := policy.Project(reader, []uuid.UUID{*it.ScopeID}, it, ty)
	if !ok {
		return ListEventsResult{}, ErrNotFound
	}
	if err := recordReads(ctx, k.pool, reader, read, privateRead(it, ty)); err != nil {
		return ListEventsResult{}, err
	}

	var afterSeq int64
	if after != nil {
		afterSeq = after.Seq
	}
	// A customer's history (Jira part 2, step 4a) is the create, the moves
	// and the updates that set or cleared a field they see; every other
	// event is left out in SQL, so a page is a page. What is left is
	// redacted below (customerEvent).
	customer := policy.CustomerOf(req.Principal) != ""
	listed := []string{}
	if customer {
		for _, f := range ty.Fields {
			if ty.CustomerSees(f.ID) {
				listed = append(listed, f.ID)
			}
		}
	}
	rows, err := k.pool.Query(ctx,
		`select e.item_seq, e.commit_seq, e.op, e.created_at, e.actor, coalesce(e.on_behalf_of, ''),
		        coalesce(e.originating_hook, ''), coalesce(e.causation_id, ''), coalesce(e.correlation_id, ''),
		        e.hop, coalesce(e.payload, '{}'), v.field_values, v.field_deltas
		 from item_events e
		 left join item_event_values v on v.item_id = e.item_id and v.item_seq = e.item_seq
		 where e.item_id = $1 and e.item_seq > $2
		   and (not $4 or `+lifecycle.EntrySQL("e")+` or (e.op in ('update', '`+lifecycle.OpMirrored+`') and (
		        jsonb_exists_any(coalesce(e.payload->'field_ids', '[]'::jsonb), $5::text[])
		        or jsonb_exists_any(coalesce(e.payload->'cleared_field_ids', '[]'::jsonb), $5::text[]))))
		 order by e.item_seq
		 limit $3`, req.ItemID, afterSeq, limit+1, customer, listed)
	if err != nil {
		return ListEventsResult{}, fmt.Errorf("read history: %w", err)
	}
	type raw struct {
		e       Event
		payload []byte
		values  []byte
		deltas  []byte
	}
	found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (raw, error) {
		var r raw
		r.e.ItemID = req.ItemID
		err := row.Scan(&r.e.ItemSeq, &r.e.CommitSeq, &r.e.Op, &r.e.CreatedAt, &r.e.Actor, &r.e.OnBehalfOf,
			&r.e.OriginatingHook, &r.e.CausationID, &r.e.CorrelationID, &r.e.Hop, &r.payload, &r.values, &r.deltas)
		return r, err
	})
	if err != nil {
		return ListEventsResult{}, fmt.Errorf("read history: %w", err)
	}
	res := ListEventsResult{TypeID: it.TypeID, TypeVersion: it.TypeVersion}
	if len(found) > limit {
		found = found[:limit]
		res.NextPageToken = encodeToken(pageToken{Request: key, Seq: found[len(found)-1].e.ItemSeq})
	}

	refs := refResolver{k: k, p: req.Principal, seen: map[uuid.UUID]*ItemRef{}}
	for _, r := range found {
		e, err := r.e.withPayload(ctx, r.payload, r.values, r.deltas, &refs)
		if err != nil {
			return ListEventsResult{}, err
		}
		if e.CausationID, err = refs.causation(ctx, req.ItemID, e.CausationID); err != nil {
			return ListEventsResult{}, err
		}
		if e.Op == lifecycle.OpMigrated {
			e.TypeID = it.TypeID
		}
		if customer {
			e = customerEvent(e, ty)
		}
		res.Events = append(res.Events, e)
	}
	return res, nil
}

// eventPayload is the stored shape of every kind of event (the keys the
// write paths use). Container keys are raw so that a key present with null
// (a move from the top level) differs from a key absent.
type eventPayload struct {
	TypeID         string          `json:"type_id"`
	TypeVersion    int             `json:"type_version"`
	State          string          `json:"state"`
	From           string          `json:"from"`
	To             string          `json:"to"`
	RequestedTo    string          `json:"requested_to"`
	HoldID         string          `json:"hold_id"`
	CanceledHoldID string          `json:"canceled_hold_id"`
	Hook           string          `json:"hook"`
	Reason         string          `json:"reason"`
	FieldIDs       []string        `json:"field_ids"`
	ClearedIDs     []string        `json:"cleared_field_ids"`
	Readers        []string        `json:"readers"`
	Inherit        bool            `json:"inherit"`
	ContainerID    *uuid.UUID      `json:"container_id"`
	ContainerFrom  json.RawMessage `json:"container_from"`
	ContainerTo    json.RawMessage `json:"container_to"`
	LinkType       string          `json:"link_type"`
	// target: a link's target (an Item ID); a reaction record's target (an
	// Item ID, or an undo's target event <item>:<seq>, whose seq history
	// does not show).
	Target string `json:"target"`
	// A transition that set a kernel-resolved link; a reaction's write.
	ResolvedTarget *uuid.UUID `json:"link_target"`
	LinkReplaced   *uuid.UUID `json:"link_replaced"`
	AddedIDs       []string   `json:"added_field_ids"`
	SetOpIDs       []string   `json:"set_op_field_ids"`
	Reaction       string     `json:"reaction"`
	Timer          string     `json:"timer"` // hook_ran, hook_failed: an acting timer's run
	Run            int        `json:"run"`
	// migrated: the two versions, and nothing else.
	FromVersion int `json:"from_version"`
	ToVersion   int `json:"to_version"`
	// mirrored, and a create by MirrorItem: the source's order number.
	SourceSeq int64 `json:"source_seq"`
	// incident_retried and hook_skipped: the incident.
	Incident *uuid.UUID `json:"incident"`
}

// withPayload fills the event from its stored payload and values.
func (e Event) withPayload(ctx context.Context, payload, values, deltas []byte, refs *refResolver) (Event, error) {
	var pl eventPayload
	if err := json.Unmarshal(payload, &pl); err != nil {
		return e, fmt.Errorf("read event payload: %w", err)
	}
	var vals map[string]any
	if values != nil {
		if err := json.Unmarshal(values, &vals); err != nil {
			return e, fmt.Errorf("read event values: %w", err)
		}
	}

	e.TypeID, e.TypeVersion = pl.TypeID, pl.TypeVersion
	if e.Op == lifecycle.OpMigrated {
		// The payload holds the two versions only; ListEvents adds the
		// Item's Type, which a migrate never changes.
		e.TypeVersion, e.PreviousVersion = pl.ToVersion, pl.FromVersion
	}
	e.From, e.To, e.RequestedTo = pl.From, pl.To, pl.RequestedTo
	if e.Op == "create" {
		e.To = pl.State
	}
	e.Hook, e.Reason, e.Reaction = pl.Hook, pl.Reason, pl.Reaction
	e.Timer, e.Run = pl.Timer, pl.Run
	e.Incident = pl.Incident
	e.SourceSeq = pl.SourceSeq
	for _, h := range []string{pl.HoldID, pl.CanceledHoldID} {
		if id, err := uuid.Parse(h); err == nil {
			e.HoldID = &id
		}
	}
	e.Readers, e.Inherit = pl.Readers, pl.Inherit

	// Values: what the event set, from item_event_values; a field it set
	// whose value is gone was erased; a field it cleared is nil.
	for _, id := range pl.FieldIDs {
		if v, ok := vals[id]; ok {
			if e.Values == nil {
				e.Values = map[string]any{}
			}
			e.Values[id] = v
		} else {
			e.Erased = append(e.Erased, id)
		}
	}
	for _, id := range pl.ClearedIDs {
		if e.Values == nil {
			e.Values = map[string]any{}
		}
		e.Values[id] = nil
	}
	slices.Sort(e.Erased)
	// Added: what a reaction added, from field_deltas, for the fields whose
	// value is still there (an erased value takes its delta with it).
	// SetOps: what each set operation asked for, from the same column.
	if len(pl.SetOpIDs) > 0 && deltas != nil {
		var ds map[string]map[string][]any
		if err := json.Unmarshal(deltas, &ds); err != nil {
			return e, fmt.Errorf("read event set operations: %w", err)
		}
		for _, id := range pl.SetOpIDs {
			if op, ok := ds[id]; ok {
				if e.SetOps == nil {
					e.SetOps = map[string]map[string][]any{}
				}
				e.SetOps[id] = op
			}
		}
	}
	if len(pl.AddedIDs) > 0 && deltas != nil {
		var ds map[string]any
		if err := json.Unmarshal(deltas, &ds); err != nil {
			return e, fmt.Errorf("read event deltas: %w", err)
		}
		for _, id := range pl.AddedIDs {
			if _, kept := vals[id]; !kept {
				continue
			}
			if d, ok := ds[id]; ok {
				if e.Added == nil {
					e.Added = map[string]any{}
				}
				e.Added[id] = d
			}
		}
	}

	var linkTarget *uuid.UUID
	var err error
	switch e.Op {
	case lifecycle.OpReactionApplied, lifecycle.OpReactionFailed, lifecycle.OpReactionSkipped:
		// A reaction's outcome record names the Item the reaction wrote,
		// created or was refused by: an Item ID, or (an undo's record) the
		// event it wrote, <item>:<seq>. Through visibility, like every
		// other Item an event names; the seq is not shown.
		idPart, _, _ := strings.Cut(pl.Target, ":")
		if id, perr := uuid.Parse(idPart); perr == nil {
			ref, rerr := refs.ref(ctx, id)
			if rerr != nil {
				return e, rerr
			}
			e.ReactionTarget = ref
		}
	default:
		if id, perr := uuid.Parse(pl.Target); perr == nil {
			linkTarget = &id
		}
	}
	if pl.ContainerID != nil {
		if e.Container, err = refs.ref(ctx, *pl.ContainerID); err != nil {
			return e, err
		}
	}
	if pl.ResolvedTarget != nil {
		linkTarget = pl.ResolvedTarget
	}
	if linkTarget != nil {
		e.LinkType = pl.LinkType
		if e.LinkTarget, err = refs.ref(ctx, *linkTarget); err != nil {
			return e, err
		}
	}
	if pl.LinkReplaced != nil {
		if e.LinkReplaced, err = refs.ref(ctx, *pl.LinkReplaced); err != nil {
			return e, err
		}
	}
	if pl.ContainerFrom != nil || pl.ContainerTo != nil {
		e.Moved = true
		if e.ContainerFrom, err = refs.raw(ctx, pl.ContainerFrom); err != nil {
			return e, err
		}
		if e.ContainerTo, err = refs.raw(ctx, pl.ContainerTo); err != nil {
			return e, err
		}
	}
	return e, nil
}

// refResolver passes the Items an event names through visibility, once per
// Item per call: one the principal cannot see now (or outside an agent
// session's scopes) is Restricted, with no ID.
type refResolver struct {
	k    *Service
	p    item.Principal
	seen map[uuid.UUID]*ItemRef
}

func (r *refResolver) ref(ctx context.Context, id uuid.UUID) (*ItemRef, error) {
	if ref, ok := r.seen[id]; ok {
		return ref, nil
	}
	ref := &ItemRef{ID: id}
	// Naming an Item in a history is not reading it: visibility decides
	// whether its ID is shown (namespace, readers, an agent session's
	// scopes), but no read is recorded, so a history never makes an agent's
	// later write need approval. (Review of Step 0, part 2: this used Get,
	// which recorded the read.)
	_, _, err := r.k.visibleItem(ctx, r.p, id)
	switch {
	case errors.Is(err, ErrNotFound):
		ref = &ItemRef{Restricted: true}
	case err != nil:
		return nil, err
	}
	r.seen[id] = ref
	return ref, nil
}

// causation passes an event's causation_id (<item>:<seq>) through
// visibility. Naming this Item, it stays. Naming another (a reaction's
// write on its target names the source), it is shown only if the principal
// can see that Item, and otherwise omitted, as is a value that does not
// parse: an ID-shaped field is not marked restricted, which would hint.
// Every path that returns events goes through ListEvents, so through this.
func (r *refResolver) causation(ctx context.Context, self uuid.UUID, causation string) (string, error) {
	if causation == "" {
		return "", nil
	}
	idPart, seq, ok := strings.Cut(causation, ":")
	if !ok || seq == "" {
		return "", nil
	}
	id, err := uuid.Parse(idPart)
	if err != nil {
		return "", nil
	}
	if id == self {
		return causation, nil
	}
	ref, err := r.ref(ctx, id)
	if err != nil {
		return "", err
	}
	if ref.Restricted {
		return "", nil
	}
	return causation, nil
}

// raw resolves a container key that may be absent or null (the top level).
func (r *refResolver) raw(ctx context.Context, b json.RawMessage) (*ItemRef, error) {
	var id *uuid.UUID
	if len(b) > 0 {
		if err := json.Unmarshal(b, &id); err != nil {
			return nil, fmt.Errorf("read event container: %w", err)
		}
	}
	if id == nil {
		return nil, nil
	}
	return r.ref(ctx, *id)
}

// customerEvent is what a customer sees of an event their history keeps
// (a create, a move, an update of a field they see): who, when, the states,
// and the values of the fields they see. Readers, containers, links,
// holds, hooks and reaction records are never theirs to see.
func customerEvent(e Event, ty *typedef.Type) Event {
	// No commit_seq: it counts everybody's writes (review of 2026-11-21).
	out := Event{ItemID: e.ItemID, ItemSeq: e.ItemSeq, Op: e.Op, CreatedAt: e.CreatedAt,
		Actor: e.Actor, OnBehalfOf: e.OnBehalfOf, OriginatingHook: e.OriginatingHook, CausationID: e.CausationID,
		CorrelationID: e.CorrelationID, Hop: e.Hop, TypeID: e.TypeID, TypeVersion: e.TypeVersion, From: e.From, To: e.To}
	for f, v := range e.Values {
		if ty.CustomerSees(f) {
			if out.Values == nil {
				out.Values = map[string]any{}
			}
			out.Values[f] = v
		}
	}
	for _, f := range e.Erased {
		if ty.CustomerSees(f) {
			out.Erased = append(out.Erased, f)
		}
	}
	for f, op := range e.SetOps {
		if ty.CustomerSees(f) {
			if out.SetOps == nil {
				out.SetOps = map[string]map[string][]any{}
			}
			out.SetOps[f] = op
		}
	}
	for f, d := range e.Added {
		if ty.CustomerSees(f) {
			if out.Added == nil {
				out.Added = map[string]any{}
			}
			out.Added[f] = d
		}
	}
	return out
}
