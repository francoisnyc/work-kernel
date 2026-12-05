package api

import (
	"context"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/internal/item"
	"github.com/francoisnyc/work-kernel/internal/itemservice"
	"github.com/francoisnyc/work-kernel/internal/lifecycle"
)

// Incidents (docs/design.md, "Incidents for action hooks, as built"): an
// action hook that gave up, on its Item (Item.incidents), and the two moves
// that close it. The answer is the Item as the caller sees it after the
// write (s.current: Get, through policy.Project).

var incidentStatuses = map[string]kernelv1.IncidentStatus{
	item.IncidentOpen:     kernelv1.IncidentStatus_INCIDENT_STATUS_OPEN,
	item.IncidentRetrying: kernelv1.IncidentStatus_INCIDENT_STATUS_RETRYING,
}

var skipReasons = map[kernelv1.SkipReason]string{
	kernelv1.SkipReason_SKIP_REASON_DONE_BY_HAND: lifecycle.SkipDoneByHand,
	kernelv1.SkipReason_SKIP_REASON_NOT_NEEDED:   lifecycle.SkipNotNeeded,
}

// incidentIn checks an incident move's shape: the incident's name, in the
// caller's namespace (another is NOT_FOUND, like a hidden Item), a
// request_id and the etag.
func incidentIn(p item.Principal, name, requestID, etag string) (itemID, incidentID uuid.UUID, seq int64, cerr *connect.Error) {
	ns, itemID, incidentID, ok := parseIncidentName(name)
	if !ok {
		return uuid.Nil, uuid.Nil, 0, badField("name", "want namespaces/{ns}/items/{item}/incidents/{incident}")
	}
	if ns != p.Namespace {
		return uuid.Nil, uuid.Nil, 0, notFound()
	}
	if requestID == "" {
		return uuid.Nil, uuid.Nil, 0, badField("request_id", "required")
	}
	seq, cerr = etagSeq(etag)
	return itemID, incidentID, seq, cerr
}

// RetryIncident runs an incident's hook again.
func (s *server) RetryIncident(ctx context.Context,
	req *connect.Request[kernelv1.RetryIncidentRequest]) (*connect.Response[kernelv1.RetryIncidentResponse], error) {
	p, m := caller(ctx), req.Msg
	itemID, incID, seq, cerr := incidentIn(p, m.GetName(), m.GetRequestId(), m.GetEtag())
	if cerr != nil {
		return nil, cerr
	}
	res, err := s.k.RetryIncident(ctx, itemservice.RetryIncidentRequest{
		IdempotencyKey: m.GetRequestId(), Principal: p, ItemID: itemID, IncidentID: incID, ExpectedContentSeq: seq,
	})
	if err != nil {
		return nil, errorIn(err, p.Namespace, itemName(p.Namespace, itemID))
	}
	it, err := s.current(ctx, p, itemID)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&kernelv1.RetryIncidentResponse{Item: it, ItemSeq: res.ItemSeq, CommitSeq: res.CommitSeq}), nil
}

// SkipIncident closes an incident without running its hook.
func (s *server) SkipIncident(ctx context.Context,
	req *connect.Request[kernelv1.SkipIncidentRequest]) (*connect.Response[kernelv1.SkipIncidentResponse], error) {
	p, m := caller(ctx), req.Msg
	itemID, incID, seq, cerr := incidentIn(p, m.GetName(), m.GetRequestId(), m.GetEtag())
	if cerr != nil {
		return nil, cerr
	}
	reason, ok := skipReasons[m.GetReason()]
	if !ok {
		return nil, badField("reason", "required: DONE_BY_HAND or NOT_NEEDED")
	}
	res, err := s.k.SkipIncident(ctx, itemservice.SkipIncidentRequest{
		IdempotencyKey: m.GetRequestId(), Principal: p, ItemID: itemID, IncidentID: incID, Reason: reason,
		ExpectedContentSeq: seq,
	})
	if err != nil {
		return nil, errorIn(err, p.Namespace, itemName(p.Namespace, itemID))
	}
	it, err := s.current(ctx, p, itemID)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&kernelv1.SkipIncidentResponse{Item: it, ItemSeq: res.ItemSeq, CommitSeq: res.CommitSeq}), nil
}
