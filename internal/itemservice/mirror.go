package itemservice

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// Items mirrored from a workflow, Phase B (docs/plans/mirror-from-a-workflow.md).

// MirrorRequest is a MirrorItem write: an upsert by external ID, with a
// full replace of the fields the mirror owns.
type MirrorRequest struct {
	IdempotencyKey string
	Principal      item.Principal
	// The Type version: a Type that declares mirror; the latest version
	// when the write creates the Item, the Item's own afterwards.
	TypeID      string
	TypeVersion int
	// ExternalID is the source's own ID, opaque, at most MaxExternalID
	// bytes. With the Type, the writer and the user it acts for, it names
	// the Item.
	ExternalID string
	// SourceSeq is the source's order, positive.
	SourceSeq int64
	// State is one of the Type's states.
	State string
	// Fields is the whole record, keyed by field ID: an owned field it
	// leaves out is cleared.
	Fields map[string]any
	// Only when the write creates the Item, ignored afterwards.
	ContainerID *uuid.UUID `json:",omitempty"`
	Narrow      *Narrow    `json:",omitempty"`
}

// errMirrored refuses every door but MirrorItem on a mirrored Item.
var errMirrored = fmt.Errorf("%w: a mirrored Item is written by its source only (MirrorItem)", ErrForbidden)

// MaxExternalID is the longest external ID accepted, in bytes.
const MaxExternalID = 200

// Mirror writes a mirrored Item's record (MirrorItem). One transaction like
// every write: the key claimed, the Item found or created under a lock on
// its mirror key, its row locked, then lifecycle.Mirror decides. A
// source_seq not greater than the last applied writes nothing but the key's
// answer: Outcome MirrorSuperseded, with the Item's latest item_seq and
// commit_seq. Only the Type's mirror.by may call it, acting for the
// Item's user in a session the user's own credential started.
func (k *Service) Mirror(ctx context.Context, req MirrorRequest) (WriteResult, error) {
	p := req.Principal
	switch {
	case req.IdempotencyKey == "":
		return WriteResult{}, &InvalidError{Path: "request_id", Reason: "a write takes a request ID"}
	case p.Actor == "" || req.TypeID == "":
		return WriteResult{}, fmt.Errorf("%w: actor and type are required", ErrInvalid)
	case req.ExternalID == "":
		return WriteResult{}, &InvalidError{Path: "external_id", Reason: "a mirror write names the source's ID"}
	case len(req.ExternalID) > MaxExternalID:
		return WriteResult{}, &InvalidError{Path: "external_id",
			Reason: fmt.Sprintf("an external ID is at most %d bytes", MaxExternalID)}
	case req.SourceSeq < 1:
		return WriteResult{}, &InvalidError{Path: "source_seq", Reason: "a source_seq is a positive number"}
	}
	ty, err := k.loadType(ctx, k.pool, req.TypeID, req.TypeVersion)
	if err != nil {
		return WriteResult{}, typeInvalid(err)
	}
	if !ty.Mirrored() {
		return WriteResult{}, &InvalidError{Path: "type", Reason: "the Type is not mirrored"}
	}
	// A service mirrors nothing in this step (Ask a person, step 4: Later),
	// though a Type's mirror.by may name one.
	if item.IsKind(p.Actor, item.KindService) {
		return WriteResult{}, fmt.Errorf("%w: a service does not mirror Items yet", ErrForbidden)
	}
	// Only the Type's writer: no person, no other agent, no customer, not
	// the kernel. An agent writer acts for a user (the Item's).
	if p.Actor != ty.Mirror.By || (item.IsKind(p.Actor, item.KindAgent) && !item.IsKind(p.OnBehalfOf, item.KindUser)) {
		return WriteResult{}, fmt.Errorf("%w: only the Type's mirror writes its Items", ErrForbidden)
	}
	if err := checkPublic(p, item.Attribution{}); err != nil {
		return WriteResult{}, err
	}
	attr, err := sessionAttribution(p, item.Attribution{})
	if err != nil {
		return WriteResult{}, err
	}
	var readers []string
	if req.Narrow != nil {
		if readers, err = checkReaders(req.Narrow.Readers, p); err != nil {
			return WriteResult{}, err
		}
	}
	if err := ty.CheckFields(req.Fields, false); err != nil {
		return WriteResult{}, fieldsInvalid(err)
	}
	fields := ty.NormalizeFields(req.Fields)
	if fields, _, err = applySets(ty, nil, fields, true); err != nil {
		return WriteResult{}, err
	}
	if fields == nil {
		fields = map[string]any{}
	}
	hash, err := requestHashes("mirror", req)
	if err != nil {
		return WriteResult{}, err
	}
	ns := nsOf(p)

	res, err := k.write(ctx, p, req.IdempotencyKey, hash, func(tx pgx.Tx) (WriteResult, error) {
		if err := checkMirrorWriter(ctx, tx, p); err != nil {
			return WriteResult{}, err
		}
		// Two first writes for one external ID: the second waits here
		// for the first to commit, then finds its Item.
		if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`,
			strings.Join([]string{"mirror", ns, ty.ID, p.Actor, p.OnBehalfOf, req.ExternalID}, "\x1f")); err != nil {
			return WriteResult{}, fmt.Errorf("lock the mirror key: %w", err)
		}
		var id uuid.UUID
		err := tx.QueryRow(ctx,
			`select id from items
			  where namespace_id = $1 and type_id = $2 and created_by = $3
			    and created_on_behalf_of is not distinct from nullif($4, '') and mirror_external_id = $5`,
			ns, ty.ID, p.Actor, p.OnBehalfOf, req.ExternalID).Scan(&id)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return k.mirrorCreate(ctx, tx, req, ty, fields, readers, attr)
		case err != nil:
			return WriteResult{}, fmt.Errorf("find the mirrored Item: %w", err)
		}
		return k.mirrorReplace(ctx, tx, req, id, fields, attr)
	})
	return forCaller(p, res), err
}

// mirrorOf is what a read shows of a mirrored Item: its writer (the
// Item's creator, the Type's mirror.by), the external ID and the last
// source_seq applied. nil for every other Item.
func mirrorOf(createdBy string, ext *string, seq *int64) *item.Mirror {
	if ext == nil {
		return nil
	}
	m := &item.Mirror{Writer: createdBy, ExternalID: *ext}
	if seq != nil {
		m.SourceSeq = *seq
	}
	return m
}

// typeInvalid names the type in a refusal of an unknown Type version.
func typeInvalid(err error) error {
	if errors.Is(err, ErrInvalid) {
		return &InvalidError{Path: "type", Reason: "no such Type version"}
	}
	return err
}

// checkMirrorWriter: an agent writer's session must be one the user's own
// credential started (the token exchange); a session the agent's own
// token started is refused, so nothing on the user's machine can write
// for another user.
func checkMirrorWriter(ctx context.Context, tx pgx.Tx, p item.Principal) error {
	if !item.IsKind(p.Actor, item.KindAgent) {
		return nil
	}
	c, err := loadCaps(ctx, tx, p)
	if err != nil {
		return err
	}
	if !c.exchanged {
		return fmt.Errorf("%w: a mirror is written in a session the user's own credential started", ErrForbidden)
	}
	if !item.Writes(c.powers) {
		return fmt.Errorf("%w: this agent session may only read", ErrForbidden)
	}
	return nil
}

// mirrorCreate is the first write for an external ID: a create, marked
// mirror, in the state the record sends.
func (k *Service) mirrorCreate(ctx context.Context, tx pgx.Tx, req MirrorRequest, ty *typedef.Type,
	fields map[string]any, readers []string, attr item.Attribution) (WriteResult, error) {
	p, ns := req.Principal, nsOf(req.Principal)
	d, err := lifecycle.Mirror(ty, lifecycle.MirrorInput{Creating: true, SourceSeq: req.SourceSeq, State: req.State,
		Sent: sortedKeys(fields)})
	if err != nil {
		return WriteResult{}, mirrorInvalid(err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return WriteResult{}, fmt.Errorf("new item id: %w", err)
	}
	// Item keys: the containers above, up to the nearest keyed one. A
	// mirrored Type is never keyed (refused at load).
	if ty.Keyed {
		return WriteResult{}, keyInvalid("a mirrored Type cannot be keyed")
	}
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
	// What is not found first; then where it may be created; then powers.
	if err := checkVisible(ctx, tx, p, scopeID); err != nil {
		return WriteResult{}, err
	}
	if err := checkInSession(ctx, tx, p, req.ContainerID); err != nil {
		return WriteResult{}, err
	}
	// Nothing is created inside an Item whose Type declares readers; one
	// they do not admit the mirror to does not exist for it.
	containerPrivate := false
	if req.ContainerID != nil {
		if containerPrivate, err = k.readsContainer(ctx, tx, p, *req.ContainerID); err != nil {
			return WriteResult{}, err
		}
	}
	if err := k.checkStart(ctx, tx, CreateRequest{Principal: p, TypeID: ty.ID, TypeVersion: ty.Version,
		ContainerID: req.ContainerID}, ns, containerPrivate); err != nil {
		return WriteResult{}, err
	}
	if req.Narrow != nil {
		if err := k.checkPlacement(ctx, tx, p, ty.ID); err != nil {
			return WriteResult{}, err
		}
	}
	if err := checkCreatePower(ctx, tx, p); err != nil {
		return WriteResult{}, err
	}
	if err := checkAgentWrite(ctx, tx, p, target, req.ContainerID); err != nil {
		return WriteResult{}, err
	}
	at, err := stampWrite(ctx, tx)
	if err != nil {
		return WriteResult{}, err
	}
	// The shape only: no value, and no external ID (it may be personal).
	payload := map[string]any{
		"type_id":      ty.ID,
		"type_version": ty.Version,
		"state":        d.State,
		"field_ids":    sortedKeys(fields),
		"mirror":       true,
		"source_seq":   req.SourceSeq,
	}
	if req.ContainerID != nil {
		payload["container_id"] = req.ContainerID
	}
	if req.Narrow != nil {
		payload["readers"] = readers
	}
	bump, err := decideContent(ty, "create", payload)
	if err != nil {
		return WriteResult{}, err
	}
	const itemSeq = 1
	_, err = tx.Exec(ctx,
		`insert into items (id, namespace_id, type_id, type_version, container_id, scope_id, state, fields, item_seq,
		                    content_seq, created_at, created_by, created_on_behalf_of, state_entered_at,
		                    mirror_external_id, mirror_source_seq)
		 values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $13, $12, $10, nullif($11, ''), $12, $14, $15)`,
		id, ns, ty.ID, ty.Version, req.ContainerID, scopeID, d.State, fields, itemSeq,
		p.Actor, p.OnBehalfOf, at, bump.n, req.ExternalID, req.SourceSeq)
	if err != nil {
		return WriteResult{}, fmt.Errorf("insert item: %w", err)
	}
	if err := giveKeys(ctx, tx, ns, ty, id, "", chain, itemSeq); err != nil {
		return WriteResult{}, err
	}
	if req.Narrow != nil {
		node, err := insertNode(ctx, tx, scopeID, id, true, readers)
		if err != nil {
			return WriteResult{}, err
		}
		if _, err := tx.Exec(ctx, `update items set scope_id = $2 where id = $1`, id, node); err != nil {
			return WriteResult{}, fmt.Errorf("move item into its node: %w", err)
		}
	}
	res, err := appendEvent(ctx, tx, ty, id, itemSeq, p, attr, bump, payload, fields)
	if err != nil {
		return WriteResult{}, err
	}
	if err := callTestHook(ctx, tx, "mirror_applied"); err != nil {
		return WriteResult{}, err
	}
	res.Outcome = lifecycle.MirrorApplied
	return res, k.tellContainer(ctx, tx, ty, req.ContainerID, id, itemSeq)
}

// mirrorReplace is every later write: the order first, then the record
// replaces the owned fields and the state is set as sent.
func (k *Service) mirrorReplace(ctx context.Context, tx pgx.Tx, req MirrorRequest, id uuid.UUID,
	fields map[string]any, attr item.Attribution) (WriteResult, error) {
	p, ns := req.Principal, nsOf(req.Principal)
	it, err := lockItem(ctx, tx, ns, id)
	if err != nil {
		return WriteResult{}, err
	}
	if err := checkVisible(ctx, tx, p, it.ScopeID); err != nil {
		return WriteResult{}, err
	}
	if err := checkInSession(ctx, tx, p, &id); err != nil {
		return WriteResult{}, err
	}
	// The Item keeps the version it was created with.
	if it.TypeVersion != req.TypeVersion {
		return WriteResult{}, &InvalidError{Path: "type", Reason: "the Item is on another version of its Type"}
	}
	ty, err := k.loadType(ctx, tx, it.TypeID, it.TypeVersion)
	if err != nil {
		return WriteResult{}, err
	}
	var last int64
	if err := tx.QueryRow(ctx, `select coalesce(mirror_source_seq, 0) from items where id = $1`, id).Scan(&last); err != nil {
		return WriteResult{}, fmt.Errorf("read the last source_seq: %w", err)
	}
	d, err := lifecycle.Mirror(ty, lifecycle.MirrorInput{Current: it.State, LastSourceSeq: last,
		Have: sortedKeys(it.Fields), SourceSeq: req.SourceSeq, State: req.State, Sent: sortedKeys(fields)})
	if err != nil {
		return WriteResult{}, mirrorInvalid(err)
	}
	if d.Outcome == lifecycle.MirrorSuperseded {
		// Nothing written: the answer is the Item as it stands.
		var commit int64
		if err := tx.QueryRow(ctx, `select commit_seq from item_events where item_id = $1 and item_seq = $2`,
			id, it.ItemSeq).Scan(&commit); err != nil {
			return WriteResult{}, fmt.Errorf("read the latest event: %w", err)
		}
		return WriteResult{ItemID: id, ItemSeq: it.ItemSeq, CommitSeq: commit, Outcome: lifecycle.MirrorSuperseded}, nil
	}
	if err := checkAgentWrite(ctx, tx, p, it.ScopeID, &id); err != nil {
		return WriteResult{}, err
	}
	at, err := stampWrite(ctx, tx)
	if err != nil {
		return WriteResult{}, err
	}
	// What the event set: the record's values, and the cleared fields as
	// null (history shows them cleared).
	values := maps.Clone(fields)
	// The row: the record, and the fields the mirror does not own as they
	// are (Phase M: people's).
	row := maps.Clone(fields)
	for f, v := range it.Fields {
		if !ty.Owned(f) {
			row[f] = v
		}
	}
	for _, f := range d.Clears {
		values[f] = nil
	}
	payload := map[string]any{"state": d.State, "field_ids": sortedKeys(fields), "source_seq": req.SourceSeq}
	if len(d.Clears) > 0 {
		payload["cleared_field_ids"] = d.Clears
	}
	if d.Entered {
		payload["from"], payload["to"] = d.From, d.State
	}
	bump, err := decideContent(ty, lifecycle.OpMirrored, payload)
	if err != nil {
		return WriteResult{}, err
	}
	itemSeq := it.ItemSeq + 1
	// One statement writes the row (never twice in one transaction): the
	// record, the state and, when the state changed, when it was entered.
	_, err = tx.Exec(ctx,
		`update items set fields = $2, state = $3, item_seq = $4, content_seq = content_seq + $5,
		                  mirror_source_seq = $6, updated_at = now(),
		                  state_entered_at = case when $7 then $8::timestamptz else state_entered_at end
		 where id = $1`,
		id, row, d.State, itemSeq, bump.n, req.SourceSeq, d.Entered, at)
	if err != nil {
		return WriteResult{}, fmt.Errorf("update item: %w", err)
	}
	res, err := appendEvent(ctx, tx, ty, id, itemSeq, p, attr, bump, payload, values)
	if err != nil {
		return WriteResult{}, err
	}
	if err := callTestHook(ctx, tx, "mirror_applied"); err != nil {
		return WriteResult{}, err
	}
	res.Outcome = lifecycle.MirrorApplied
	return res, nil
}

// checkOwned refuses a write, by any door but MirrorItem, that names a
// field the mirror owns (Phase M): each field has one owner.
func checkOwned(ty *typedef.Type, fields map[string]any) error {
	var owned []string
	for _, f := range sortedKeys(fields) {
		if ty.Owned(f) {
			owned = append(owned, f)
		}
	}
	if len(owned) == 0 {
		return nil
	}
	return &FieldNotWritableError{Fields: owned,
		Reason: "the mirror owns " + strings.Join(owned, ", ") + ": only MirrorItem writes it"}
}

// mirrorInvalid names the part of the request lifecycle.Mirror refused.
func mirrorInvalid(err error) error {
	var no *lifecycle.NotOwnedError
	if errors.As(err, &no) {
		return &InvalidError{Field: no.Field, Reason: "the mirror does not own this field: it is people's"}
	}
	switch {
	case errors.Is(err, lifecycle.ErrMirrorStateIsTheTypes):
		return &InvalidError{Path: "state", Reason: "the state is the Type's: the mirror moves it by its moves, and sends none"}
	case errors.Is(err, lifecycle.ErrMirrorState):
		return &InvalidError{Path: "state", Reason: "the Type declares no such state, or none was sent"}
	case errors.Is(err, lifecycle.ErrSourceSeq):
		return &InvalidError{Path: "source_seq", Reason: "a source_seq is a positive number"}
	case errors.Is(err, lifecycle.ErrNotMirrored):
		return &InvalidError{Path: "type", Reason: "the Type is not mirrored"}
	}
	return err
}
