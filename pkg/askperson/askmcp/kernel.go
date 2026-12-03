package askmcp

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"connectrpc.com/connect"

	kernelv1 "github.com/francoisnyc/work-kernel/gen/kernel/v1"
	"github.com/francoisnyc/work-kernel/gen/kernel/v1/kernelv1connect"
	"github.com/francoisnyc/work-kernel/pkg/askperson"
)

// HTTPClient is what the server calls the kernel with (http.DefaultClient
// in main). A type alias (=) names the same type, not a new one.
type HTTPClient = connect.HTTPClient

// The powers the assistant asks for: it reads, asks and withdraws. Its
// grant must allow them; the kernel decides what each may do.
var sessionPowers = []string{"read", "create", "transition:*"}

// session holds the exchanged session's token, in memory only, and
// exchanges the user's credential again when the kernel no longer knows it.
// A sync.Mutex guards the fields that tool calls running at once share,
// like Java's synchronized, but explicit.
type session struct {
	cfg  Config
	hc   HTTPClient
	user kernelv1connect.ItemServiceClient // calls with the user's own credential: the exchange only

	mu        sync.Mutex
	token     string // the session's bearer token (pst_...)
	actingFor string // the user, as the kernel names them (user:<id>)
}

// bearer is a client that sends a token as its bearer, alone: an exchanged
// session's token says the agent, the user and the session, and the
// Pli-Agent-Session header with it is refused.
func bearer(hc HTTPClient, url string, token func() string) kernelv1connect.ItemServiceClient {
	auth := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Authorization", "Bearer "+token())
			return next(ctx, req)
		}
	})
	return kernelv1connect.NewItemServiceClient(hc, url, connect.WithInterceptors(auth))
}

func newSession(ctx context.Context, cfg Config, hc HTTPClient) (*session, error) {
	s := &session{cfg: cfg, hc: hc}
	s.user = bearer(hc, cfg.URL, func() string { return cfg.Token })
	if err := s.exchange(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// exchange starts a session for the assistant acting for the user whose
// credential this is (the token exchange) and keeps its token.
func (s *session) exchange(ctx context.Context) error {
	ns := "namespaces/" + s.cfg.Namespace
	res, err := s.user.StartAgentSession(ctx, connect.NewRequest(&kernelv1.StartAgentSessionRequest{
		Parent: ns, Agent: s.cfg.Agent, Scopes: []string{ns}, Powers: sessionPowers}))
	if err != nil {
		return fmt.Errorf("the token exchange for %s: %w", s.cfg.Agent, err)
	}
	ses := res.Msg.GetSession()
	if ses.GetToken() == "" || ses.GetActingFor() == "" {
		return errors.New("the token exchange answered no session token or no user")
	}
	s.mu.Lock()
	s.token, s.actingFor = ses.GetToken(), ses.GetActingFor()
	s.mu.Unlock()
	return nil
}

func (s *session) currentToken() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

func (s *session) actingUser() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.actingFor
}

// client is the askperson client of the exchanged session, asking with
// question@4 and action_approval@4: private asks, which an exchanged
// session may create.
func (s *session) client() *askperson.Client {
	c := askperson.New(bearer(s.hc, s.cfg.URL, s.currentToken), s.cfg.Namespace)
	c.QuestionType = c.Parent + "/types/question/versions/4"
	c.ApprovalType = c.Parent + "/types/action_approval/versions/4"
	return c
}

// kernel is the raw client of the exchanged session (GetItem, ListChanges).
func (s *session) kernel() kernelv1connect.ItemServiceClient {
	return bearer(s.hc, s.cfg.URL, s.currentToken)
}

// do runs call; when the kernel no longer knows the session (it expired, or
// was removed), it exchanges the user's credential again, once, and runs
// call again. Keys bind to the agent and its person, not the session, so
// the retry finds what the first try wrote.
func (s *session) do(ctx context.Context, call func() error) error {
	err := call()
	if !sessionGone(err) {
		return err
	}
	if xerr := s.exchange(ctx); xerr != nil {
		return fmt.Errorf("%w (and exchanging again: %v)", err, xerr)
	}
	return call()
}

func sessionGone(err error) bool {
	var refused *askperson.RefusedError
	if errors.As(err, &refused) && (refused.Code == "UNAUTHENTICATED" || refused.Code == "SESSION_INVALID") {
		return true
	}
	var ce *connect.Error
	return errors.As(err, &ce) && ce.Code() == connect.CodeUnauthenticated
}
