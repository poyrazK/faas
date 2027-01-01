package sandboxstream

// Resumable calls (ADR-20270101161500 §5). A session that moves to another
// node closes every connection to its guest. The gateway keeps the caller's
// side of a resumable call (sandboxproto.Link) and continues it on the
// session's VM wherever that runs next, so its own caller sees a short pause.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	// undecidedBytes is how much is sent before the node said whether the
	// call is resumable; more waits up to undecidedWait for that answer. A
	// node from before resumable calls never gives one.
	undecidedBytes = 32 << 10
	undecidedWait  = 10 * time.Second

	reattachFirst = 50 * time.Millisecond
	reattachMax   = time.Second
	// reattachTry bounds one try; the node holds it while a capture runs.
	reattachTry = 15 * time.Second
	// answeredWait is how long an answered call's stream stays open for the
	// node to pass on the last acknowledgement.
	answeredWait = 5 * time.Second
)

// ErrGone is a Locate answer: the session ended.
var ErrGone = errors.New("sandboxstream: the session ended")

// Nodes leases a node's vmmd client; gateway.NodeClientCache implements it.
type Nodes interface {
	ClientFor(ctx context.Context, nodeID string) (vmmdpb.VmmdClient, io.Closer, bool)
}

// Calls opens calls that outlive a move of their session. A nil Calls opens
// plain ones.
type Calls struct {
	Nodes Nodes
	// Locate answers where a session runs, with both empty while it runs
	// nowhere, or ErrGone. It never resumes a session.
	Locate func(ctx context.Context, sandboxID string) (nodeID, instanceID string, err error)
	// Wait is how long a broken call is tried again; SandboxCallReattachSec
	// unless set.
	Wait time.Duration
}

func (r *Calls) wait() time.Duration {
	if r.Wait > 0 {
		return r.Wait
	}
	return api.SandboxCallReattachSec * time.Second
}

// Stream is one call's frames: a SandboxCall client stream that Close ends.
type Stream interface {
	Send(*vmmdpb.SandboxCallRequest) error
	Recv() (*vmmdpb.SandboxCallEvent, error)
	CloseSend() error
	Close()
}

type plainStream struct {
	vmmdpb.Vmmd_SandboxCallClient
	cancel context.CancelFunc
}

func (s plainStream) Close() { s.cancel() }

// Open starts req on the session's VM. The call ends with ctx or Close.
func (r *Calls) Open(ctx context.Context, client vmmdpb.VmmdClient, instance, sandboxID string, req sandboxproto.Request) (Stream, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	start := &vmmdpb.SandboxCallStart{Instance: instance, SandboxId: sandboxID, Request: body}
	ctx, cancel := context.WithCancel(ctx)
	if r == nil || !req.Resumable() {
		raw, err := startCall(ctx, client, start)
		if err != nil {
			cancel()
			return nil, err
		}
		return plainStream{raw, cancel}, nil
	}
	start.CallId = uuid.NewString()
	rawCtx, rawCancel := context.WithCancel(ctx)
	raw, err := startCall(rawCtx, client, start)
	if err != nil {
		rawCancel()
		cancel()
		return nil, err
	}
	c := &call{calls: r, ctx: ctx, cancel: cancel, id: start.CallId, sandboxID: sandboxID, instance: instance, client: client,
		conn: &streamConn{raw: raw, cancel: rawCancel}, decided: make(chan struct{})}
	go c.decide()
	return c, nil
}

func startCall(ctx context.Context, client vmmdpb.VmmdClient, start *vmmdpb.SandboxCallStart) (vmmdpb.Vmmd_SandboxCallClient, error) {
	raw, err := client.SandboxCall(ctx)
	if err != nil {
		return nil, err
	}
	if err := raw.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Start{Start: start}}); err != nil {
		return nil, startError(raw, err)
	}
	return raw, nil
}

// startError is why the node ended a stream: Send only says io.EOF.
func startError(raw vmmdpb.Vmmd_SandboxCallClient, err error) error {
	if errors.Is(err, io.EOF) {
		if _, rerr := raw.Recv(); rerr != nil && !errors.Is(rerr, io.EOF) {
			return rerr
		}
	}
	return err
}

// call is one call asked to be resumable. Until the node's first event it is
// undecided; then it is a plain stream or a Link.
type call struct {
	calls     *Calls
	ctx       context.Context
	cancel    context.CancelFunc
	id        string
	sandboxID string

	// sendMu orders sends; mu guards the fields below and is never held
	// while anything is sent.
	sendMu sync.Mutex
	mu     sync.Mutex
	// conn is the call's current stream and instance where it runs. client
	// is the caller's own, until the first stream breaks.
	conn     *streamConn
	instance string
	client   vmmdpb.VmmdClient
	decided  chan struct{}
	link     *sandboxproto.Link
	plain    bool
	// first is the event that decided a plain call, for Recv.
	first    *vmmdpb.SandboxCallEvent
	firstErr error
	early    []sandboxproto.Frame
	earlyN   int
	closed   bool // The caller sends nothing more.
	answered bool
}

// decide takes the node's first event.
func (c *call) decide() {
	ev, err := c.raw().Recv()
	c.mu.Lock()
	defer c.mu.Unlock()
	defer close(c.decided)
	if err == nil && ev.GetMode().GetResumable() && !c.plain {
		c.link = sandboxproto.AdoptLink(c.ctx, c.conn, c.early, c.calls.wait(), c.detached)
		c.early = nil
		return
	}
	if err == nil && ev.GetMode() != nil {
		if ev.GetMode().GetResumable() {
			// Given up on already: the guest waits for acknowledgements
			// this side can no longer count.
			c.firstErr = status.Error(codes.Unavailable, "the node answered the call too late")
			c.cancel()
		}
		ev = nil
	}
	c.plain, c.first, c.early = true, ev, nil
	if c.firstErr == nil {
		c.firstErr = err
	}
	if c.closed {
		_ = c.conn.raw.CloseSend()
	}
}

// raw is the call's stream while it is not a link.
func (c *call) raw() vmmdpb.Vmmd_SandboxCallClient {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn.raw
}

func (c *call) Send(req *vmmdpb.SandboxCallRequest) error {
	f := req.GetFrame()
	if f == nil {
		return errors.New("sandboxstream: only frames follow a call's start")
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if err := c.awaitDecision(len(f.GetBody())); err != nil {
		return err
	}
	c.mu.Lock()
	link, plain := c.link, c.plain
	if link == nil && !plain {
		// At most undecidedBytes are sent here, which the stream takes
		// without waiting, so holding mu is safe and keeps early whole.
		defer c.mu.Unlock()
		c.early = append(c.early, sandboxproto.Frame{Type: f.GetType(), Body: append([]byte(nil), f.GetBody()...)})
		c.earlyN += len(f.GetBody())
		return c.conn.raw.Send(req)
	}
	c.mu.Unlock()
	if link != nil {
		if link.Write(c.ctx, f.GetType(), f.GetBody()) != nil {
			return io.EOF // As a stream's Send: Recv says why.
		}
		return nil
	}
	return c.raw().Send(req)
}

// awaitDecision waits for the node's first event before the call sends more
// than undecidedBytes without it.
func (c *call) awaitDecision(n int) error {
	c.mu.Lock()
	wait := c.link == nil && !c.plain && c.earlyN > 0 && c.earlyN+n > undecidedBytes
	c.mu.Unlock()
	if !wait {
		return nil
	}
	timer := time.NewTimer(undecidedWait)
	defer timer.Stop()
	select {
	case <-c.decided:
	case <-c.ctx.Done():
		return c.ctx.Err()
	case <-timer.C:
		c.mu.Lock()
		if c.link == nil {
			c.plain, c.early = true, nil
		}
		c.mu.Unlock()
	}
	return nil
}

func (c *call) Recv() (*vmmdpb.SandboxCallEvent, error) {
	// Ends with the stream, which ends with ctx.
	<-c.decided
	c.mu.Lock()
	link, first, err := c.link, c.first, c.firstErr
	c.first = nil
	c.mu.Unlock()
	switch {
	case link != nil:
		t, body, err := link.Read(c.ctx)
		if err != nil {
			return nil, err
		}
		if t == sandboxproto.FrameResult || t == sandboxproto.FrameError {
			c.mu.Lock()
			c.answered = true
			c.mu.Unlock()
		}
		return &vmmdpb.SandboxCallEvent{Frame: &vmmdpb.SandboxFrame{Type: t, Body: body}}, nil
	case err != nil:
		return nil, err
	case first != nil:
		return first, nil
	}
	return c.raw().Recv()
}

// CloseSend ends what the caller sends. A resumable call's stream stays open
// for its acknowledgements.
func (c *call) CloseSend() error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.mu.Lock()
	c.closed = true
	plain := c.plain
	c.mu.Unlock()
	if plain {
		return c.raw().CloseSend()
	}
	return nil
}

// Close ends the call. An answered one lets the node pass on the last
// acknowledgement first, unless ctx ends.
func (c *call) Close() {
	c.mu.Lock()
	link, answered := c.link, c.answered
	c.mu.Unlock()
	if link != nil && answered {
		time.AfterFunc(answeredWait, c.end)
		return
	}
	c.end()
}

func (c *call) end() {
	c.cancel()
	c.mu.Lock()
	link := c.link
	c.mu.Unlock()
	if link != nil {
		_ = link.Close()
	}
}

// streamConn is one SandboxCall stream as a link's connection.
type streamConn struct {
	raw    vmmdpb.Vmmd_SandboxCallClient
	cancel context.CancelFunc
	// lease is the node client's, when this stream holds its own.
	lease io.Closer
	sent  sync.Mutex
	once  sync.Once

	mu       sync.Mutex
	err      error
	answered bool
}

func (s *streamConn) Write(_ context.Context, t uint32, body []byte) error {
	s.sent.Lock()
	defer s.sent.Unlock()
	return s.raw.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Frame{Frame: &vmmdpb.SandboxFrame{Type: t, Body: body}}})
}

func (s *streamConn) Read(context.Context) (uint32, []byte, error) {
	ev, err := s.raw.Recv()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if s.err == nil {
			s.err = err
		}
		return 0, nil, err
	}
	t := ev.GetFrame().GetType()
	if t == sandboxproto.FrameResult || t == sandboxproto.FrameError {
		s.answered = true
	}
	return t, ev.GetFrame().GetBody(), nil
}

func (s *streamConn) Close() error {
	s.once.Do(func() {
		s.cancel()
		if s.lease != nil {
			_ = s.lease.Close()
		}
	})
	return nil
}

// outcome is whether the stream's call was answered, and why it ended.
func (s *streamConn) outcome() (answered bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.answered, s.err
}

// over reports a stream's end that no other connection can continue.
func (s *streamConn) over(err error) bool {
	if status.Code(err) != codes.Unavailable {
		return true
	}
	return len(s.raw.Trailer().Get(sandboxproto.CallOverTrailer)) > 0
}

// detached continues the call after its stream broke.
func (c *call) detached() {
	// decide holds mu until link is set.
	c.mu.Lock()
	link, conn, client, instance := c.link, c.conn, c.client, c.instance
	c.client = nil
	c.mu.Unlock()
	answered, err := conn.outcome()
	if answered {
		c.end()
		return
	}
	if err == nil {
		err = status.Error(codes.Unavailable, "the connection to the session broke")
	}
	if c.ctx.Err() != nil || conn.over(err) {
		link.Fail(err)
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.calls.wait())
	defer cancel()
	// The session may still run where it did: a round, or a node's restart.
	// That node's client belongs to the caller, so it is used only once.
	var lease io.Closer
	pause := reattachFirst
	for {
		if client != nil {
			final, aerr := c.attach(ctx, link, client, lease, instance)
			if aerr == nil {
				return
			}
			if final {
				link.Fail(err)
				return
			}
		}
		select {
		case <-ctx.Done():
			link.Fail(err)
			return
		case <-time.After(pause):
		}
		pause = min(2*pause, reattachMax)
		var gone bool
		client, lease, instance, gone = c.locate(ctx)
		if gone {
			link.Fail(err)
			return
		}
	}
}

// locate leases the node the session runs on now; client is nil while it
// runs nowhere.
func (c *call) locate(ctx context.Context) (client vmmdpb.VmmdClient, lease io.Closer, instance string, gone bool) {
	if c.calls.Locate == nil || c.calls.Nodes == nil {
		return nil, nil, "", false
	}
	node, instance, err := c.calls.Locate(ctx, c.sandboxID)
	if errors.Is(err, ErrGone) {
		return nil, nil, "", true
	}
	if err != nil || node == "" || instance == "" {
		return nil, nil, "", false
	}
	client, lease, ok := c.calls.Nodes.ClientFor(ctx, node)
	if !ok {
		return nil, nil, "", false
	}
	return client, lease, instance, false
}

// attach asks the guest for the call on a new stream. final reports an
// answer that no other try changes.
func (c *call) attach(ctx context.Context, link *sandboxproto.Link, client vmmdpb.VmmdClient, lease io.Closer, instance string) (final bool, err error) {
	rawCtx, cancel := context.WithCancel(c.ctx)
	conn := &streamConn{cancel: cancel, lease: lease}
	defer func() {
		if err != nil {
			_ = conn.Close()
		}
	}()
	tryCtx, done := context.WithTimeout(ctx, reattachTry)
	defer done()
	stop := context.AfterFunc(tryCtx, cancel)
	body, err := json.Marshal(sandboxproto.Request{Op: sandboxproto.OpCallResume, CallID: c.id, Received: link.Received()})
	if err != nil {
		stop()
		return true, err
	}
	conn.raw, err = startCall(rawCtx, client, &vmmdpb.SandboxCallStart{Instance: instance, SandboxId: c.sandboxID, Request: body}) //nolint:contextcheck // the stream lives as long as the call; stop bounds this try.
	if err != nil {
		stop()
		return refusesResume(err), err
	}
	ev, err := conn.raw.Recv()
	if err == nil && !stop() {
		err = context.Cause(tryCtx)
	}
	if err != nil {
		return refusesResume(err), err
	}
	f := ev.GetFrame()
	if f.GetType() != sandboxproto.FrameResumed {
		// An error frame: the guest no longer has the call.
		return true, sandboxproto.ErrCallLost
	}
	var resumed sandboxproto.ResumedFrame
	if err := json.Unmarshal(f.GetBody(), &resumed); err != nil {
		return true, err
	}
	// A break from here on is the link's to report, through detached.
	c.mu.Lock()
	c.conn, c.instance = conn, instance
	c.mu.Unlock()
	if err := link.Attach(c.ctx, conn, resumed.Received, nil); err != nil { //nolint:contextcheck // the link lives as long as the call.
		return true, err
	}
	return false, nil
}

// refusesResume reports a node that never continues the call: one from
// before resumable calls.
func refusesResume(err error) bool {
	code := status.Code(err)
	return code == codes.InvalidArgument || code == codes.Unimplemented || code == codes.PermissionDenied
}
