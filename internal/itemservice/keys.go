package itemservice

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/policy"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

// Item keys (docs/design.md, "Item keys"). A keyed container has a key
// (PAY); an Item below it a number from the nearest keyed container above
// it (PAY-123). Keys are names, never the identity, and never in events:
// they live in keyed_containers, container_keys and item_numbers
// (migration 00018), each row naming the event that gave it.

// ErrKeyTaken means the key a create gives a keyed container is held, or
// was once held, by another container in the namespace (the API's
// ALREADY_EXISTS / KEY_TAKEN). It is a named exception to "hidden and
// missing look the same": uniqueness across the namespace cannot hide it.
var ErrKeyTaken = errors.New("itemservice: key taken")

// CodeRenumberLimit refuses a move that would renumber more Items than
// MaxRenumber (metadata: limit, count).
const CodeRenumberLimit = "renumber_limit"

// MaxRenumber is how many Items one move may renumber. Until moves renumber
// (item keys, step 3) it is 0: a move that would change any Item's nearest
// keyed container is refused.
const MaxRenumber = 0

var (
	// containerKeyRE is a keyed container's key, in canonical form.
	containerKeyRE = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,15}$`)
	// itemKeyRE is any key a name may carry: PAY, or PAY-123 (no leading
	// zero, at most 18 digits so it fits a bigint).
	itemKeyRE = regexp.MustCompile(`^([A-Z][A-Z0-9]{1,15})(?:-([1-9][0-9]{0,17}))?$`)
)

// ValidItemKey reports whether s is a key in canonical form: PAY, or
// PAY-123 (no leading zero). It says nothing of whether the key exists.
func ValidItemKey(s string) bool { return itemKeyRE.MatchString(s) }

func keyInvalid(format string, args ...any) error {
	return &InvalidError{Path: "key", Reason: fmt.Sprintf(format, args...)}
}

// checkCreateKey checks a create's key against its Type version and
// returns it in canonical form: required for a keyed Type, refused for any
// other; lower case is taken as upper case.
func checkCreateKey(ty *typedef.Type, key string) (string, error) {
	if !ty.Keyed {
		if key != "" {
			return "", keyInvalid("type %s v%d is not keyed: give no key", ty.ID, ty.Version)
		}
		return "", nil
	}
	if key == "" {
		return "", keyInvalid("type %s v%d is keyed: give the container its key", ty.ID, ty.Version)
	}
	key = strings.ToUpper(key)
	if !containerKeyRE.MatchString(key) {
		return "", keyInvalid("a key is 2 to 16 characters: a capital letter first, then capitals and digits")
	}
	return key, nil
}

// keyChain is what a create found above its container: the nearest keyed
// container (uuid.Nil: none), and the container's own container as it
// was read, which check confirms once the container is locked.
type keyChain struct {
	container *uuid.UUID
	parent    *uuid.UUID
	nearest   uuid.UUID
	walked    bool
}

// walkKeys finds the nearest keyed container at or above container, for a
// create about to land in it. It runs before the create locks the
// container (childScope): each container above it, up to the nearest keyed
// one, is locked FOR KEY SHARE, child first, so that no move (FOR UPDATE)
// changes that part of the chain before the create commits. The container
// itself is locked by childScope; check then confirms it has not moved in
// between. A namespace without a keyed container skips the walk. A missing
// container ends the walk: childScope reports it.
func walkKeys(ctx context.Context, tx pgx.Tx, ns string, container *uuid.UUID) (keyChain, error) {
	kc := keyChain{container: container}
	if container == nil {
		return kc, nil
	}
	var any bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from keyed_containers where namespace_id = $1)`, ns).Scan(&any); err != nil {
		return kc, fmt.Errorf("read keyed containers: %w", err)
	}
	if !any {
		return kc, nil
	}
	kc.walked = true
	cur, lock := *container, ""
	for first := true; ; first = false {
		var (
			parent *uuid.UUID
			keyed  bool
		)
		err := tx.QueryRow(ctx,
			`select container_id, exists (select 1 from keyed_containers k where k.container_id = items.id)
			 from items where id = $1 and namespace_id = $2 `+lock, cur, ns).Scan(&parent, &keyed)
		if errors.Is(err, pgx.ErrNoRows) {
			return kc, nil
		}
		if err != nil {
			return kc, fmt.Errorf("walk to the nearest keyed container: %w", err)
		}
		if first {
			kc.parent = parent
		}
		if keyed {
			kc.nearest = cur
			return kc, nil
		}
		if parent == nil {
			return kc, nil
		}
		cur, lock = *parent, "for key share"
	}
}

// check confirms, once the create holds its container, that the container
// is still where the walk found it; else the transaction starts again.
func (kc keyChain) check(ctx context.Context, tx pgx.Tx) error {
	if !kc.walked {
		return nil
	}
	var parent *uuid.UUID
	err := tx.QueryRow(ctx, `select container_id from items where id = $1`, *kc.container).Scan(&parent)
	if err != nil {
		return fmt.Errorf("read the container again: %w", err)
	}
	if (parent == nil) != (kc.parent == nil) || (parent != nil && *parent != *kc.parent) {
		return errRetry
	}
	return nil
}

// giveKeys gives a created Item its keys, in the create's transaction,
// after its row is written: its own key when its Type is keyed (key is
// canonical; ErrKeyTaken when the namespace holds or held it), and else
// the next number of the nearest keyed container. A keyed container takes
// no number. seq is the create's event.
func giveKeys(ctx context.Context, tx pgx.Tx, ns string, ty *typedef.Type, id uuid.UUID, key string, kc keyChain, seq int64) error {
	if ty.Keyed {
		var taken bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from container_keys where namespace_id = $1 and key = $2)`,
			ns, key).Scan(&taken); err != nil {
			return fmt.Errorf("read the key: %w", err)
		}
		if taken {
			return ErrKeyTaken
		}
		if _, err := tx.Exec(ctx, `insert into keyed_containers (container_id, namespace_id) values ($1, $2)`, id, ns); err != nil {
			return fmt.Errorf("insert keyed container: %w", err)
		}
		_, err := tx.Exec(ctx,
			`insert into container_keys (namespace_id, key, container_id, current, given_seq) values ($1, $2, $3, true, $4)`,
			ns, key, id, seq)
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23505" {
			return ErrKeyTaken // another create took it first
		}
		if err != nil {
			return fmt.Errorf("insert container key: %w", err)
		}
		return nil
	}
	if kc.nearest == uuid.Nil {
		return nil
	}
	var n int64
	if err := tx.QueryRow(ctx,
		`update keyed_containers set last_number = last_number + 1 where container_id = $1 returning last_number`,
		kc.nearest).Scan(&n); err != nil {
		return fmt.Errorf("take a number: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`insert into item_numbers (container_id, number, item_id, current, given_seq) values ($1, $2, $3, true, $4)`,
		kc.nearest, n, id, seq); err != nil {
		return fmt.Errorf("insert item number: %w", err)
	}
	return callTestHook(ctx, tx, "item_numbered")
}

// keyColumn is the SQL for the key of the Item aliased a: its own key when
// it is a keyed container, else its current number with its container's
// current key, else ”.
func keyColumn(a string) string {
	return fmt.Sprintf(`coalesce(
		(select ck.key from container_keys ck where ck.container_id = %[1]s.id and ck.current),
		(select ck.key || '-' || n.number from item_numbers n
		 join container_keys ck on ck.container_id = n.container_id and ck.current
		 where n.item_id = %[1]s.id and n.current),
		'')`, a)
}

// ResolveKey finds the Item a key names for p: PAY-123 (a current or a
// former number, under any key its container has had) or PAY (a keyed
// container), in canonical upper case. It judges the Item as GetItem
// does: a key p cannot see, or that names nothing, is ErrNotFound; a
// malformed one an InvalidError on "key". A key never moves to another
// Item, so a caller may resolve it before its own write.
func (k *Service) ResolveKey(ctx context.Context, p item.Principal, key string) (uuid.UUID, error) {
	m := itemKeyRE.FindStringSubmatch(key)
	if m == nil {
		return uuid.Nil, keyInvalid("a key is PAY or PAY-123, in upper case")
	}
	if err := requireNamespace(p); err != nil {
		return uuid.Nil, err
	}
	var container uuid.UUID
	err := k.pool.QueryRow(ctx, `select container_id from container_keys where namespace_id = $1 and key = $2`,
		nsOf(p), m[1]).Scan(&container)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("resolve key: %w", err)
	}
	id := container
	if m[2] != "" {
		n, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil {
			return uuid.Nil, keyInvalid("the number is too large")
		}
		err = k.pool.QueryRow(ctx, `select item_id from item_numbers where container_id = $1 and number = $2`,
			container, n).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, ErrNotFound
		}
		if err != nil {
			return uuid.Nil, fmt.Errorf("resolve key: %w", err)
		}
	}
	// An agent naming the scopes of the session it is starting has no
	// session yet: the key is judged as StartAgentSession judges a scope
	// (visible to the agent and its user), which it does again itself.
	if item.IsKind(p.Actor, item.KindAgent) && p.AgentSession == "" {
		err := pgx.BeginFunc(ctx, k.pool, func(tx pgx.Tx) error {
			scope, err := landingScope(ctx, tx, nsOf(p), &id)
			if err != nil {
				return err
			}
			if err := checkVisible(ctx, tx, p, scope); err != nil {
				return err
			}
			return k.checkSeesInTx(ctx, tx, p, id)
		})
		if err != nil {
			return uuid.Nil, err
		}
		return id, nil
	}
	// Then the UUID's rules, exactly: visible to p, inside its session,
	// and through Project.
	reader, err := k.asReader(ctx, p)
	if err != nil {
		return uuid.Nil, err
	}
	it, _, err := k.visibleItem(ctx, reader, id)
	if err != nil {
		return uuid.Nil, err
	}
	ty, err := k.loadType(ctx, k.pool, it.TypeID, it.TypeVersion)
	if err != nil {
		return uuid.Nil, err
	}
	if _, ok := policy.Project(reader, []uuid.UUID{*it.ScopeID}, it, ty); !ok {
		return uuid.Nil, ErrNotFound
	}
	return id, nil
}

// checkRenumber refuses a move of id to `to` that would change the
// nearest keyed container of id or of anything below it, beyond
// MaxRenumber Items (renumber_limit). Below a keyed container nothing
// changes: its own number is its key. It runs under the move lock, so the
// subtree cannot change meanwhile.
func checkRenumber(ctx context.Context, tx pgx.Tx, ns string, id uuid.UUID, to *uuid.UUID) error {
	var any bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from keyed_containers where namespace_id = $1)`, ns).Scan(&any); err != nil {
		return fmt.Errorf("read keyed containers: %w", err)
	}
	if !any {
		return nil
	}
	// The nearest keyed container at or above an Item (uuid.Nil: none).
	nearest := func(start *uuid.UUID) (uuid.UUID, error) {
		if start == nil {
			return uuid.Nil, nil
		}
		var got *uuid.UUID
		err := tx.QueryRow(ctx,
			`with recursive up (id, container_id, depth) as (
			     select id, container_id, 0 from items where id = $1
			     union all
			     select i.id, i.container_id, up.depth + 1 from items i join up on i.id = up.container_id
			 )
			 select up.id from up join keyed_containers k on k.container_id = up.id order by up.depth limit 1`,
			*start).Scan(&got)
		if errors.Is(err, pgx.ErrNoRows) || got == nil {
			return uuid.Nil, nil
		}
		if err != nil {
			return uuid.Nil, fmt.Errorf("find the nearest keyed container: %w", err)
		}
		return *got, nil
	}
	var from *uuid.UUID
	if err := tx.QueryRow(ctx, `select container_id from items where id = $1`, id).Scan(&from); err != nil {
		return fmt.Errorf("read the moved Item: %w", err)
	}
	was, err := nearest(from)
	if err != nil {
		return err
	}
	now, err := nearest(to)
	if err != nil {
		return err
	}
	if was == now {
		return nil
	}
	// The Items whose nearest keyed container is the one above the moved
	// Item: it and what is below it, stopping at a keyed container (whose
	// Items keep their numbers; a keyed container takes none).
	var count int
	err = tx.QueryRow(ctx,
		`with recursive down (id) as (
		     select id from items where id = $1
		       and not exists (select 1 from keyed_containers k where k.container_id = items.id)
		     union all
		     select i.id from items i join down on i.container_id = down.id
		      where not exists (select 1 from keyed_containers k where k.container_id = i.id)
		 )
		 select count(*) from down`, id).Scan(&count)
	if err != nil {
		return fmt.Errorf("count the Items to renumber: %w", err)
	}
	if count <= MaxRenumber {
		return nil
	}
	return &RejectedError{Code: CodeRenumberLimit,
		Reason:   fmt.Sprintf("this move would give %d Items new keys; at most %d may be renumbered", count, MaxRenumber),
		Metadata: map[string]string{"limit": strconv.Itoa(MaxRenumber), "count": strconv.Itoa(count)}}
}
