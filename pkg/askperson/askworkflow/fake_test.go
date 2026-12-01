package askworkflow_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"connectrpc.com/connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/internal/api"
)

// fakeKernel is the four calls askperson makes, with Items in memory. Each
// request_id is answered once (a retry gets the first answer); a withdraw
// of a decided Item is refused as the kernel refuses it (NO_TRANSITION).
type fakeKernel struct {
	mu        sync.Mutex
	items     map[string]*kernelv1.Item // by name
	byRequest map[string]string         // request_id -> item name
	creates   []string                  // request IDs of the creates applied
	moves     []move                    // the transitions applied
	reads     int                       // GetItem calls
	failNext  bool                      // the next create applies, then fails as a lost answer
	decided   map[string]any            // fields set on a create, when an answer is already there
	pages     map[string]*kernelv1.ListChangesResponse
	asked     []*kernelv1.ListChangesRequest
}

type move struct {
	requestID, item, to string
}

func newFake() *fakeKernel {
	return &fakeKernel{items: map[string]*kernelv1.Item{}, byRequest: map[string]string{},
		pages: map[string]*kernelv1.ListChangesResponse{}}
}

// itemN is the name of the n-th Item the fake creates.
func itemN(n int) string {
	return fmt.Sprintf("namespaces/acme/items/0190a000-0000-7000-8000-%012d", n)
}

func (f *fakeKernel) CreateItem(_ context.Context, req *connect.Request[kernelv1.CreateItemRequest]) (*connect.Response[kernelv1.CreateItemResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name, ok := f.byRequest[req.Msg.RequestId]
	if !ok {
		name = itemN(len(f.creates) + 1)
		state := "asked"
		if strings.Contains(req.Msg.Type, "/action_approval/") {
			state = "pending"
		}
		fields := req.Msg.Fields.AsMap()
		for k, v := range f.decided {
			fields[k] = v
		}
		if f.decided != nil {
			state = f.decided["state"].(string)
			delete(fields, "state")
		}
		s, _ := structpb.NewStruct(fields)
		f.items[name] = &kernelv1.Item{Name: name, Type: req.Msg.Type, State: state, Fields: s}
		f.byRequest[req.Msg.RequestId] = name
		f.creates = append(f.creates, req.Msg.RequestId)
	}
	if f.failNext {
		f.failNext = false
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("the answer was lost"))
	}
	return connect.NewResponse(&kernelv1.CreateItemResponse{Item: proto.Clone(f.items[name]).(*kernelv1.Item)}), nil
}

func (f *fakeKernel) GetItem(_ context.Context, req *connect.Request[kernelv1.GetItemRequest]) (*connect.Response[kernelv1.GetItemResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	it, ok := f.items[req.Msg.Name]
	if !ok {
		return nil, refusal(connect.CodeNotFound, "NOT_FOUND")
	}
	return connect.NewResponse(&kernelv1.GetItemResponse{Item: proto.Clone(it).(*kernelv1.Item)}), nil
}

func (f *fakeKernel) TransitionItem(_ context.Context, req *connect.Request[kernelv1.TransitionItemRequest]) (*connect.Response[kernelv1.TransitionItemResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	it, ok := f.items[req.Msg.Name]
	if !ok {
		return nil, refusal(connect.CodeNotFound, "NOT_FOUND")
	}
	if _, done := f.byRequest[req.Msg.RequestId]; !done {
		if req.Msg.ToState != "withdrawn" || (it.State != "asked" && it.State != "pending") {
			return nil, refusal(connect.CodeFailedPrecondition, "NO_TRANSITION")
		}
		it.State = "withdrawn"
		f.byRequest[req.Msg.RequestId] = it.Name
		f.moves = append(f.moves, move{req.Msg.RequestId, it.Name, req.Msg.ToState})
	}
	return connect.NewResponse(&kernelv1.TransitionItemResponse{Item: proto.Clone(it).(*kernelv1.Item)}), nil
}

func (f *fakeKernel) ListChanges(_ context.Context, req *connect.Request[kernelv1.ListChangesRequest]) (*connect.Response[kernelv1.ListChangesResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, req.Msg)
	if p, ok := f.pages[req.Msg.After]; ok {
		return connect.NewResponse(p), nil
	}
	return connect.NewResponse(&kernelv1.ListChangesResponse{Next: req.Msg.After}), nil
}

// decide is a person's move, made in the fake: the state and the fields it
// gives.
func (f *fakeKernel) decide(name, state string, fields map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	it := f.items[name]
	if it == nil {
		return
	}
	m := it.Fields.AsMap()
	for k, v := range fields {
		m[k] = v
	}
	it.Fields, _ = structpb.NewStruct(m)
	it.State = state
}

func (f *fakeKernel) state(name string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if it := f.items[name]; it != nil {
		return it.State
	}
	return ""
}

func (f *fakeKernel) counts() (creates, reads int, moves []move) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.creates), f.reads, append([]move(nil), f.moves...)
}

// refusal is a kernel refusal as the API sends it: a code and an ErrorInfo.
func refusal(code connect.Code, reason string) *connect.Error {
	ce := connect.NewError(code, errors.New(reason))
	if d, err := connect.NewErrorDetail(&errdetails.ErrorInfo{Reason: reason, Domain: api.ErrorDomain}); err == nil {
		ce.AddDetail(d)
	}
	return ce
}
