package vmmdgrpc

// A session VM whose process exits by itself (the host kernel OOM-killed it,
// Firecracker crashed) ends its session at once: the owner's stream ends
// NotFound, no reattach waits for it, and calls answer that the VM ended
// instead of asking the caller to retry.

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// sandboxExitWatcher tells when a session VM's process exits by itself.
// *fcvm.Manager implements it.
type sandboxExitWatcher interface {
	SandboxVMEnded(instance string) <-chan struct{}
}

// errSandboxVMEnded ends the stream of a session whose VM is gone, and
// refuses a call that never reached the guest. The code is not Unavailable,
// which means the VM may run on for a reattach.
var errSandboxVMEnded = status.Error(codes.NotFound, "the session's VM ended unexpectedly")

// errSandboxVMEndedMidCall ends a call whose request the guest had. It must
// not be NotFound: the gateway reads that as a call that ran nowhere, resumes
// the session and sends the call again, and this one may have run in part.
var errSandboxVMEndedMidCall = status.Error(codes.Aborted, "the session's VM ended while the call ran")

// sandboxVMEndedWait is how long a failed call waits to learn whether its VM
// ended: the guest's connection breaks just before the exit is seen.
const sandboxVMEndedWait = 500 * time.Millisecond

// watchSandboxVM follows the session's VM until the session ends. A served
// session's stream sees the exit itself; one waiting for a reattach is
// destroyed here, so the reattach is answered NotFound. Call it before the
// activity is stored for calls to find.
func (s *Server) watchSandboxVM(instance string, act *sandboxActivity) {
	watcher, ok := s.vmm.(sandboxExitWatcher)
	if !ok {
		return
	}
	act.vmEnded = watcher.SandboxVMEnded(instance)
	go func() {
		select {
		case <-act.done:
			return
		case <-act.vmEnded:
		}
		// Under the detach lock: a stream ending now either detached the VM
		// first, and it is taken back here, or sees the exit in
		// detachSandbox and destroys the VM itself.
		s.sandboxDetachMu.Lock()
		v, ok := s.sandboxDetached.Load(instance)
		mine := ok && v.(*detachedSandbox).act == act && s.sandboxDetached.CompareAndDelete(instance, v)
		s.sandboxDetachMu.Unlock()
		if mine {
			s.destroyDetached(context.Background(), v.(*detachedSandbox))
		}
	}()
}

// vmLost reports whether the session's VM process has exited by itself.
func (a *sandboxActivity) vmLost() bool {
	select {
	case <-a.vmEnded:
		return true
	default:
		return false
	}
}

// callErr is the answer to a call that failed. When it failed because the
// session's VM ended, it says so, and whether the guest had the request.
func (a *sandboxActivity) callErr(ctx context.Context, err error, sent bool) error {
	if status.Code(err) != codes.Unavailable || a.vmEnded == nil || errors.Is(err, errSandboxCallMovesStatus) {
		return err
	}
	a.mu.Lock()
	pausing := a.pausing
	a.mu.Unlock()
	if pausing {
		return err // A pause refused or cut the call.
	}
	wait := time.NewTimer(sandboxVMEndedWait)
	defer wait.Stop()
	select {
	case <-a.vmEnded:
		if sent {
			return errSandboxVMEndedMidCall
		}
		return errSandboxVMEnded
	case <-wait.C:
	case <-ctx.Done():
	}
	return err
}
