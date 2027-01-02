package vmmdgrpc

// adr: 20270101090000 §3 — what a session has sent to the internet goes to its
// owner when it changed: every api.SandboxUploadReportSec while a limit holds,
// less often without one, and once more before the stream or the VM ends.

import (
	"context"
	"sync/atomic"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// sandboxUploadReadTimeout bounds one reading of a namespace's firewall.
const sandboxUploadReadTimeout = 5 * time.Second

// sandboxUploadVMM reads what a session has sent, and starts the count of one
// that runs without. *fcvm.Manager implements it; a VMM without it neither
// counts nor limits.
type sandboxUploadVMM interface {
	SandboxUpload(ctx context.Context, instance string) (u netns.SandboxUpload, ok bool, err error)
	StartSandboxUpload(ctx context.Context, instance string, u netns.SandboxUpload) error
}

// sandboxUpload is a session's upload reporting. wanted is set by the start
// frame or a later network frame, and again by a network frame, after which the
// next tick reports even what did not change: its owner ignores what it hears
// of the old limit. Only the stream's loop uses the rest.
type sandboxUpload struct {
	wanted, again atomic.Bool
	// skip is how many ticks a session without a limit sits out.
	skip int
	sent bool
	last netns.SandboxUpload
	// final is what a pause read once the guest had stopped.
	final *netns.SandboxUpload
}

// uploadLimits reports whether this vmmd counts and limits a session's upload.
func (s *Server) uploadLimits() bool {
	_, ok := s.vmm.(sandboxUploadVMM)
	return ok
}

// sandboxUploadStart is the count a start frame asks for, or nil.
func sandboxUploadStart(start *vmmdpb.RunSandboxStart) *netns.SandboxUpload {
	if !start.GetUploadReport() || start.GetNetworkMode() != api.SandboxNetworkWeb {
		return nil
	}
	return &netns.SandboxUpload{SentBytes: max(start.GetUploadSentBytes(), 0), LimitBytes: max(start.GetUploadLimitBytes(), 0)}
}

// uploadTick reports on a tick, skipping most of a session without a limit.
func (s *Server) uploadTick(ctx context.Context, stream vmmdpb.Vmmd_RunSandboxServer, instance string, act *sandboxActivity) error {
	if act.upload.again.Swap(false) {
		act.upload.sent, act.upload.skip = false, 0
	}
	if act.upload.skip > 0 {
		act.upload.skip--
		return nil
	}
	return s.sendSandboxUpload(ctx, stream, instance, act)
}

// sendSandboxUpload reads the session's upload and sends it when it changed.
// A failed reading is left for the next: the firewall holds the limit anyway.
func (s *Server) sendSandboxUpload(ctx context.Context, stream vmmdpb.Vmmd_RunSandboxServer, instance string, act *sandboxActivity) error {
	vmm, ok := s.vmm.(sandboxUploadVMM)
	if !ok || !act.upload.wanted.Load() {
		return nil
	}
	readCtx, cancel := context.WithTimeout(ctx, sandboxUploadReadTimeout)
	defer cancel()
	u, ok, err := vmm.SandboxUpload(readCtx, instance)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("sandbox: upload not read; the next report has it", "instance", instance, "err", err)
		}
		return nil
	}
	if !ok {
		return nil
	}
	act.upload.skip = 0
	if u.LimitBytes == 0 {
		act.upload.skip = api.SandboxTrafficReportSec/api.SandboxUploadReportSec - 1
	}
	return act.upload.send(stream, u)
}

// send sends u unless it was the last report.
func (r *sandboxUpload) send(stream vmmdpb.Vmmd_RunSandboxServer, u netns.SandboxUpload) error {
	if r.sent && u.SentBytes == r.last.SentBytes && u.Reached == r.last.Reached {
		return nil
	}
	if err := stream.Send(&vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_Upload{Upload: &vmmdpb.RunSandboxUpload{
		SentBytes: u.SentBytes, LimitReached: u.Reached}}}); err != nil {
		return err
	}
	r.sent, r.last = true, u
	return nil
}

// sendFinalUpload sends what a paused session had sent when its guest stopped.
func (s *Server) sendFinalUpload(stream vmmdpb.Vmmd_RunSandboxServer, act *sandboxActivity) error {
	if act.upload.final == nil || !act.upload.wanted.Load() {
		return nil
	}
	return act.upload.send(stream, *act.upload.final)
}

// reattachUpload brings a VM that ran on without an owner to the count its new
// one asks for, and reports whether the node holds the session's limit.
func (s *Server) reattachUpload(ctx context.Context, start *vmmdpb.RunSandboxStart, act *sandboxActivity) bool {
	// The new owner hears the count again.
	act.upload.sent, act.upload.skip = false, 0
	u := sandboxUploadStart(start)
	vmm, ok := s.vmm.(sandboxUploadVMM)
	if u == nil || !ok {
		return ok
	}
	act.upload.wanted.Store(true)
	startCtx, cancel := context.WithTimeout(ctx, sandboxUploadReadTimeout)
	defer cancel()
	if err := vmm.StartSandboxUpload(startCtx, start.GetInstance(), *u); err != nil {
		if s.log != nil {
			s.log.Warn("sandbox: upload of a reattached session not counted", "instance", start.GetInstance(), "err", err)
		}
		return u.LimitBytes == 0
	}
	return true
}
