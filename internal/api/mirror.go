package api

import (
	"context"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
)

// Items mirrored from a workflow, Phase B: MirrorItem and ListChanges. Not
// built yet: the tests come first.

func (s *server) MirrorItem(ctx context.Context, req *connect.Request[kernelv1.MirrorItemRequest]) (*connect.Response[kernelv1.MirrorItemResponse], error) {
	return nil, apiError(connect.CodeUnimplemented, "INTERNAL", nil)
}

func (s *server) ListChanges(ctx context.Context, req *connect.Request[kernelv1.ListChangesRequest]) (*connect.Response[kernelv1.ListChangesResponse], error) {
	return nil, apiError(connect.CodeUnimplemented, "INTERNAL", nil)
}
