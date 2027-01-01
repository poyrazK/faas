package vmmdgrpc

// Resumable calls (ADR-20270101150000 §5). Taking a snapshot closes every
// vsock connection of the guest, and a moved session's VM is on another
// node, so a call that must outlive a move is kept by its two ends, the
// gateway and the guest (sandboxproto.Link). vmmd between them only learns
// whether the guest can, relays the acknowledgements, and tells the guest
// when a caller left for good rather than lost its connection.

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	guestResumesYes = 1
	guestResumesNo  = 2

	// sandboxAbandonWait bounds telling a guest its caller left.
	sandboxAbandonWait = time.Second
	// sandboxLastAckWait bounds the wait for the caller to take the result.
	sandboxLastAckWait = 5 * time.Second
	// sandboxResumeProbeWait bounds asking a guest for resumable calls.
	sandboxResumeProbeWait = 2 * time.Second
)

// errSandboxCallMovesStatus answers a call cut for a move; its caller
// continues it.
var errSandboxCallMovesStatus = status.Error(codes.Unavailable, errSandboxCallMoves.Error())

// resumableCall is one SandboxCall's part in a resumable call.
type resumableCall struct {
	stream vmmdpb.Vmmd_SandboxCallServer
	// act and tracked are unset for a passive watch and an instance
	// RunSandbox does not keep: neither can be resumed.
	act       *sandboxActivity
	tracked   *sandboxCall
	resumable bool
	// off: this vmmd moves no sessions, so nothing breaks their calls.
	off bool
}

// negotiate answers a caller that asked for a resumable call, and makes req
// one when the guest keeps such calls. dial opens one more connection.
func (c *resumableCall) negotiate(ctx context.Context, start *vmmdpb.SandboxCallStart, req *sandboxproto.Request, dial func(context.Context) (net.Conn, error)) error {
	switch {
	case req.Op == sandboxproto.OpCallResume:
		c.resumable = c.act != nil
	case start.GetCallId() == "":
		return nil
	case uuid.Validate(start.GetCallId()) != nil || !req.Resumable():
		return status.Error(codes.InvalidArgument, "call_id must be a UUID of an operation that can be resumed")
	default:
		c.resumable = !c.off && c.act != nil && c.act.guestKeepsCalls(ctx, dial)
		if c.resumable {
			req.CallID = start.GetCallId()
		}
		mode := &vmmdpb.SandboxCallMode{Resumable: c.resumable}
		if err := c.stream.Send(&vmmdpb.SandboxCallEvent{Mode: mode}); err != nil {
			return err
		}
	}
	if c.resumable {
		c.act.mu.Lock()
		c.tracked.resumable = true
		c.act.mu.Unlock()
	}
	return nil
}

// guestKeepsCalls asks the guest once for a call it cannot have: one that
// keeps resumable calls says it is unknown, an older one refuses the request.
func (a *sandboxActivity) guestKeepsCalls(ctx context.Context, dial func(context.Context) (net.Conn, error)) bool {
	if known := a.guestResumes.Load(); known != 0 {
		return known == guestResumesYes
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxResumeProbeWait)
	defer cancel()
	conn, err := dial(ctx)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	err = sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpCallResume, CallID: uuid.NewString()}, nil, nil)
	var refused *sandboxproto.GuestError
	if !errors.As(err, &refused) {
		return false // Not an answer; the next call asks again.
	}
	if refused.Code == sandboxproto.CodeUnknownCall {
		a.guestResumes.Store(guestResumesYes)
		return true
	}
	a.guestResumes.Store(guestResumesNo)
	return false
}

// abandon tells the guest that a resumable call's caller left, so it ends the
// call now. A call cut for a move is kept.
func (c *resumableCall) abandon(ctx context.Context, conn net.Conn, guest *sandboxproto.Conn) {
	if !c.resumable || errors.Is(context.Cause(ctx), errSandboxCallMoves) {
		return
	}
	// Also frees a relay stuck writing.
	_ = conn.SetWriteDeadline(time.Now().Add(sandboxAbandonWait))
	_ = guest.Write(context.WithoutCancel(ctx), sandboxproto.FrameAbandon, nil)
}

// ended marks a resumable call that failed for good, so its caller does not
// try to continue it.
func (c *resumableCall) ended(err error) {
	if c.resumable && err != nil && status.Convert(err).Message() == errSandboxCallCut.Error() {
		c.stream.SetTrailer(metadata.Pairs(sandboxproto.CallOverTrailer, "1"))
	}
}

// awaitLastAck relays nothing more: it waits until the guest closes, which
// it does once the caller acknowledged the result.
func awaitLastAck(ctx context.Context, guest *sandboxproto.Conn) {
	timer := time.AfterFunc(sandboxLastAckWait, func() {
		_ = guest.Write(ctx, sandboxproto.FrameAbandon, nil)
		_ = guest.Close()
	})
	defer timer.Stop()
	for {
		if _, _, err := guest.Read(ctx); err != nil {
			return
		}
	}
}
