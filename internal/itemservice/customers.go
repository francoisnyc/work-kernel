package itemservice

// Customers (Jira part 2, step 4a). The rule itself is package policy's
// (CustomerCondition, CustomerRelation, Project); this file applies it on
// the item service's paths: the named arguments every visibility check
// takes, an Item-level check for writes, and the fixed permissions.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// customerPowers are the powers of a session acting for a customer: read,
// create, comment and moves (transition:* or transition:<state>). Nothing
// that edits, moves an Item or reaches out.
func customerPower(p string) bool {
	switch p {
	case item.PowerRead, item.PowerCreate, item.PowerComment, item.PowerTransitionAll:
		return true
	}
	return len(p) > len(item.PowerTransitionPrefix) && p[:len(item.PowerTransitionPrefix)] == item.PowerTransitionPrefix
}

// seeCondition is "may the principal read the Item row alias m (with its
// scope row s)": the scope test, the customer rule, the service rule and
// the readers the Item's Type version declares (private asks).
func seeCondition(m string) string {
	return policy.VisibleCondition + " and " + policy.CustomerCondition(m) + " and " + policy.ServiceCondition(m) +
		" and " + policy.ReadersCondition(m)
}

// seeArgs returns the named arguments seeCondition and the customer
// relation read. Only a customer's reads need the customer rules, read
// from the registered Types (cached).
func (k *Service) seeArgs(ctx context.Context, p item.Principal) (pgx.NamedArgs, error) {
	return k.seeArgsIn(ctx, k.pool, p)
}

// seeArgsIn is seeArgs read through q: a write passes its transaction, so
// that the check takes no second connection from the pool (a burst of
// writes would otherwise wait on one another for good).
//
// What a Type's readers need costs a read as little as it can: the rules
// are kept (readerRules), and a principal that asReader prepared for this
// request carries its roles, so neither is read again.
func (k *Service) seeArgsIn(ctx context.Context, q policy.Querier, p item.Principal) (pgx.NamedArgs, error) {
	args := policy.VisibleArgs(p)
	var rules policy.CustomerRules
	if policy.CustomerOf(p) != "" {
		types, err := k.listTypes(ctx, q)
		if err != nil {
			return nil, err
		}
		rules = policy.RulesOf(types)
	}
	policy.CustomerArgs(p, rules, args)
	policy.ServiceArgs(p, args)
	// asReader held the kept rules to the database for this request
	// already; anyone else asks now.
	readers, err := k.readerRules(ctx, q, p.Roles == nil)
	if err != nil {
		return nil, err
	}
	roles, err := k.rolesFor(ctx, q, p, readers.byRole)
	if err != nil {
		return nil, err
	}
	policy.ReadersArgs(p, roles, readers.rules, args)
	return args, nil
}

// keptReaders is what the registered Types say about readers, kept in
// memory: the rule rows for the SQL, and whether any entry names a role
// (only then are a caller's roles worth reading).
type keptReaders struct {
	rules  policy.ReaderRules
	byRole bool
}

// readerCache keeps keptReaders with the mark of the types table they
// were read at: how many versions it holds and the newest row's
// transaction. A version is only ever added, never edited or removed, so
// an equal mark means equal rules.
type readerCache struct {
	mu    sync.Mutex
	known bool
	mark  string
	kept  keptReaders
}

// readerRules returns the readers of every registered Type version. With
// fresh, the kept rules are first held to the database (one small query:
// the mark of the types table) and read again if a version was registered
// since, by this process or another: the answer is never stale. Without
// it they are returned as kept: for the later statements of a request
// that already asked.
func (k *Service) readerRules(ctx context.Context, q policy.Querier, fresh bool) (keptReaders, error) {
	c := &k.readers
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known && !fresh {
		return c.kept, nil
	}
	var mark string
	if err := q.QueryRow(ctx, `select count(*)::text || ':' || coalesce(max(xmin::text::bigint), 0)::text from types`).Scan(&mark); err != nil {
		return keptReaders{}, fmt.Errorf("read the mark of the types: %w", err)
	}
	if c.known && mark == c.mark {
		return c.kept, nil
	}
	rows, err := q.Query(ctx, `select id, version, definition -> 'readers' from types
	                           where jsonb_typeof(definition -> 'readers') = 'array' order by id, version`)
	if err != nil {
		return keptReaders{}, fmt.Errorf("read the readers of the types: %w", err)
	}
	private, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*typedef.Type, error) {
		t := &typedef.Type{}
		err := r.Scan(&t.ID, &t.Version, &t.Readers)
		return t, err
	})
	if err != nil {
		return keptReaders{}, fmt.Errorf("read the readers of the types: %w", err)
	}
	kept := keptReaders{rules: policy.ReaderRulesOf(private)}
	kept.byRole = slices.Contains(kept.rules.Kinds, typedef.ReaderKindRole)
	c.known, c.mark, c.kept = true, mark, kept
	return kept, nil
}

// isPerson reports whether p is a person acting as themselves: the only
// caller a role: entry of readers admits.
func isPerson(p item.Principal) bool {
	return item.IsKind(p.Actor, item.KindUser) && (p.OnBehalfOf == "" || p.OnBehalfOf == p.Actor)
}

// rolesFor are the roles a Type's readers may match for p. The roles a
// principal carries (asReader read them for this request) are used as
// they are. Otherwise they are read now, and only when they can matter:
// p is a person acting as themselves and needed is true (an entry names a
// role). None for anyone else.
func (k *Service) rolesFor(ctx context.Context, q policy.Querier, p item.Principal, needed bool) ([]string, error) {
	if p.Roles != nil {
		return *p.Roles, nil
	}
	if !needed || !isPerson(p) {
		return []string{}, nil
	}
	return policy.Roles(ctx, q, nsOf(p), p.Actor)
}

// checkReads is ErrNotFound unless the readers the Item's Type version
// declares admit p (always nil for a Type without readers). It is the Go
// form of the rule, on a row the write has locked.
func (k *Service) checkReads(ctx context.Context, q policy.Querier, p item.Principal, it lockedItem) error {
	ty, err := k.loadType(ctx, q, it.TypeID, it.TypeVersion)
	if err != nil {
		return err
	}
	if !ty.Private() {
		return nil
	}
	byRole := slices.ContainsFunc(ty.ReaderEntries(), func(e typedef.ReaderEntry) bool { return e.Kind == typedef.ReaderKindRole })
	p.Roles = nil // a write reads the roles itself, now
	roles, err := k.rolesFor(ctx, q, p, byRole)
	if err != nil {
		return err
	}
	if !policy.Reads(p, roles, item.Item{CreatedBy: it.CreatedBy, CreatedOnBehalfOf: it.CreatedOnBehalfOf, Fields: it.Fields}, ty) {
		return ErrNotFound
	}
	return nil
}

// checkStillReads is ErrInvalid when fields, the Item's fields after a
// write, would hide the Item from the public principal making it: the
// readers its Type version declares would no longer admit them. The
// kernel's own actors are not judged (they are not readers).
func (k *Service) checkStillReads(ctx context.Context, q policy.Querier, p item.Principal, it lockedItem, fields map[string]any) error {
	if item.IsKernelActor(p.Actor) {
		return nil
	}
	after := it
	after.Fields = fields
	if err := k.checkReads(ctx, q, p, after); errors.Is(err, ErrNotFound) {
		return &InvalidError{Path: "fields", Reason: "this would hide the Item from you"}
	} else if err != nil {
		return err
	}
	return nil
}

// readsContainer judges the Item a write lands in or names (a create's
// container, a move's destination) for p, by the readers its Type version
// declares: ErrNotFound when they do not admit p. It also reports whether
// the version declares readers at all, since nothing is created in or
// moved into such an Item. One read of the row; the scope test is the
// caller's.
func (k *Service) readsContainer(ctx context.Context, q policy.Querier, p item.Principal, id uuid.UUID) (private bool, err error) {
	var it lockedItem
	err = q.QueryRow(ctx, `select type_id, type_version, fields, created_by, coalesce(created_on_behalf_of, '')
	                       from items where id = $1`, id).Scan(&it.TypeID, &it.TypeVersion, &it.Fields, &it.CreatedBy, &it.CreatedOnBehalfOf)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("read the container: %w", err)
	}
	ty, err := k.loadType(ctx, q, it.TypeID, it.TypeVersion)
	if err != nil {
		return false, err
	}
	if !ty.Private() {
		return false, nil
	}
	if !item.IsKernelActor(p.Actor) {
		if err := k.checkReads(ctx, q, p, it); err != nil {
			return true, err
		}
	}
	return true, nil
}

// asReader prepares p for a read: it holds the kept reader rules to the
// database once for the request, and sets p.Roles from the server's own
// records, over whatever the caller's Principal held (read only when a
// Type's readers name a role and p is a person). policy.Project judges a
// Type's readers with them, and the request's statements (seeArgs) use
// them without reading again. Every read calls it first.
func (k *Service) asReader(ctx context.Context, p item.Principal) (item.Principal, error) {
	p.Roles = nil
	readers, err := k.readerRules(ctx, k.pool, true)
	if err != nil {
		return p, err
	}
	roles, err := k.rolesFor(ctx, k.pool, p, readers.byRole)
	if err != nil {
		return p, err
	}
	p.Roles = &roles
	return p, nil
}

// customerSees reports whether the customer rule admits the Item for p
// (always true for anyone who is not a customer). The scope test is
// separate: every path makes it already.
func (k *Service) customerSees(ctx context.Context, q policy.Querier, p item.Principal, id uuid.UUID) (bool, error) {
	if policy.CustomerOf(p) == "" {
		return true, nil
	}
	args, err := k.seeArgsIn(ctx, q, p)
	if err != nil {
		return false, err
	}
	args["id"] = id
	var ok bool
	err = q.QueryRow(ctx, `select `+policy.CustomerCondition("m")+` from items m where m.id = @id`, args).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check the customer rule: %w", err)
	}
	return ok, nil
}

// checkCustomerSees is ErrNotFound unless the customer rule admits the Item.
func (k *Service) checkCustomerSees(ctx context.Context, q policy.Querier, p item.Principal, id uuid.UUID) error {
	ok, err := k.customerSees(ctx, q, p, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// refuseCustomer is the fixed permissions' answer to a write a customer
// never makes (an update, a move, a policy change, a link): ErrForbidden
// on an Item they see, and ErrNotFound on one they do not, so the refusal
// never tells that a hidden Item exists. nil for anyone else.
func (k *Service) refuseCustomer(ctx context.Context, p item.Principal, id uuid.UUID) error {
	if policy.CustomerOf(p) == "" {
		return nil
	}
	if _, _, err := k.visibleItem(ctx, p, id); err != nil {
		return err
	}
	return fmt.Errorf("%w: a customer creates, comments and takes the requester's moves, nothing else", ErrForbidden)
}

// checkCustomerCreate holds a customer's create (or an agent's acting for
// one) to what the container admits: a container they see whose Type
// version owns or shares the Type, never the top level, never narrowed,
// and only the Type's customer fields set, never one only the kernel
// writes. nil for anyone else.
func (k *Service) checkCustomerCreate(ctx context.Context, req CreateRequest, ty *typedef.Type) error {
	p := req.Principal
	if policy.CustomerOf(p) == "" {
		return nil
	}
	forbidden := fmt.Errorf("%w: a customer creates only what a container admits", ErrForbidden)
	if req.ContainerID == nil {
		return forbidden
	}
	c, _, err := k.visibleItem(ctx, p, *req.ContainerID)
	if err != nil {
		return err
	}
	ct, err := k.loadType(ctx, k.pool, c.TypeID, c.TypeVersion)
	if err != nil {
		return err
	}
	if !slices.Contains(ct.Own, ty.ID) && !slices.Contains(ct.Shared, ty.ID) {
		return forbidden
	}
	if req.Narrow != nil {
		return fmt.Errorf("%w: a customer never narrows", ErrForbidden)
	}
	var hidden []string
	for _, id := range sortedKeys(req.Fields) {
		f, ok := ty.Field(id)
		if ok && (!ty.CustomerSees(id) || f.WritableBy == typedef.WritableByKernel) {
			hidden = append(hidden, id)
		}
	}
	if len(hidden) > 0 {
		return &FieldNotWritableError{Fields: hidden, Reason: "a customer sets only the Type's customer fields"}
	}
	return nil
}

// requesterRefused is the one refusal of a requester: it never says
// whether the customer exists, or why the container does not admit them.
var requesterRefused = &InvalidError{Path: "requester",
	Reason: "a requester is a customer the container admits, named by a person"}

// checkRequester checks CreateRequest.Requester: named by a user (not an
// agent, not a customer), a customer, in a container whose Type version
// owns the Type, which the customer can see (narrowing included).
func (k *Service) checkRequester(ctx context.Context, req CreateRequest, ty *typedef.Type) error {
	if req.Requester == "" {
		return nil
	}
	p := req.Principal
	if !item.IsKind(p.Actor, item.KindUser) || p.OnBehalfOf != "" || !item.IsKind(req.Requester, item.KindCustomer) ||
		req.ContainerID == nil {
		return requesterRefused
	}
	c, _, err := k.visibleItem(ctx, p, *req.ContainerID)
	if err != nil {
		return err // the caller cannot see the container: as for any create
	}
	ct, err := k.loadType(ctx, k.pool, c.TypeID, c.TypeVersion)
	if err != nil {
		return err
	}
	if !slices.Contains(ct.Own, ty.ID) {
		return requesterRefused
	}
	customer := item.Principal{Actor: req.Requester, Namespace: p.Namespace}
	if _, _, err := k.visibleItem(ctx, customer, *req.ContainerID); errors.Is(err, ErrNotFound) {
		return requesterRefused
	} else if err != nil {
		return err
	}
	return nil
}

// typesFor returns the registered Types as the principal may name their
// fields and links in a filter or an order: everything, or for a customer
// each version with only the fields and link names it lists for them. A
// field or link name a customer cannot see in any version is then refused
// exactly as one nobody declares. Where some versions list it and others
// do not, the rule holds per row (rowListing).
func (k *Service) typesFor(ctx context.Context, p item.Principal) ([]*typedef.Type, error) {
	all, err := k.ListTypes(ctx)
	if err != nil || policy.CustomerOf(p) == "" {
		return all, err
	}
	out := make([]*typedef.Type, 0, len(all))
	for _, t := range all {
		c := *t // a shallow copy: only its field list changes
		c.Fields = slices.DeleteFunc(slices.Clone(t.Fields), func(f typedef.Field) bool { return !t.CustomerSees(f.ID) })
		c.Links = slices.DeleteFunc(slices.Clone(t.Links), func(l typedef.LinkType) bool { return !t.CustomerSees(l.Name) })
		out = append(out, &c)
	}
	return out, nil
}

// forCaller is a write's answer as the caller gets it: a customer, or an
// agent acting for one, never sees commit_seq, a counter of everybody's
// writes (review of 2026-11-21). The idempotency record keeps the real
// value; a replay answers 0 to them too.
func forCaller(p item.Principal, res WriteResult) WriteResult {
	if policy.CustomerOf(p) != "" {
		res.CommitSeq = 0
	}
	return res
}

// checkSeesInTx is ErrNotFound unless p may see the Item now, read in the
// write's transaction after its lock: the scope test and the customer rule
// (seeCondition). It closes the gap between a check made before the
// transaction and the write (review of 2026-11-21).
func (k *Service) checkSeesInTx(ctx context.Context, tx pgx.Tx, p item.Principal, id uuid.UUID) error {
	ok, err := k.seesInTx(ctx, tx, p, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

func (k *Service) seesInTx(ctx context.Context, tx pgx.Tx, p item.Principal, id uuid.UUID) (bool, error) {
	args, err := k.seeArgsIn(ctx, tx, p)
	if err != nil {
		return false, err
	}
	args["id"] = id
	var ok bool
	err = tx.QueryRow(ctx, `select `+seeCondition("i")+` from items i join scopes s on s.id = i.scope_id where i.id = @id`, args).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check visibility: %w", err)
	}
	return ok, nil
}

// rowListing is the one rule for a customer's field filters, order_by and
// link conditions (review of 2026-11-21): a field or link name counts on a
// row only when that row's own Type version lists it for the customer. It
// returns a condition on the Items alias m, true only for such rows, with
// its arguments named after prefix; seen are the Type versions as the
// customer sees them (typesFor), so a version lists the name when it still
// declares it.
func rowListing(seen []*typedef.Type, name, prefix string, args pgx.NamedArgs) string {
	var types []string
	var versions []int32
	for _, t := range seen {
		_, field := t.Field(name)
		_, link := t.Link(name)
		if field || link {
			types, versions = append(types, t.ID), append(versions, int32(t.Version))
		}
	}
	if types == nil {
		types, versions = []string{}, []int32{}
	}
	args[prefix+"_t"], args[prefix+"_v"] = types, versions
	return fmt.Sprintf("(m.type_id, m.type_version) in (select * from unnest(@%s_t::text[], @%s_v::int[]))", prefix, prefix)
}
