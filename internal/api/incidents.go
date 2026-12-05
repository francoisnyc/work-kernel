package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

// Incidents (docs/design.md, "Next step: incidents"): an action hook that
// gave up, on its Item (Item.incidents), and the two moves that close it.

// RetryIncident runs an incident's hook again. Stub: Phase B.
func (s *server) RetryIncident(ctx context.Context,
	req *connect.Request[kernelv1.RetryIncidentRequest]) (*connect.Response[kernelv1.RetryIncidentResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, errors.New("not built yet"))
}

// SkipIncident closes an incident without running its hook. Stub: Phase B.
func (s *server) SkipIncident(ctx context.Context,
	req *connect.Request[kernelv1.SkipIncidentRequest]) (*connect.Response[kernelv1.SkipIncidentResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, errors.New("not built yet"))
}
