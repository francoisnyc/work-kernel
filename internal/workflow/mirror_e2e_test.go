// End to end, acceptance 7 of Items mirrored from a workflow (Phase B):
// with Postgres, the relay, a real Temporal server and worker. A case
// waits on the orders inside it; each order is mirrored, and nudges its
// case when it ships. Nothing here calls the internal door: the mirror
// writes on MirrorItem, and the reaction runs where it runs in production,
// from the relay's delivery of the mirrored event that entered shipped.
package workflow_test

import (
	"crypto/sha256"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/typedef"
)

const wmCase = `
id: wmcase
version: 1
initial_state: waiting
states:
  - {id: waiting, category: waiting}
  - {id: ready, category: active}
transitions:
  - {from: waiting, to: ready, guard: 'children.wmorder.all(c, c.state == "shipped")'}
accepts_reactions:
  'wmorder:nudge': {moves: [ready]}
`

const wmOrder = `
id: wmorder
version: 1
initial_state: received
fields:
  - {id: f_reference, type: string}
states:
  - {id: received, category: waiting}
  - {id: shipped, category: done}
mirror: {by: agent:assistant, state: true, owns: all}
reactions:
  - {id: nudge, kind: move, on: enter, state: shipped, to: ready, on_guard: skip, target: container, target_from: [waiting]}
`

var registerMirrorOnce sync.Once

func TestMirrorE2E_TheLastOrderShipped_MovesItsCase(t *testing.T) {
	s := newStack(t)
	ctx := serverCtx(t)
	registerMirrorOnce.Do(func() {
		for _, src := range []string{wmCase, wmOrder} {
			ty, err := typedef.Parse([]byte(src))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if err := s.k.RegisterType(ctx, ty); err != nil {
				t.Fatalf("register %s: %v", ty.ID, err)
			}
		}
	})
	sam := user("sam-" + uuid.NewString()[:6])
	sum := sha256.Sum256([]byte("pst_" + uuid.NewString()))
	all := []uuid.UUID{uuid.Nil}
	powers := []string{item.PowerRead, item.PowerCreate, item.PowerEditFields, item.PowerTransitionAll}
	forSam := item.Principal{Actor: "agent:assistant", OnBehalfOf: sam.Actor}
	id, err := s.k.StartAgentSession(ctx, itemservice.StartAgentSessionRequest{Principal: forSam, Scopes: all, Powers: powers,
		Grant: &itemservice.Grant{Scopes: all, Powers: powers}, TokenHash: sum[:]})
	if err != nil {
		t.Fatalf("the exchange: %v", err)
	}
	forSam.AgentSession = id

	c, err := s.k.Create(ctx, itemservice.CreateRequest{IdempotencyKey: "key-" + uuid.NewString(), Principal: sam, TypeID: "wmcase", TypeVersion: 1})
	if err != nil {
		t.Fatalf("create the case: %v", err)
	}
	mirror := func(ext string, seq int64, state string) itemservice.WriteResult {
		t.Helper()
		res, err := s.k.Mirror(ctx, itemservice.MirrorRequest{IdempotencyKey: "key-" + uuid.NewString(), Principal: forSam,
			TypeID: "wmorder", TypeVersion: 1, ExternalID: ext, SourceSeq: seq, State: state,
			Fields: map[string]any{"f_reference": ext}, ContainerID: &c.ItemID})
		if err != nil {
			t.Fatalf("Mirror %s seq %d: %v", ext, seq, err)
		}
		return res
	}
	one, two := "o1-"+uuid.NewString()[:6], "o2-"+uuid.NewString()[:6]
	mirror(one, 1, "received")
	second := mirror(two, 1, "received")

	// The first ships: the nudge runs and skips, since the other is not
	// shipped yet (the case's guard).
	first := mirror(one, 2, "shipped")
	s.waitDelivered(first.ItemID)
	staysFor(t, 2*time.Second, "the case waits while one order is not shipped", func() bool {
		got, _ := s.state(c.ItemID)
		return got == "waiting"
	})
	// The last ships: the case moves.
	mirror(two, 2, "shipped")
	s.waitDelivered(second.ItemID)
	s.waitState(c.ItemID, "ready", 15*time.Second)
}
