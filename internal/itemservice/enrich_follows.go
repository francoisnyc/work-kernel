package itemservice

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/lifecycle"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// An enrich hook follows its input (docs/design.md): while an Item is in an
// enrich hook's state, an update by a person, an agent, a service or a
// customer that sets or clears one of the hook's reads makes the hook owed
// again for that entry, caused by the update, under the update's key. Per
// hook only the latest cause counts: the entry, or the latest such update
// since. This file reads those causes from the Item's history; which update
// reruns which hook is lifecycle.RerunsEnrich's to say.

// latestChanges returns, per enrich hook of state in ty, the latest update
// after the entry at entered that changed one of its inputs. It reads only
// the shapes of the updates (op, actor, field IDs), never a value.
func latestChanges(ctx context.Context, q rowsQuerier, id uuid.UUID, ty *typedef.Type, state string,
	entered int64) (map[string]EnrichRerun, error) {
	out := map[string]EnrichRerun{}
	if len(lifecycle.EnrichHooks(ty, state)) == 0 {
		return out, nil // most Items: no query
	}
	rows, err := q.Query(ctx,
		`select item_seq, actor, payload, coalesce(correlation_id, ''), hop from item_events
		 where item_id = $1 and item_seq > $2 and op = 'update' order by item_seq`, id, entered)
	if err != nil {
		return nil, fmt.Errorf("read input changes: %w", err)
	}
	type row struct {
		seq     int64
		actor   string
		payload []byte
		corr    string
		hop     int
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.seq, &x.actor, &x.payload, &x.corr, &x.hop)
	})
	if err != nil {
		return nil, fmt.Errorf("read input changes: %w", err)
	}
	for _, x := range got {
		var shape struct {
			FieldIDs        []string `json:"field_ids"`
			ClearedFieldIDs []string `json:"cleared_field_ids"`
		}
		if err := json.Unmarshal(x.payload, &shape); err != nil {
			return nil, fmt.Errorf("decode change %d: %w", x.seq, err)
		}
		c := lifecycle.InputChange{Op: "update", Actor: x.actor,
			FieldIDs: slices.Concat(shape.FieldIDs, shape.ClearedFieldIDs)}
		for _, h := range lifecycle.RerunsEnrich(ty, state, c) {
			out[h] = EnrichRerun{Hook: h, CauseSeq: x.seq, CorrelationID: x.corr, Hop: x.hop}
		}
	}
	return out, nil
}

// hooksRanFor lists the hooks that wrote an event caused by event seq.
func hooksRanFor(ctx context.Context, q rowsQuerier, id uuid.UUID, seq int64) ([]string, error) {
	rows, err := q.Query(ctx,
		`select distinct split_part(actor, ':', 3) from item_events
		 where item_id = $1 and causation_id = $2 and actor like 'hook:%'`, id, fmt.Sprintf("%s:%d", id, seq))
	if err != nil {
		return nil, fmt.Errorf("read hooks run: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// latestEntry returns the event that entered the Item's current state.
func latestEntry(ctx context.Context, q pgx.Tx, id uuid.UUID) (int64, error) {
	var entered int64
	if err := q.QueryRow(ctx,
		`select item_seq from item_events where item_id = $1 and `+lifecycle.EntrySQL("item_events")+
			` order by item_seq desc limit 1`, id).Scan(&entered); err != nil {
		return 0, fmt.Errorf("read the entering event: %w", err)
	}
	return entered, nil
}

// latestCause returns the cause hook h answers to in the entry at entered:
// its latest input change, else the entry itself.
func latestCause(ctx context.Context, tx pgx.Tx, ty *typedef.Type, h typedef.Hook, id uuid.UUID,
	entered int64) (int64, error) {
	latest, err := latestChanges(ctx, tx, id, ty, h.State, entered)
	if err != nil {
		return 0, err
	}
	if c, ok := latest[h.ID]; ok {
		return c.CauseSeq, nil
	}
	return entered, nil
}

// confirmEnrichCause binds an enrich hook's field write (its value or its
// fallback) to its latest cause, under the Item's lock. A write caused by
// an input change must be for the entry the Item is in, and for the latest
// change; a write caused by the current entry is refused once an input
// changed since. Anything else is a cause not confirmed, and nothing is
// written. A write caused by an entry the Item has since left is judged as
// before this step: the workflow drops such hooks.
func confirmEnrichCause(ctx context.Context, tx pgx.Tx, ty *typedef.Type, kc *kernelCause, id uuid.UUID,
	state string) error {
	if kc == nil || kc.hookID == "" {
		return nil
	}
	h, ok := ty.Hook(kc.hookID)
	if !ok || h.Kind != typedef.HookEnrich || h.On != typedef.OnEnter {
		return nil
	}
	refuse := func(why string) error {
		return fmt.Errorf("%w: %s wrote for event %d, %s", ErrCauseNotConfirmed, h.ID, kc.causeSeq, why)
	}
	entry := lifecycle.BoundTo(ty, h, kc.cause)
	if state != h.State {
		if entry {
			return nil
		}
		return refuse("and the Item has left " + h.State)
	}
	entered, err := latestEntry(ctx, tx, id)
	if err != nil {
		return err
	}
	if entry && kc.causeSeq != entered {
		return nil // an earlier entry of the state: as before
	}
	want, err := latestCause(ctx, tx, ty, h, id, entered)
	if err != nil {
		return err
	}
	if kc.causeSeq != want {
		return refuse(fmt.Sprintf("but its latest cause is event %d", want))
	}
	return nil
}
