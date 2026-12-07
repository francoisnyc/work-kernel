package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
)

// Items mirrored from a workflow, Phase B: MirrorItem and ListChanges.

// mirrorOutcomes maps the kernel's outcomes to the wire's.
var mirrorOutcomes = map[string]kernelv1.MirrorOutcome{
	lifecycle.MirrorApplied:    kernelv1.MirrorOutcome_MIRROR_OUTCOME_APPLIED,
	lifecycle.MirrorSuperseded: kernelv1.MirrorOutcome_MIRROR_OUTCOME_SUPERSEDED,
}

func (s *server) MirrorItem(ctx context.Context, req *connect.Request[kernelv1.MirrorItemRequest]) (*connect.Response[kernelv1.MirrorItemResponse], error) {
	p, m := caller(ctx), req.Msg
	if cerr := parentNamespace(p, m.Parent); cerr != nil {
		return nil, cerr
	}
	if m.RequestId == "" {
		return nil, badField("request_id", "required")
	}
	ns, typeID, version, ok := parseTypeName(m.Type)
	if !ok {
		return nil, badField("type", "want namespaces/{ns}/types/{type}/versions/{n}")
	}
	if ns != p.Namespace {
		return nil, notFound()
	}
	container, cerr := s.optionalItem(ctx, p, m.Container, "container")
	if cerr != nil {
		return nil, cerr
	}
	ty, err := s.k.Type(ctx, typeID, version)
	if errors.Is(err, itemservice.ErrInvalid) { // Type's only refusal: not registered
		return nil, badField("type", fmt.Sprintf("type %s v%d is not registered", typeID, version))
	}
	if err != nil {
		return nil, errorFor(err, "")
	}
	fields, cerr := fieldsIn(ty, m.Fields)
	if cerr != nil {
		return nil, cerr
	}
	kreq := itemservice.MirrorRequest{
		IdempotencyKey: m.RequestId, Principal: p, TypeID: typeID, TypeVersion: version,
		ExternalID: m.ExternalId, SourceSeq: m.SourceSeq, State: m.State, Fields: fields, ContainerID: container,
	}
	if m.Narrow != nil {
		kreq.Narrow = &itemservice.Narrow{Readers: m.Narrow.Principals}
	}
	res, err := s.k.Mirror(ctx, kreq)
	if err != nil {
		return nil, errorWith(err, "", "narrow.principals", p.Namespace)
	}
	it, err := s.current(ctx, p, res.ItemID)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&kernelv1.MirrorItemResponse{
		Item: it, ItemSeq: res.ItemSeq, CommitSeq: res.CommitSeq, Outcome: mirrorOutcomes[res.Outcome],
	}), nil
}

func (s *server) ListChanges(ctx context.Context, req *connect.Request[kernelv1.ListChangesRequest]) (*connect.Response[kernelv1.ListChangesResponse], error) {
	p, m := caller(ctx), req.Msg
	if cerr := parentNamespace(p, m.Parent); cerr != nil {
		return nil, cerr
	}
	res, err := s.k.ListChanges(ctx, itemservice.ListChangesRequest{Principal: p, After: m.After, PageSize: int(m.PageSize),
		Mine: m.Mine, SkipOwn: m.SkipOwn, Wait: time.Duration(m.WaitSeconds) * time.Second})
	if err != nil {
		return nil, errorIn(err, p.Namespace, "")
	}
	out := &kernelv1.ListChangesResponse{Next: res.Next, Changes: []*kernelv1.Change{}}
	for _, c := range res.Changes {
		v, err := s.view(ctx, p, c.Item)
		if err != nil {
			return nil, errorFor(err, "")
		}
		out.Changes = append(out.Changes, &kernelv1.Change{Item: v, CommitSeq: c.CommitSeq})
	}
	return connect.NewResponse(out), nil
}
