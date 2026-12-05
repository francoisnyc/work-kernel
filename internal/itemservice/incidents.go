package itemservice

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// Incidents (docs/design.md, "Incidents for action hooks, as built"): an
// action hook that gave up (budget_exhausted, action_failed) opens an
// incident on the Item, in the transaction that records its hook_failed.
// A retry runs the hook again under its own key, reading its inputs again;
// a skip (ops only) closes it without running the hook, and the action
// counts as complete for its entry. While an incident is not closed the
// Item says so (Get) and refuses a migrate.

// CodeIncidentNotOpen: a retry or a skip of an incident that is not open
// (a retry is running, or it is closed).
const CodeIncidentNotOpen = string(lifecycle.IncidentNotOpen)

// RetryIncidentRequest asks for an incident's hook to run again.
type RetryIncidentRequest struct {
	IdempotencyKey string
	Principal      item.Principal
	ItemID         uuid.UUID
	IncidentID     uuid.UUID
	// ExpectedItemSeq and ExpectedContentSeq are the optional if-matches,
	// as on an update; zero means no check.
	ExpectedItemSeq    int64 `json:",omitempty"`
	ExpectedContentSeq int64 `json:",omitempty"`
}

// SkipIncidentRequest closes an incident without running its hook.
type SkipIncidentRequest struct {
	IdempotencyKey     string
	Principal          item.Principal
	ItemID             uuid.UUID
	IncidentID         uuid.UUID
	Reason             string // lifecycle.SkipDoneByHand or SkipNotNeeded
	ExpectedItemSeq    int64  `json:",omitempty"`
	ExpectedContentSeq int64  `json:",omitempty"`
}

// PendingRetry is a retry asked for and not yet ended: what the workflow
// needs to run the hook again, opaque IDs only.
type PendingRetry struct {
	Hook          string
	CauseSeq      int64 // the event the action is bound to
	RetrySeq      int64 // the incident_retried event
	CorrelationID string
	Hop           int // of the incident_retried event
}

// RetryIncident asks for an incident's hook to run again: one write
// (incident_retried {hook, incident, cause_seq}) by the caller, and the
// incident is retrying until the hook writes back (resolved) or gives up
// again (open). Anyone who may make a move out of the Item's state, or ops
// (policy.MayRetryIncident). The workflow runs the hook (the relay starts
// it; the loader reports PendingRetries).
func (k *Service) RetryIncident(ctx context.Context, req RetryIncidentRequest) (WriteResult, error) {
	return k.incidentMove(ctx, incidentMove{
		op: lifecycle.OpIncidentRetried, key: req.IdempotencyKey, p: req.Principal, itemID: req.ItemID,
		incident: req.IncidentID, expected: req.ExpectedItemSeq, expectedContent: req.ExpectedContentSeq, req: req,
	})
}

// SkipIncident closes an incident without running its hook: one write
// (hook_skipped {hook, incident, reason}) by ops (policy.MaySkipIncident),
// with one of the skip codes. The action then counts as complete for its
// entry.
func (k *Service) SkipIncident(ctx context.Context, req SkipIncidentRequest) (WriteResult, error) {
	if !lifecycle.ValidSkipReason(req.Reason) {
		return WriteResult{}, &InvalidError{Path: "reason",
			Reason: fmt.Sprintf("a skip takes %s or %s", lifecycle.SkipDoneByHand, lifecycle.SkipNotNeeded)}
	}
	return k.incidentMove(ctx, incidentMove{
		op: lifecycle.OpHookSkipped, key: req.IdempotencyKey, p: req.Principal, itemID: req.ItemID,
		incident: req.IncidentID, reason: req.Reason,
		expected: req.ExpectedItemSeq, expectedContent: req.ExpectedContentSeq, req: req,
	})
}

// incidentMove is a retry or a skip, as one value.
type incidentMove struct {
	op                        string // OpIncidentRetried or OpHookSkipped
	key                       string
	p                         item.Principal
	itemID, incident          uuid.UUID
	reason                    string // a skip's
	expected, expectedContent int64
	req                       any // hashed for the idempotency key
}

// incidentMove writes a retry or a skip. The order of the refusals: the
// request's shape; the Item not visible (NOT_FOUND), as for any write; who
// may (FORBIDDEN), before the incident is looked up, so a refusal never
// tells whether one exists; the incident not on this Item (NOT_FOUND); the
// if-matches (STALE); the incident not open (REJECTED).
func (k *Service) incidentMove(ctx context.Context, m incidentMove) (WriteResult, error) {
	if m.key == "" || m.p.Actor == "" {
		return WriteResult{}, fmt.Errorf("%w: idempotency key and actor are required", ErrInvalid)
	}
	if err := checkPublic(m.p, item.Attribution{}); err != nil {
		return WriteResult{}, err
	}
	if err := k.refuseCustomer(ctx, m.p, m.itemID); err != nil {
		return WriteResult{}, err
	}
	if err := k.refuseService(ctx, m.p, m.itemID, "neither retries nor skips an incident"); err != nil {
		return WriteResult{}, err
	}
	if err := checkOptions(m.expected, m.expectedContent, item.Attribution{}); err != nil {
		return WriteResult{}, err
	}
	attr, err := sessionAttribution(m.p, item.Attribution{})
	if err != nil {
		return WriteResult{}, err
	}
	hash, err := requestHashes(m.op, m.req)
	if err != nil {
		return WriteResult{}, err
	}
	return k.write(ctx, m.p, m.key, hash, func(tx pgx.Tx) (WriteResult, error) {
		it, err := lockItem(ctx, tx, nsOf(m.p), m.itemID)
		if err != nil {
			return WriteResult{}, err
		}
		recorded, err := k.admit(ctx, tx, m.p, m.itemID, it, nil)
		if err != nil {
			return WriteResult{}, err
		}
		ty, err := k.loadType(ctx, tx, it.TypeID, it.TypeVersion)
		if err != nil {
			return WriteResult{}, err
		}
		who := policy.Who{Actor: m.p.Actor, OnBehalfOf: m.p.OnBehalfOf}
		if who.ActorRoles, err = policy.Roles(ctx, tx, nsOf(m.p), m.p.Actor); err != nil {
			return WriteResult{}, err
		}
		if m.p.OnBehalfOf != "" {
			if who.OnBehalfOfRoles, err = policy.Roles(ctx, tx, nsOf(m.p), m.p.OnBehalfOf); err != nil {
				return WriteResult{}, err
			}
		}
		if m.op == lifecycle.OpIncidentRetried {
			facts := policy.ItemFacts{Fields: it.Fields, CreatedBy: it.CreatedBy, CreatedOnBehalfOf: it.CreatedOnBehalfOf}
			if facts.ContainerCreatedBy, facts.ContainerCreatedOnBehalfOf, err = containerCreator(ctx, tx, it.ContainerID); err != nil {
				return WriteResult{}, err
			}
			if !policy.MayRetryIncident(ty, it.State, who, facts) {
				return WriteResult{}, fmt.Errorf("%w: %s may not retry an incident on this Item: "+
					"a person who may move it out of %q, or ops", ErrForbidden, m.p.Actor, it.State)
			}
		} else if !policy.MaySkipIncident(who) {
			return WriteResult{}, fmt.Errorf("%w: only ops skips an incident", ErrForbidden)
		}

		var hook, status string
		var causeSeq int64
		err = tx.QueryRow(ctx,
			`select hook, cause_seq, status from item_incidents where id = $1 and item_id = $2 for update`,
			m.incident, m.itemID).Scan(&hook, &causeSeq, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return WriteResult{}, ErrNotFound
		}
		if err != nil {
			return WriteResult{}, fmt.Errorf("read incident: %w", err)
		}
		if err := checkExpectedSeq(it, m.expected, m.expectedContent); err != nil {
			return WriteResult{}, err
		}
		if status != item.IncidentOpen {
			return WriteResult{}, rejected(CodeIncidentNotOpen, "the incident is %s, not open", status)
		}

		payload := map[string]any{"hook": hook, "incident": m.incident.String()}
		if m.op == lifecycle.OpIncidentRetried {
			payload["cause_seq"] = causeSeq
		} else {
			payload["reason"] = m.reason
		}
		bump, err := decideContent(ty, m.op, payload)
		if err != nil {
			return WriteResult{}, err
		}
		itemSeq := it.ItemSeq + 1
		if _, err := tx.Exec(ctx,
			`update items set item_seq = $2, content_seq = content_seq + $3, updated_at = now() where id = $1`,
			m.itemID, itemSeq, bump.n); err != nil {
			return WriteResult{}, fmt.Errorf("update item: %w", err)
		}
		res, err := appendEvent(ctx, tx, ty, m.itemID, itemSeq, recorded, attr, bump, payload, nil)
		if err != nil {
			return WriteResult{}, err
		}
		if m.op == lifecycle.OpIncidentRetried {
			_, err = tx.Exec(ctx, `update item_incidents set status = 'retrying', retry_seq = $2 where id = $1`,
				m.incident, itemSeq)
		} else {
			_, err = tx.Exec(ctx,
				`update item_incidents set status = 'skipped', closed_seq = $2, closed_at = now() where id = $1`,
				m.incident, itemSeq)
		}
		if err != nil {
			return WriteResult{}, fmt.Errorf("update incident: %w", err)
		}
		return res, nil
	})
}

// containerCreator is who created the Item's container, for except:
// [container_creator]; empty at the top level.
func containerCreator(ctx context.Context, tx pgx.Tx, container *uuid.UUID) (string, string, error) {
	if container == nil {
		return "", "", nil
	}
	var by, onBehalfOf string
	err := tx.QueryRow(ctx, `select created_by, coalesce(created_on_behalf_of, '') from items where id = $1`,
		*container).Scan(&by, &onBehalfOf)
	if err != nil {
		return "", "", fmt.Errorf("read the container's creator: %w", err)
	}
	return by, onBehalfOf, nil
}

// openIncident is HookFailed's half (in its transaction): a first run that
// gave up as lifecycle.OpensIncident says opens one, opened by this
// record; a retry that gave up opens its incident again, with the reason.
func openIncident(ctx context.Context, tx pgx.Tx, h typedef.Hook, id uuid.UUID, causeSeq, recordSeq, retrySeq int64,
	reason string) error {
	if retrySeq != 0 {
		_, err := tx.Exec(ctx,
			`update item_incidents set status = 'open', reason = $4
			 where item_id = $1 and hook = $2 and cause_seq = $3`, id, h.ID, causeSeq, reason)
		if err != nil {
			return fmt.Errorf("open the incident again: %w", err)
		}
		return nil
	}
	if !lifecycle.OpensIncident(h, reason) {
		return nil
	}
	incID, err := uuid.NewV7()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`insert into item_incidents (id, item_id, hook, cause_seq, reason, opened_seq)
		 values ($1, $2, $3, $4, $5, $6) on conflict (item_id, hook, cause_seq) do nothing`,
		incID, id, h.ID, causeSeq, reason, recordSeq); err != nil {
		return fmt.Errorf("open an incident: %w", err)
	}
	return nil
}

// checkRetryRecord admits a retry's hook_failed (HookFailedRequest with a
// RetrySeq; HookFailed has checked its key): for the retry that is running.
func checkRetryRecord(ctx context.Context, tx pgx.Tx, h typedef.Hook, id uuid.UUID, causeSeq, retrySeq int64) error {
	if h.Kind != typedef.HookAction || h.On == typedef.OnTimer {
		return fmt.Errorf("%w: only an action hook's retry records hook_failed with a retry", ErrInvalid)
	}
	if ok, err := retryRunning(ctx, tx, id, h.ID, causeSeq, retrySeq); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("%w: no retry %d of %s is running for event %d", ErrInvalid, retrySeq, h.ID, causeSeq)
	}
	return nil
}

// retryRunning says whether the incident of this hook and cause is
// retrying, by the retry at retrySeq.
func retryRunning(ctx context.Context, q rowsQuerier, id uuid.UUID, hook string, causeSeq, retrySeq int64) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx,
		`select exists (select 1 from item_incidents
		 where item_id = $1 and hook = $2 and cause_seq = $3 and status = 'retrying' and retry_seq = $4)`,
		id, hook, causeSeq, retrySeq).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("read incident: %w", err)
	}
	return ok, nil
}

// resolveIncident closes the incident of a hook's cause, if any is not
// closed, by the hook's write (its write-back, or hook_ran): appendEvent
// calls it for every write by a hook. A no-op for every other write.
func resolveIncident(ctx context.Context, tx pgx.Tx, id uuid.UUID, itemSeq int64, p item.Principal, a item.Attribution,
	op string) error {
	if op != "update" && op != lifecycle.OpHookRan {
		return nil
	}
	_, hook, ok := item.HookParts(p.Actor)
	if !ok || a.CausationID == "" {
		return nil
	}
	causeItem, seq, found := strings.Cut(a.CausationID, ":")
	if !found || causeItem != id.String() {
		return nil
	}
	causeSeq, err := strconv.ParseInt(seq, 10, 64)
	if err != nil {
		return nil
	}
	if _, err := tx.Exec(ctx,
		`update item_incidents set status = 'resolved', closed_seq = $4, closed_at = now()
		 where item_id = $1 and hook = $2 and cause_seq = $3 and status in ('open', 'retrying')`,
		id, hook, causeSeq, itemSeq); err != nil {
		return fmt.Errorf("resolve the incident: %w", err)
	}
	return nil
}

// incidentsOf reads the Item's incidents not yet closed, oldest first,
// each with the time of the hook_failed that opened it.
func incidentsOf(ctx context.Context, q rowsQuerier, id uuid.UUID) ([]item.Incident, error) {
	rows, err := q.Query(ctx,
		`select n.id, n.hook, n.cause_seq, n.status, n.reason, n.opened_seq, e.created_at
		 from item_incidents n join item_events e on e.item_id = n.item_id and e.item_seq = n.opened_seq
		 where n.item_id = $1 and n.status in ('open', 'retrying')
		 order by n.opened_seq`, id)
	if err != nil {
		return nil, fmt.Errorf("read incidents: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (item.Incident, error) {
		var n item.Incident
		return n, r.Scan(&n.ID, &n.Hook, &n.CauseSeq, &n.Status, &n.Reason, &n.OpenedSeq, &n.OpenedAt)
	})
	if len(out) == 0 {
		return nil, err // nil, not empty: an Item with none reads as before
	}
	return out, err
}

// pendingRetries reads the retries asked for and not yet ended, with the
// correlation and hop of their incident_retried event.
func pendingRetries(ctx context.Context, q rowsQuerier, id uuid.UUID) ([]PendingRetry, error) {
	rows, err := q.Query(ctx,
		`select n.hook, n.cause_seq, n.retry_seq, coalesce(e.correlation_id, ''), e.hop
		 from item_incidents n join item_events e on e.item_id = n.item_id and e.item_seq = n.retry_seq
		 where n.item_id = $1 and n.status = 'retrying'
		 order by n.retry_seq`, id)
	if err != nil {
		return nil, fmt.Errorf("read pending retries: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (PendingRetry, error) {
		var p PendingRetry
		return p, r.Scan(&p.Hook, &p.CauseSeq, &p.RetrySeq, &p.CorrelationID, &p.Hop)
	})
}

// hasUnclosedIncident says whether the Item has an incident not yet closed:
// a migrate is then refused (action_unfinished).
func hasUnclosedIncident(ctx context.Context, q rowsQuerier, id uuid.UUID) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx,
		`select exists (select 1 from item_incidents where item_id = $1 and status in ('open', 'retrying'))`,
		id).Scan(&ok); err != nil {
		return false, fmt.Errorf("read incidents: %w", err)
	}
	return ok, nil
}

// hasIncident says whether an incident (in any status) exists for this
// hook and cause: the first run gave up, and only a retry runs it again.
func hasIncident(ctx context.Context, q rowsQuerier, id uuid.UUID, hook string, causeSeq int64) (bool, error) {
	var ok bool
	if err := q.QueryRow(ctx,
		`select exists (select 1 from item_incidents where item_id = $1 and hook = $2 and cause_seq = $3)`,
		id, hook, causeSeq).Scan(&ok); err != nil {
		return false, fmt.Errorf("read incidents: %w", err)
	}
	return ok, nil
}

// The ops list of open incidents (docs/design.md, "Ops list of open
// incidents, as built"): a filter on Search and Count, an order, and the
// rows' incidents.

// incidentCond keeps the Items (alias m) with an incident not yet closed,
// of the hook when one is named: a semi-join on the partial index
// item_incidents_open. A customer is never told of an incident, so asking
// is refused whatever it would find.
func incidentCond(p item.Principal, f IncidentFilter, args map[string]any) (string, error) {
	if policy.CustomerOf(p) != "" {
		return "", &InvalidError{Path: "filter.incident", Reason: "a customer is not shown incidents"}
	}
	cond := `m.id in (select n.item_id from item_incidents n where n.status in ('open', 'retrying')`
	if f.Hook != "" {
		args["f_inc_hook"] = f.Hook
		cond += ` and n.hook = @f_inc_hook`
	}
	return cond + `)`, nil
}

// incidentOpenedSQL is the sort value of order_by incident_opened: when the
// Item's oldest incident not yet closed opened (its row is written with the
// hook_failed that opened it).
const incidentOpenedSQL = `(select min(n.created_at) from item_incidents n
	where n.item_id = m.id and n.status in ('open', 'retrying'))`

// fillIncidents sets each hit's incidents not yet closed, as Get reads
// them (incidentsOf), in one statement for the page.
func fillIncidents(ctx context.Context, q rowsQuerier, hits []hit) error {
	if len(hits) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(hits))
	for i, h := range hits {
		ids[i] = h.it.ID
	}
	rows, err := q.Query(ctx,
		`select n.item_id, n.id, n.hook, n.cause_seq, n.status, n.reason, n.opened_seq, e.created_at
		 from item_incidents n join item_events e on e.item_id = n.item_id and e.item_seq = n.opened_seq
		 where n.item_id = any($1) and n.status in ('open', 'retrying')
		 order by n.item_id, n.opened_seq`, ids)
	if err != nil {
		return fmt.Errorf("read incidents: %w", err)
	}
	type row struct {
		item uuid.UUID
		n    item.Incident
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.item, &x.n.ID, &x.n.Hook, &x.n.CauseSeq, &x.n.Status, &x.n.Reason, &x.n.OpenedSeq, &x.n.OpenedAt)
	})
	if err != nil {
		return fmt.Errorf("read incidents: %w", err)
	}
	byItem := map[uuid.UUID][]item.Incident{}
	for _, x := range got {
		byItem[x.item] = append(byItem[x.item], x.n)
	}
	for i := range hits {
		hits[i].it.Incidents = byItem[hits[i].it.ID] // nil when none, as Get reads it
	}
	return nil
}
