package vmmdgrpc

// Sandbox session calls (ADR-20261027090013 §4). gatewayd-internal sends one
// sandboxproto operation per SandboxCall: vmmd checks the request, marks the
// instance active so it is not quiet-paused mid-operation (ADR-1151), thaws it
// if it is frozen and resumes it if it is quiet-paused, dials the guest's sandbox port and relays frames
// both ways until the guest's result or error. vmmd parses no guest
// filesystem; it relays frames.

import (
	"context"
	"errors"
	"io"
	"net"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxSessions is the fcvm capability SandboxCall needs.
type sandboxSessions interface {
	DialSandboxSession(ctx context.Context, instance, sandboxID string) (net.Conn, error)
}

// patientSandboxSessions keeps trying a guest too busy to accept for a few
// seconds. A failed dial has sent the guest no request, so the call it is
// for cannot run twice.
type patientSandboxSessions interface {
	DialSandboxSessionPatiently(ctx context.Context, instance, sandboxID string) (net.Conn, error)
}

var _ patientSandboxSessions = (*fcvm.Manager)(nil)

// dialSessionGuest connects a customer's work to the session's guest. The
// caller holds the VM awake.
func dialSessionGuest(ctx context.Context, sessions sandboxSessions, instance, sandboxID string) (net.Conn, error) {
	if p, ok := sessions.(patientSandboxSessions); ok {
		return p.DialSandboxSessionPatiently(ctx, instance, sandboxID)
	}
	return sessions.DialSandboxSession(ctx, instance, sandboxID)
}

// hostSandboxFrames are the frames a caller may send after the request.
var hostSandboxFrames = map[uint32]bool{
	sandboxproto.FrameData: true, sandboxproto.FrameDataEnd: true, sandboxproto.FrameStdin: true,
	sandboxproto.FrameStdinEOF: true, sandboxproto.FrameResize: true, sandboxproto.FrameKill: true,
}

// SandboxCall runs one sandbox session operation.
func (s *Server) SandboxCall(stream vmmdpb.Vmmd_SandboxCallServer) (callErr error) {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	start := first.GetStart()
	if start == nil || start.GetInstance() == "" || start.GetSandboxId() == "" {
		return status.Error(codes.InvalidArgument, "the first frame must name the instance and the sandbox")
	}
	var req sandboxproto.Request
	if err := sandboxproto.DecodeStrict(start.GetRequest(), &req); err != nil {
		return status.Error(codes.InvalidArgument, "the sandbox request is not valid JSON")
	}
	if err := req.Validate(); err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	if sandboxproto.IsHostOnly(req.Op) || req.HostOnlyFields() {
		return status.Error(codes.PermissionDenied, "this sandbox operation is vmmd's own")
	}
	sessions, ok := s.vmm.(sandboxSessions)
	if !ok {
		return status.Error(codes.Unimplemented, "this vmmd serves no sandbox sessions")
	}
	ctx := stream.Context()
	instance := start.GetInstance()
	sent := false // The guest may have the request.
	call := &resumableCall{stream: stream, off: s.moves == nil}
	defer func() { call.ended(callErr) }()
	dial := dialSessionGuest
	if req.Passive {
		// One short try: nothing keeps the VM awake for a longer one.
		dial = func(ctx context.Context, sessions sandboxSessions, instance, sandboxID string) (net.Conn, error) {
			return sessions.DialSandboxSession(ctx, instance, sandboxID)
		}
		// A passive watch is not activity (ADR-20261218140941 slice 4): it
		// marks none, thaws nothing and fences no pause, so the VM freezes
		// and pauses under it as if it were not open.
		if err := s.admitPassive(ctx, instance); err != nil {
			return err
		}
		// Only vmmd acts on it. A guest-init from before passive watches
		// decodes requests strictly and would refuse the unknown field, so
		// a session started on an older image could not be watched.
		req.Passive = false
	} else {
		s.beginActivity(instance)
		defer s.endActivity(instance)
		// A session VM RunSandbox keeps reports its calls and is thawed in
		// place; an instance it does not keep is not a session VM, which
		// the dial refuses below.
		if act := s.sandboxActivityFor(instance); act != nil {
			if act.vmLost() {
				return errSandboxVMEnded
			}
			defer func() { callErr = act.callErr(stream.Context(), callErr, sent) }()
			callCtx, tracked, end, ok := act.beginTrackedCall(ctx)
			if !ok {
				return status.Error(codes.Unavailable, "the sandbox is pausing; resume it and retry")
			}
			defer end()
			call.act, call.tracked = act, tracked
			// Before the call ends, so the session is never without a hold.
			defer func() {
				if req.KeepAwake {
					act.hasAwake.Store(true)
				}
				if act.hasAwake.Load() {
					s.keepAwake(instance, act)
				}
			}()
			ctx = callCtx
			if err := s.thawSandbox(ctx, instance, act); err != nil {
				s.log.Warn("sandbox: thaw failed", "instance", instance, "err", err)
				return status.Error(codes.Unavailable, "the sandbox could not be thawed; retry")
			}
		}
		if err := s.prepareGuest(ctx, instance); err != nil {
			return status.Error(codes.Unavailable, "the sandbox is frozen or resuming; retry")
		}
	}
	conn, err := dial(ctx, sessions, instance, start.GetSandboxId())
	if errors.Is(err, fcvm.ErrSandboxNotFound) {
		return status.Error(codes.NotFound, "no such sandbox session")
	}
	if cause := context.Cause(ctx); errors.Is(cause, errSandboxCallCut) || errors.Is(cause, errSandboxCallMoves) {
		if err == nil {
			_ = conn.Close()
		}
		return status.Error(codes.Unavailable, cause.Error())
	}
	if err != nil {
		return status.Error(codes.Unavailable, "the sandbox session is unreachable")
	}
	if err := call.negotiate(ctx, start, &req, func(ctx context.Context) (net.Conn, error) {
		return dial(ctx, sessions, instance, start.GetSandboxId())
	}); err != nil {
		_ = conn.Close()
		return err
	}
	guest := sandboxproto.NewConn(conn)
	defer func() { _ = guest.Close() }()
	stop := context.AfterFunc(ctx, func() {
		call.abandon(ctx, conn, guest)
		_ = guest.Close()
	})
	defer stop()
	sent = true
	if err := guest.WriteJSON(ctx, sandboxproto.FrameRequest, req); err != nil {
		return status.Error(codes.Unavailable, "the sandbox session closed")
	}
	go relayToGuest(ctx, stream, guest, call.resumable)
	return relayFromGuest(ctx, stream, guest, call.resumable)
}

// admitPassive refuses a passive call to a VM that is frozen, quiet-paused
// (ADR-1151), or being paused or handed off, rather than waking it: a dial
// to a quiet-paused guest would stall on its vsock until something else
// resumed it, so the caller is told to retry instead. A freeze that starts
// after this check is not fenced, and needs no fence: the dial that follows
// is bounded (fcvm's 5 s connect, 200 ms CONNECT handshake), so a guest
// frozen mid-dial fails it fast with Unavailable and the caller retries;
// one frozen after connecting changes no files until it thaws, when the
// watch carries on.
func (s *Server) admitPassive(ctx context.Context, instance string) error {
	if act := s.sandboxActivityFor(instance); act != nil && !act.acceptsPassive() {
		return status.Error(codes.Unavailable, "the sandbox is pausing; a passive watch does not resume it")
	}
	if q, ok := s.vmm.(quietReporter); ok && q.QuietPauseReport(instance).Paused {
		return status.Error(codes.Unavailable, "the sandbox is paused while idle; a passive watch does not resume it")
	}
	if err := s.refuseFrozen(ctx, instance); err != nil {
		return status.Error(codes.Unavailable, "the sandbox is frozen; a passive watch does not thaw it")
	}
	return nil
}

// relayToGuest forwards the caller's input frames until its stream ends.
func relayToGuest(ctx context.Context, stream vmmdpb.Vmmd_SandboxCallServer, guest *sandboxproto.Conn, resumable bool) {
	for {
		msg, err := stream.Recv()
		if err != nil {
			if !errors.Is(err, io.EOF) {
				_ = guest.Close()
			}
			return
		}
		f := msg.GetFrame()
		if f == nil || !hostSandboxFrames[f.GetType()] && (!resumable || f.GetType() != sandboxproto.FrameAck) {
			continue
		}
		if err := guest.Write(ctx, f.GetType(), f.GetBody()); err != nil {
			return
		}
	}
}

// relayFromGuest forwards the guest's frames until its result or error.
func relayFromGuest(ctx context.Context, stream vmmdpb.Vmmd_SandboxCallServer, guest *sandboxproto.Conn, resumable bool) error {
	for {
		frameType, body, err := guest.Read(ctx)
		if err != nil {
			if errors.Is(context.Cause(ctx), errSandboxCallCut) {
				return status.Error(codes.Unavailable, errSandboxCallCut.Error())
			}
			if errors.Is(context.Cause(ctx), errSandboxCallMoves) {
				return errSandboxCallMovesStatus
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return status.FromContextError(ctxErr).Err()
			}
			return status.Error(codes.Unavailable, "the sandbox session closed before answering")
		}
		if err := stream.Send(&vmmdpb.SandboxCallEvent{Frame: &vmmdpb.SandboxFrame{Type: frameType, Body: body}}); err != nil {
			return err
		}
		if frameType == sandboxproto.FrameResult || frameType == sandboxproto.FrameError {
			if resumable {
				awaitLastAck(ctx, guest)
			}
			return nil
		}
	}
}
