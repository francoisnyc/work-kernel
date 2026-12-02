package itemservice

import (
	"context"
	"fmt"
	"reflect"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// The agent session is not part of an idempotency key or of the request
// (docs/design.md, "Write path"): the same agent acting for the same
// person replays a write from any of its sessions. A replay is answered
// only past the checks the caller's session would run before a fresh write
// (replayGate).

// reqHash is what write needs of a request to claim or replay its key: the
// operation (for the replay gate), the request's hash without its session,
// and the hash a write stored before the session left it.
type reqHash struct {
	op, now, legacy string
	// to and fields: a transition's target state and whether it carried
	// fields, which the replay gate needs to judge an exchanged session's
	// withdrawal. Not part of the hash.
	to     string
	fields bool
}

// requestHashes is requestHash with the legacy hash and the operation.
func requestHashes(op string, req any) (reqHash, error) {
	now, err := requestHash(op, req)
	if err != nil {
		return reqHash{}, err
	}
	legacy, err := rawHash(op, req)
	if err != nil {
		return reqHash{}, err
	}
	h := reqHash{op: op, now: now, legacy: legacy}
	if tr, ok := req.(TransitionRequest); ok {
		h.to, h.fields = tr.ToState, len(tr.Fields) > 0
	}
	return h, nil
}

// matches reports whether a stored hash is this request's. A hash stored
// before the session left it names the session it was made in, so it
// matches only from that session (journal, Later: remove the fallback).
func (h reqHash) matches(stored string) bool {
	return stored == h.now || stored == h.legacy
}

// withoutSession returns req with the AgentSession of its Principal and
// Attribution fields blanked, or req itself when it has neither. Blanking,
// rather than a json:"-" tag, keeps the field in the encoding, so a request
// without a session hashes exactly as before.
//
// Requests are many struct types, so this uses reflection (Go's
// equivalent of java.lang.reflect): it copies the struct, then sets the
// two strings by name. A struct passed by value cannot be changed in
// place; reflect.New makes an addressable copy that can.
func withoutSession(req any) any {
	v := reflect.ValueOf(req)
	if v.Kind() != reflect.Struct {
		return req
	}
	c := reflect.New(v.Type()).Elem()
	c.Set(v)
	changed := false
	for _, name := range []string{"Principal", "Attribution"} {
		f := c.FieldByName(name)
		if !f.IsValid() || f.Kind() != reflect.Struct {
			continue
		}
		s := f.FieldByName("AgentSession")
		if s.IsValid() && s.Kind() == reflect.String && s.CanSet() && s.String() != "" {
			s.SetString("")
			changed = true
		}
	}
	if !changed {
		return req
	}
	return c.Interface()
}

// replayGate runs, before a stored result goes back to an agent, the
// session checks a fresh write would run first, with the same refusals:
// the stored Item inside the session's scopes (else ErrNotFound, checked
// first), and the session's kind and a write power. A replay writes
// nothing, so this is about what the answer tells: never anything the
// session could not read. Other principals pass.
func (k *Service) replayGate(ctx context.Context, tx pgx.Tx, p item.Principal, h reqHash, res WriteResult) error {
	op := h.op
	if !item.IsKind(p.Actor, item.KindAgent) {
		return nil
	}
	if res.ItemID != uuid.Nil {
		if err := checkInSession(ctx, tx, p, &res.ItemID); err != nil {
			return err
		}
	}
	mirrors := op == "mirror"
	if op == "transition" {
		// The mirror's own move (admitMove) is an exchanged session's.
		var err error
		if mirrors, err = k.mirrorMoves(ctx, tx, p, res.ItemID); err != nil {
			return err
		}
	}
	if mirrors {
		return checkMirrorWriter(ctx, tx, p)
	}
	// What a Type's exchanged lets a session the user's own credential
	// started do, judged as a fresh write would (Ask a person, step 3).
	exchangedMay, err := k.exchangedMay(ctx, tx, p, h, res.ItemID)
	if err != nil {
		return err
	}
	return checkWritePowerAllowing(ctx, tx, p, exchangedMay)
}

// exchangedMay reports whether a fresh write like the replayed one would
// pass an exchanged session's check: a create of a Type that says
// exchanged: [create], or a withdrawal exchangedWithdraw admits.
func (k *Service) exchangedMay(ctx context.Context, tx pgx.Tx, p item.Principal, h reqHash, id uuid.UUID) (bool, error) {
	if (h.op != "create" && h.op != "transition") || id == uuid.Nil {
		return false, nil
	}
	var it lockedItem
	if err := tx.QueryRow(ctx, `select type_id, type_version, created_by, coalesce(created_on_behalf_of, '')
		  from items where id = $1`, id).Scan(&it.TypeID, &it.TypeVersion, &it.CreatedBy, &it.CreatedOnBehalfOf); err != nil {
		return false, fmt.Errorf("read the replayed Item: %w", err)
	}
	ty, err := k.loadType(ctx, tx, it.TypeID, it.TypeVersion)
	if err != nil {
		return false, err
	}
	if h.op == "create" {
		return ty.Exchanges(typedef.ExchangedCreate), nil
	}
	return exchangedWithdraw(ty, it, p, h.to, h.fields), nil
}

// mirrorMoves reports whether p is the mirror whose moves the Item's Type
// takes (admitMove): a mirrored Type that does not own the state, whose
// mirror.by is p.
func (k *Service) mirrorMoves(ctx context.Context, tx pgx.Tx, p item.Principal, id uuid.UUID) (bool, error) {
	var typeID string
	var version int
	if err := tx.QueryRow(ctx, `select type_id, type_version from items where id = $1`, id).Scan(&typeID, &version); err != nil {
		return false, fmt.Errorf("read the replayed Item's Type: %w", err)
	}
	ty, err := k.loadType(ctx, tx, typeID, version)
	if err != nil {
		return false, err
	}
	return ty.Mirrored() && !ty.Mirror.State && p.Actor == ty.Mirror.By, nil
}
