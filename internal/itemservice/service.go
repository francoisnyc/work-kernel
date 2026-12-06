// Package itemservice holds the write operations (create, update, transition, link,
// archive) and reads. Every change to an Item goes through this package.
package itemservice

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// Go reports failures as returned values, not exceptions. These "sentinel"
// errors are compared with errors.Is, much like catching a specific
// exception class in Java.
var (
	// ErrInvalid means the request is malformed (for example, no idempotency
	// key) or names a Type that is not registered.
	ErrInvalid = errors.New("itemservice: invalid request")
	// ErrNotFound means no Item has the given ID, or the principal may not
	// see it. The two cases are deliberately indistinguishable.
	ErrNotFound = errors.New("itemservice: item not found")
	// ErrRejected means the request is well formed but the Item's Type refuses
	// it: an unknown or mistyped field, or an illegal transition. The error
	// text carries the reason.
	ErrRejected = errors.New("itemservice: rejected")
	// ErrStale means the request named an expected item_seq or content_seq
	// and the Item has moved since. Unlike ErrRejected, the write may well be fine: the caller
	// should re-read the Item and try again.
	ErrStale = errors.New("itemservice: stale")
	// ErrForbidden means the principal can see the Item and the move is legal,
	// but the transition's `allowed` list does not include them. It is never
	// returned for an Item the principal cannot see: that is ErrNotFound, so
	// the Item's existence does not leak.
	ErrForbidden = errors.New("itemservice: forbidden")
	// ErrNotCaughtUp means a read asked for a min_seq that was not reached
	// within its wait. Nothing is wrong: the caller may simply try again.
	ErrNotCaughtUp = errors.New("itemservice: not caught up")
	// ErrIdempotencyKeyReuse means the key was already used with a different request.
	ErrIdempotencyKeyReuse = errors.New("itemservice: idempotency key reused with a different request")
)

// defaultNamespace is the namespace of a principal that names none.
const defaultNamespace = "default"

// nsOf returns the namespace a principal acts in.
func nsOf(p item.Principal) string {
	if p.Namespace == "" {
		return defaultNamespace
	}
	return p.Namespace
}

// CreateRequest asks for a new Item.
type CreateRequest struct {
	IdempotencyKey string
	Principal      item.Principal
	TypeID         string
	TypeVersion    int
	State          string         // optional; if set it must be the Type's initial state
	Fields         map[string]any // keyed by stable field ID
	ContainerID    *uuid.UUID
	Attribution    item.Attribution // optional; what caused this write
	// Narrow is optional. Without it the Item is in its container's scope
	// (the namespace's root scope when it has no container). With it the
	// Item gets a scope node of its own, readable only by the readers named,
	// and only by those of them who can read the container.
	Narrow *Narrow
	// Requester (Jira part 2, step 4a) is the customer a person creates
	// the Item for (a phone call): stored as created_on_behalf_of. Only a
	// user may name one, only a customer the container admits. omitempty
	// keeps the idempotency hash of a request without it as before.
	Requester string `json:",omitempty"`
	// Key is a keyed container's key (item keys): required when the Type
	// version is keyed, refused otherwise; lower case is taken as upper
	// case.
	Key string `json:",omitempty"`
}

// Narrow names the readers of a narrowed Item, as opaque principal IDs.
type Narrow struct {
	Readers []string
}

// WriteResult is returned by every write.
type WriteResult struct {
	ItemID    uuid.UUID `json:"item_id"`
	CommitSeq int64     `json:"commit_seq"`
	ItemSeq   int64     `json:"item_seq"`
	// Outcome is set by Mirror only: MirrorApplied or MirrorSuperseded
	// (lifecycle's words). omitempty keeps every other stored result as
	// it was.
	Outcome string `json:"outcome,omitempty"`
}

// Service keeps all Item state in Postgres. The only thing it holds in
// memory is parsed Types, which never change once registered.
type Service struct {
	pool         *pgxpool.Pool
	types        *typedef.Cache // nil when Options.CacheTypes is false
	readers      readerCache    // the readers the registered Types declare (private asks)
	writeTimeout time.Duration
	maxWait      time.Duration    // the longest Transition.Wait accepted
	now          func() time.Time // the clock guards read today from
	clockSkew    time.Duration    // tests only: see Options.ClockSkew
	clock        func() time.Time // tests only: see Options.Clock
}

// DefaultWriteTimeout bounds every statement of a write. A write that waits
// longer (on a lock, say) fails and rolls back instead of holding its
// transaction open: an open transaction holds back the min_seq watermark for
// the whole database.
const DefaultWriteTimeout = 5 * time.Second

// Options tune a Service.
type Options struct {
	// CacheTypes keeps each parsed Type version in memory after its first
	// read. New turns it on: in Step 5 the cache cut single-writer write
	// latency by 19-30% (docs/journal.md).
	CacheTypes bool
	// WriteTimeout is the statement timeout on the write path; zero means
	// DefaultWriteTimeout. There is no "no timeout".
	WriteTimeout time.Duration
	// MaxWait caps TransitionRequest.Wait; zero means MaxWait (5 s). Tests
	// set a short cap so they can test it without waiting 5 s.
	MaxWait time.Duration
	// Now is the clock guards read `today` from (as a UTC date); nil means
	// time.Now. Tests set a fixed clock.
	Now func() time.Time
	// ClockSkew is for tests only: it is added to the time every write is
	// stamped with (the event's created_at, cause.at), as if this service's
	// clock ran that far from the worker's. Negative: behind. No flag,
	// environment variable or config file sets it, and none may: a test
	// (TestClockSkew_NoProductionCodeSetsIt) reads the module's source and
	// fails if anything but a test names it.
	ClockSkew time.Duration
	// Clock is for tests only (stories in simulated time, internal/story):
	// when set, every write is stamped with its time instead of the
	// database's clock (the event's created_at, cause.at), and `today`
	// follows it when Now is nil. No flag, environment variable or config
	// file sets it, and none may: TestClock_NoProductionCodeSetsIt reads
	// the module's source.
	Clock func() time.Time
}

// New returns a Service that uses the given connection pool, with the Type
// cache on.
func New(pool *pgxpool.Pool) *Service {
	return NewWithOptions(pool, Options{CacheTypes: true})
}

// NewWithOptions returns a Service with the given options.
func NewWithOptions(pool *pgxpool.Pool, opts Options) *Service {
	k := &Service{pool: pool, writeTimeout: opts.WriteTimeout, maxWait: opts.MaxWait, now: opts.Now,
		clockSkew: opts.ClockSkew, clock: opts.Clock}
	if k.now == nil {
		k.now = time.Now
		if opts.Clock != nil {
			k.now = opts.Clock
		}
	}
	if k.writeTimeout <= 0 {
		k.writeTimeout = DefaultWriteTimeout
	}
	if k.maxWait <= 0 {
		k.maxWait = MaxWait
	}
	if opts.CacheTypes {
		k.types = &typedef.Cache{}
	}
	return k
}

// Create writes a new Item, its first event and, if its Type has listeners,
// an outbox row, in one transaction. The same idempotency key returns the stored result.
func (k *Service) Create(ctx context.Context, req CreateRequest) (WriteResult, error) {
	if req.IdempotencyKey == "" || req.Principal.Actor == "" || req.TypeID == "" {
		// %w wraps ErrInvalid, so callers can still match it with errors.Is,
		// like an exception with a cause.
		return WriteResult{}, fmt.Errorf("%w: idempotency key, actor and type are required", ErrInvalid)
	}
	if err := checkPublic(req.Principal, req.Attribution); err != nil {
		return WriteResult{}, err
	}
	if err := checkAttribution(req.Attribution); err != nil {
		return WriteResult{}, err
	}
	attr, err := sessionAttribution(req.Principal, req.Attribution)
	if err != nil {
		return WriteResult{}, err
	}
	var readers []string
	if req.Narrow != nil {
		var err error
		if readers, err = checkReaders(req.Narrow.Readers, req.Principal); err != nil {
			return WriteResult{}, err
		}
	}
	hash, err := requestHashes("create", req)
	if err != nil {
		return WriteResult{}, err
	}

	// A Type version never changes once registered, so it can be read
	// outside the write transaction.
	ty, err := k.loadType(ctx, k.pool, req.TypeID, req.TypeVersion)
	if err != nil {
		return WriteResult{}, err
	}
	// Only MirrorItem creates a mirrored Item.
	if ty.Mirrored() {
		return WriteResult{}, errMirrored
	}
	// A keyed container is given its key; nothing else is (item keys).
	key, err := checkCreateKey(ty, req.Key)
	if err != nil {
		return WriteResult{}, err
	}
	// The Type chooses the initial state; a request may name it but not another.
	if req.State != "" && req.State != ty.InitialState {
		return WriteResult{}, rejected(CodeNotInitialState, "type %s v%d starts in state %q, not %q",
			ty.ID, ty.Version, ty.InitialState, req.State)
	}
	// Customers (Jira part 2, step 4a): a person may open an Item for a
	// customer (requester), checked first: its refusal is the same
	// whatever else the request holds. A customer creates only what a
	// container admits.
	if err := k.checkRequester(ctx, req, ty); err != nil {
		return WriteResult{}, err
	}
	// A service creates only the Types that name it (Ask a person, step 4).
	if err := checkServiceCreate(req, ty); err != nil {
		return WriteResult{}, err
	}
	if err := ty.CheckFields(req.Fields, false); err != nil {
		return WriteResult{}, fieldsInvalid(err)
	}
	if err := k.checkCustomerCreate(ctx, req, ty); err != nil {
		return WriteResult{}, err
	}
	// Who the Item is for: the requester, when a person names one, is
	// stored as created_on_behalf_of and on the event, so the customer is
	// its requester (policy.IsRequester).
	owner := req.Principal
	if req.Requester != "" {
		owner.OnBehalfOf = req.Requester
	}
	// Create is the public door only: a kernel-written field is refused at
	// once; who may write the others is asked in the transaction, after
	// what is not found, the start block and the create power.
	writer, err := publicWriter(ctx, k.pool, ty, req.Principal, req.Fields)
	if err != nil {
		return WriteResult{}, err
	}
	if err := checkKernelFields(ty, req.Fields); err != nil {
		return WriteResult{}, err
	}
	// Date-time values are stored in one form, whatever offset they came in.
	fields := ty.NormalizeFields(req.Fields)
	// Multi-value fields: a list is its set; a set operation is malformed
	// here; a set over its max is refused.
	if fields, _, err = applySets(ty, nil, fields, true); err != nil {
		return WriteResult{}, err
	}
	if fields == nil {
		fields = map[string]any{}
	}

	res, err := k.write(ctx, req.Principal, req.IdempotencyKey, hash, func(tx pgx.Tx) (WriteResult, error) {
		id, err := uuid.NewV7()
		if err != nil {
			return WriteResult{}, fmt.Errorf("new item id: %w", err)
		}
		// The Item starts in its container's node (made now if this is the
		// container's first child), or the root scope. A container the
		// principal cannot see does not exist for them.
		// The scope the new Item lands under, before childScope may give the
		// container a node: the target of the agent write rule.
		ns := nsOf(req.Principal)
		// A field unique among siblings (Jira 2.4b): the container first,
		// FOR NO KEY UPDATE, so that two creates in it are judged in turn.
		if req.ContainerID != nil && len(ty.UniqueFields()) > 0 {
			if _, err := lockContainer(ctx, tx, ns, *req.ContainerID, true); err != nil {
				return WriteResult{}, err
			}
		}
		// Item keys: the containers above this one, up to the nearest
		// keyed one, held against a move before the container is locked.
		chain, err := walkKeys(ctx, tx, ns, req.ContainerID)
		if err != nil {
			return WriteResult{}, err
		}
		target, err := landingScope(ctx, tx, ns, req.ContainerID)
		if err != nil {
			return WriteResult{}, err
		}
		scopeID, err := childScope(ctx, tx, ns, req.ContainerID)
		if err != nil {
			return WriteResult{}, err
		}
		if err := chain.check(ctx, tx); err != nil {
			return WriteResult{}, err
		}
		// What is not found comes first, before any other refusal: the
		// container visible to the caller, a customer's container checked
		// again now that it is locked (childScope: moved out of what admits
		// them since the check before this transaction, it is hidden), and
		// an agent session's scopes (at the top level only if it covers the
		// whole namespace).
		if err := checkVisible(ctx, tx, req.Principal, scopeID); err != nil {
			return WriteResult{}, err
		}
		// A customer, and a service, create only in a container they see
		// by their own rule, not the scope's alone.
		if req.ContainerID != nil && (policy.CustomerOf(req.Principal) != "" || policy.ServiceOf(req.Principal) != "") {
			if err := k.checkSeesInTx(ctx, tx, req.Principal, *req.ContainerID); err != nil {
				return WriteResult{}, err
			}
		}
		// And anyone only in one whose readers admit them (private asks).
		containerPrivate := false
		if req.ContainerID != nil {
			if containerPrivate, err = k.readsContainer(ctx, tx, req.Principal, *req.ContainerID); err != nil {
				return WriteResult{}, err
			}
		}
		if err := checkInSession(ctx, tx, req.Principal, req.ContainerID); err != nil {
			return WriteResult{}, err
		}
		// Then the start block of the latest version: in, then allowed.
		if err := k.checkStart(ctx, tx, req, ns, containerPrivate); err != nil {
			return WriteResult{}, err
		}
		// Who may narrow it (Jira 2.4b): the Type's to say, by its latest
		// version whatever version the caller names (step 2b).
		if req.Narrow != nil {
			if err := k.checkPlacement(ctx, tx, req.Principal, req.TypeID); err != nil {
				return WriteResult{}, err
			}
		}
		// An agent session creates only with the create power: another
		// write power is not enough. Before the agent write rule, which an
		// approval would not get past.
		// A session the user's own credential started creates only where
		// the Type says exchanged: [create] (Ask a person, step 3).
		if err := checkWritePowerAllowing(ctx, tx, req.Principal, ty.Exchanges(typedef.ExchangedCreate)); err != nil {
			return WriteResult{}, err
		}
		if err := checkCreatePower(ctx, tx, req.Principal); err != nil {
			return WriteResult{}, err
		}
		// Who may write each field it sets: people, agents, roles (a field
		// that lists none is closed to agents). Before the agent write rule:
		// a write refused needs no approval.
		if err := checkWriter(ty, req.Fields, *writer); err != nil {
			return WriteResult{}, err
		}
		if err := checkAgentWrite(ctx, tx, req.Principal, target, req.ContainerID); err != nil {
			return WriteResult{}, err
		}

		if err := checkUnique(ctx, tx, ty, uuid.Nil, req.ContainerID, ty.InitialState, fields); err != nil {
			return WriteResult{}, err
		}
		// Last: the new Item keeps the Type's invariants.
		if err := checkInvariants(ty, fields); err != nil {
			return WriteResult{}, err
		}

		// The Item and its first event carry one time.
		at, err := stampWrite(ctx, tx)
		if err != nil {
			return WriteResult{}, err
		}
		// The payload records which fields were set, never their values:
		// values may hold personal data, and events are permanent.
		payload := map[string]any{
			"type_id":      ty.ID,
			"type_version": ty.Version,
			"state":        ty.InitialState,
			"field_ids":    sortedKeys(fields),
		}
		if req.ContainerID != nil {
			payload["container_id"] = req.ContainerID
		}
		if req.Narrow != nil {
			payload["readers"] = readers // opaque IDs, sorted
		}
		bump, err := decideContent(ty, "create", payload)
		if err != nil {
			return WriteResult{}, err
		}
		// A create that would hide the Item from its maker is refused, as a
		// narrowing that does is (private asks): the readers its Type
		// version declares must admit the one creating it.
		if err := k.checkStillReads(ctx, tx, req.Principal, lockedItem{TypeID: ty.ID, TypeVersion: ty.Version,
			CreatedBy: owner.Actor, CreatedOnBehalfOf: owner.OnBehalfOf}, fields); err != nil {
			return WriteResult{}, err
		}
		// A row inserted in this transaction is locked until commit, so no
		// separate SELECT ... FOR UPDATE is needed for create.
		const itemSeq = 1
		_, err = tx.Exec(ctx,
			`insert into items (id, namespace_id, type_id, type_version, container_id, scope_id, state, fields, item_seq,
			                    content_seq, created_at, created_by, created_on_behalf_of, state_entered_at)
			 values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $13, $12, $10, nullif($11, ''), $12)`,
			id, ns, ty.ID, ty.Version, req.ContainerID, scopeID, ty.InitialState, fields, itemSeq,
			owner.Actor, owner.OnBehalfOf, at, bump.n)
		if err != nil {
			return WriteResult{}, fmt.Errorf("insert item: %w", err)
		}
		// Its key, or its number (item keys): names, never in the event.
		if err := giveKeys(ctx, tx, ns, ty, id, key, chain, itemSeq); err != nil {
			return WriteResult{}, err
		}
		// A narrowed Item gets a node of its own. The node names the Item, so
		// the Item row has to exist first.
		if req.Narrow != nil {
			node, err := insertNode(ctx, tx, scopeID, id, true, readers)
			if err != nil {
				return WriteResult{}, err
			}
			if _, err := tx.Exec(ctx, `update items set scope_id = $2 where id = $1`, id, node); err != nil {
				return WriteResult{}, fmt.Errorf("move item into its node: %w", err)
			}
		}

		// The requester must see the Item as written: its scope (a narrow
		// on create, a narrowed container) and the customer rule.
		if req.Requester != "" {
			customer := item.Principal{Actor: req.Requester, Namespace: req.Principal.Namespace}
			if ok, err := k.seesInTx(ctx, tx, customer, id); err != nil {
				return WriteResult{}, err
			} else if !ok {
				return WriteResult{}, requesterRefused
			}
		}
		res, err := appendEvent(ctx, tx, ty, id, itemSeq, owner, attr, bump, payload, fields)
		if err != nil {
			return WriteResult{}, err
		}
		// A container whose Type reacts to this creation is told of it.
		return res, k.tellContainer(ctx, tx, ty, req.ContainerID, id, itemSeq)
	})
	return forCaller(req.Principal, res), err
}

// requestHash fingerprints a request, its agent session left out (see
// withoutSession). encoding/json writes map keys in sorted order, so equal
// requests always produce the same bytes.
func requestHash(op string, req any) (string, error) {
	return rawHash(op, withoutSession(req))
}

// rawHash fingerprints a request as it is, session included: the hash
// before the session left it (legacyHash).
func rawHash(op string, req any) (string, error) {
	b, err := json.Marshal(struct {
		Op      string `json:"op"`
		Request any    `json:"request"`
	}{op, req})
	if err != nil {
		return "", fmt.Errorf("%w: request cannot be encoded: %v", ErrInvalid, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// Get returns the Item as the principal may see it. An Item they may not see
// is ErrNotFound, exactly like one that does not exist.
func (k *Service) Get(ctx context.Context, p item.Principal, id uuid.UUID) (item.Item, error) {
	// The caller as a reader, first: its roles are read once, and every
	// statement of the request uses them (private asks).
	reader, err := k.asReader(ctx, p)
	if err != nil {
		return item.Item{}, err
	}
	it, ty, read, err := k.load(ctx, reader, id)
	if err != nil {
		return item.Item{}, err
	}
	// Its incidents not yet closed (incidents); Project drops them for a
	// customer.
	if it.Incidents, err = incidentsOf(ctx, k.pool, id); err != nil {
		return item.Item{}, err
	}
	// The scope was found readable; Project is still the one door out.
	it, ok := policy.Project(reader, []uuid.UUID{*it.ScopeID}, it, ty)
	if !ok {
		return item.Item{}, ErrNotFound
	}
	// An agent's read is recorded for the write rule: the narrowing
	// scopes (the Item's own, and those of the Items a rollup counted),
	// and the Item itself when its Type declares readers.
	if err := recordReads(ctx, k.pool, reader, read, privateRead(it, ty)); err != nil {
		return item.Item{}, err
	}
	return it, nil
}

// load reads an Item for Get and ListEvents, for a principal asReader has
// prepared: the Item if p may see it, with its rollups and links, its Type
// and the scopes the read touched. It is not yet projected and records no
// read: the caller passes it through policy.Project, then records.
func (k *Service) load(ctx context.Context, p item.Principal, id uuid.UUID) (item.Item, *typedef.Type, []*uuid.UUID, error) {
	it, policyScope, err := k.visibleItem(ctx, p, id)
	if err != nil {
		return item.Item{}, nil, nil, err
	}
	// The values the Type computes on read (rollups) are part of the Item
	// that goes through Project. They count only what the principal sees.
	ty, err := k.loadType(ctx, k.pool, it.TypeID, it.TypeVersion)
	if err != nil {
		return item.Item{}, nil, nil, err
	}
	rollups, counted, err := k.rollups(ctx, p, ty, id)
	if err != nil {
		return item.Item{}, nil, nil, err
	}
	it.Rollups = rollups
	// Links both ways, each end passed through visibility. They name other
	// Items by ID only, so they record no read. They are part of the Item
	// that goes through Project, which chooses what a customer sees of them.
	if it.Links, it.LinksTruncated, err = k.itemLinks(ctx, p, ty, id); err != nil {
		return item.Item{}, nil, nil, err
	}
	return it, ty, append([]*uuid.UUID{policyScope}, counted...), nil
}

// visibleItem reads an Item if the principal may see it: in the principal's
// namespace, visible to them, and inside an agent session's scopes; else
// ErrNotFound. It records no read, so it can also tell whether a name may be
// shown (history) without counting as reading that Item. It returns the
// Item, not yet projected, and its policy scope (nil when open).
func (k *Service) visibleItem(ctx context.Context, p item.Principal, id uuid.UUID) (item.Item, *uuid.UUID, error) {
	if err := checkPublicPrincipal(p); err != nil {
		return item.Item{}, nil, err
	}
	c, err := loadCaps(ctx, k.pool, p)
	if err != nil {
		return item.Item{}, nil, err
	}
	// One statement reads the Item and decides visibility from its scope,
	// so the two always agree. Nothing is cached: a change of readers takes
	// effect on the very next read.
	// A customer's read is also held to the customer rule (seeCondition).
	args, err := k.seeArgs(ctx, p)
	if err != nil {
		return item.Item{}, nil, err
	}
	args["id"], args["ns"] = id, nsOf(p)
	it := item.Item{ID: id}
	var (
		visible     bool
		mirrorExt   *string // a mirrored Item's external ID; null otherwise
		mirrorSeq   *int64
		policyScope *uuid.UUID
		hold        struct { // the latest hold; all null when there is none
			id                             *uuid.UUID
			hook, from, to, status, reason *string
		}
	)
	err = k.pool.QueryRow(ctx,
		`select i.type_id, i.type_version, i.container_id, i.scope_id, i.state, i.fields, i.item_seq, i.content_seq,
		        i.created_at, i.created_by, coalesce(i.created_on_behalf_of, ''), i.state_entered_at,
		        `+stateActorColumns("i")+`, `+keyColumn("i")+`, i.mirror_external_id, i.mirror_source_seq,
		        s.policy_scope_id, `+seeCondition("i")+`,
		        h.id, h.hook, h.from_state, h.to_state, h.status, coalesce(h.reason, '')
		 from items i join scopes s on s.id = i.scope_id
		 left join lateral (
		     select id, hook, from_state, to_state, status, reason from item_holds
		     where item_id = i.id order by requested_seq desc limit 1
		 ) h on true
		 where i.id = @id and i.namespace_id = @ns`, args,
	).Scan(&it.TypeID, &it.TypeVersion, &it.ContainerID, &it.ScopeID, &it.State, &it.Fields, &it.ItemSeq, &it.ContentSeq,
		&it.CreatedAt, &it.CreatedBy, &it.CreatedOnBehalfOf, &it.StateEnteredAt,
		&it.StateActor, &it.StateActorOnBehalfOf, &it.Key, &mirrorExt, &mirrorSeq,
		&policyScope, &visible, &hold.id, &hold.hook, &hold.from, &hold.to, &hold.status, &hold.reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return item.Item{}, nil, ErrNotFound
	}
	if err != nil {
		return item.Item{}, nil, fmt.Errorf("read item: %w", err)
	}
	if !visible {
		return item.Item{}, nil, ErrNotFound
	}
	it.Mirror = mirrorOf(it.CreatedBy, mirrorExt, mirrorSeq)
	// Outside an agent session's scopes the Item does not exist for it.
	if c != nil {
		in, err := inScopes(ctx, k.pool, c.scopes, &id)
		if err != nil {
			return item.Item{}, nil, err
		}
		if !in {
			return item.Item{}, nil, ErrNotFound
		}
	}
	if hold.id != nil {
		it.Hold = &item.Hold{ID: *hold.id, Hook: *hold.hook, From: *hold.from, To: *hold.to,
			Status: *hold.status, Reason: *hold.reason}
	}
	return it, policyScope, nil
}

// EnrichRerun is an enrich hook owed again for a change of its input: the
// change is its cause, and its key is lifecycle.HookKey of the change.
type EnrichRerun struct {
	Hook          string
	CauseSeq      int64 // the update that changed the input
	CorrelationID string
	Hop           int // of that update
}

// StateEntry says which state an Item is in and which event put it there.
// It is what a workflow needs to pick up an Item mid-history. It holds state
// names and opaque IDs only: no field values, so there is nothing for
// policy.Project to redact.
type StateEntry struct {
	TypeID      string
	TypeVersion int
	State       string
	ItemSeq     int64 // the Item's current item_seq

	EnteredSeq    int64     // the event that entered State
	EnteredAt     time.Time // when that event was written
	CorrelationID string    // of that event; empty if not set
	Hop           int       // of that event

	// HooksRun are the hooks that already wrote for this entry: events whose
	// cause is the entering event. OpenHold is the Item's open hold, if any.
	HooksRun []string
	OpenHold *HoldEntry
	// PendingEnrich are the enrich hooks owed for the current entry that
	// have not written yet, judged by the version the Item was on when it
	// entered the state (track 1, item 6, step 3a). The loader runs these,
	// not the current version's enrich hooks of the state.
	PendingEnrich []string
	// EnrichReruns are the enrich hooks owed again for the current entry
	// because a person, an agent, a service or a customer changed one of
	// their inputs since ("an enrich hook follows its input"): per hook,
	// the latest such change not yet settled, in the Type's order.
	EnrichReruns []EnrichRerun
	// PendingActions are the action hooks not yet completed, for any entry
	// of their state, not just the current one: an action is never dropped
	// because the Item moved on (or the worker died).
	PendingActions []PendingAction
	// PendingUndos are the undos not yet done, for any hold of the Item
	// (Step 2, part 2): a workflow run that starts after a crash resumes them.
	PendingUndos []PendingUndo
	// PendingReactions are the move and create reactions not yet finished
	// (Jira part 2, step 2): every trigger of one (an entry into its state,
	// an Item created inside) with no outcome recorded on this Item yet.
	PendingReactions []PendingReaction
	// EnteredHold is the hold whose allowed resolution entered State, if
	// the entry was a held transition: an undo on leaving State reverses
	// that hold's reservation, never an earlier one's.
	EnteredHold uuid.UUID
	// ActingRuns are, per acting timer of State, how many of its runs for
	// this entry have completed (hook_ran or hook_failed) (Step 2, part 3):
	// a run after a crash goes on from there.
	ActingRuns map[string]int
	// PendingRetries are the retries asked for and not yet ended
	// (incidents): per incident whose status is retrying, the action hook
	// to run again, for its cause, under its own key. A run started by the
	// retry loads it as applied, so the loader reports it.
	PendingRetries []PendingRetry
}

// HoldEntry is an open hold, as the workflow needs it: opaque IDs, state
// names and the request's attribution.
type HoldEntry struct {
	ID            uuid.UUID
	Hook          string
	From, To      string
	RequestedSeq  int64
	CorrelationID string
	Hop           int
}

// StateEntry reads an Item's state and the event that entered it, in one
// statement, so the two always agree.
func (k *Service) StateEntry(ctx context.Context, id uuid.UUID) (StateEntry, error) {
	var se StateEntry
	// Only create and transition events, and a mirrored event that changed
	// the state, enter a state (lifecycle.EntrySQL).
	err := k.pool.QueryRow(ctx,
		`select i.type_id, i.type_version, i.state, i.item_seq,
		        e.item_seq, e.created_at, coalesce(e.correlation_id, ''), e.hop
		 from items i
		 join lateral (
		     select item_seq, created_at, correlation_id, hop
		     from item_events
		     where item_id = i.id and `+lifecycle.EntrySQL("item_events")+`
		     order by item_seq desc
		     limit 1
		 ) e on true
		 where i.id = $1`, id, // the workflow's read: by ID, in any namespace
	).Scan(&se.TypeID, &se.TypeVersion, &se.State, &se.ItemSeq,
		&se.EnteredSeq, &se.EnteredAt, &se.CorrelationID, &se.Hop)
	if errors.Is(err, pgx.ErrNoRows) {
		return StateEntry{}, ErrNotFound
	}
	if err != nil {
		return StateEntry{}, fmt.Errorf("read state entry: %w", err)
	}

	// A hook's write names the hook as actor, hook:<type>:<hook-id>.
	rows, err := k.pool.Query(ctx,
		`select distinct split_part(actor, ':', 3) from item_events
		 where item_id = $1 and causation_id = $2 and actor like 'hook:%'
		 order by 1`, id, fmt.Sprintf("%s:%d", id, se.EnteredSeq))
	if err != nil {
		return StateEntry{}, fmt.Errorf("read hooks run: %w", err)
	}
	// CollectRows reads every row with the given function, then closes them.
	se.HooksRun, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return StateEntry{}, fmt.Errorf("read hooks run: %w", err)
	}

	h := HoldEntry{}
	err = k.pool.QueryRow(ctx,
		`select h.id, h.hook, h.from_state, h.to_state, h.requested_seq, coalesce(e.correlation_id, ''), e.hop
		 from item_holds h join item_events e on e.item_id = h.item_id and e.item_seq = h.requested_seq
		 where h.item_id = $1 and h.status = 'open'`, id,
	).Scan(&h.ID, &h.Hook, &h.From, &h.To, &h.RequestedSeq, &h.CorrelationID, &h.Hop)
	switch {
	case err == nil:
		se.OpenHold = &h
	case !errors.Is(err, pgx.ErrNoRows):
		return StateEntry{}, fmt.Errorf("read open hold: %w", err)
	}

	ty, err := k.loadType(ctx, k.pool, se.TypeID, se.TypeVersion)
	if err != nil {
		return StateEntry{}, err
	}
	if se.PendingEnrich, err = k.owedEnrich(ctx, k.pool, id, ty, se.State, se.EnteredSeq, se.HooksRun); err != nil {
		return StateEntry{}, err
	}
	if se.EnrichReruns, err = k.owedReruns(ctx, k.pool, id, ty, se.State, se.EnteredSeq); err != nil {
		return StateEntry{}, err
	}
	if se.PendingActions, err = k.pendingActions(ctx, k.pool, id, ty); err != nil {
		return StateEntry{}, err
	}
	if se.PendingRetries, err = pendingRetries(ctx, k.pool, id); err != nil {
		return StateEntry{}, err
	}
	// The hold whose allowed resolution entered the state, if any: an
	// escape names its hold as canceled_hold_id, never hold_id.
	var entered *string
	if err := k.pool.QueryRow(ctx,
		`select payload ->> 'hold_id' from item_events where item_id = $1 and item_seq = $2 and op = 'transition'`,
		id, se.EnteredSeq).Scan(&entered); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return StateEntry{}, fmt.Errorf("read the entering hold: %w", err)
	}
	if entered != nil {
		if se.EnteredHold, err = uuid.Parse(*entered); err != nil {
			return StateEntry{}, fmt.Errorf("read the entering hold: %w", err)
		}
	}
	if se.PendingUndos, err = k.pendingUndos(ctx, k.pool, id, ty); err != nil {
		return StateEntry{}, err
	}
	if se.ActingRuns, err = k.actingRuns(ctx, id, se.EnteredSeq); err != nil {
		return StateEntry{}, err
	}
	if se.PendingReactions, err = k.pendingReactions(ctx, k.pool, id, ty); err != nil {
		return StateEntry{}, err
	}
	return se, nil
}

// actingRuns counts, per acting timer, the runs completed for one entry:
// hook_ran or hook_failed naming the timer, caused by the entering event.
func (k *Service) actingRuns(ctx context.Context, id uuid.UUID, entered int64) (map[string]int, error) {
	rows, err := k.pool.Query(ctx,
		`select payload ->> 'timer', count(distinct payload ->> 'run') from item_events
		 where item_id = $1 and causation_id = $2 and op in ($3, $4) and payload ? 'timer'
		 group by 1`, id, fmt.Sprintf("%s:%d", id, entered), lifecycle.OpHookRan, lifecycle.OpHookFailed)
	if err != nil {
		return nil, fmt.Errorf("read acting runs: %w", err)
	}
	type count struct {
		timer string
		n     int
	}
	counts, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (count, error) {
		var c count
		return c, r.Scan(&c.timer, &c.n)
	})
	if err != nil {
		return nil, fmt.Errorf("read acting runs: %w", err)
	}
	out := map[string]int{}
	for _, c := range counts {
		out[c.timer] = c.n
	}
	return out, nil
}

// Type returns a registered Type version.
func (k *Service) Type(ctx context.Context, id string, version int) (*typedef.Type, error) {
	return k.loadType(ctx, k.pool, id, version)
}
