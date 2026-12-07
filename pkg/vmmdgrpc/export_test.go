package vmmdgrpc

import (
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// SessionActionCommand is the guest command an action runs in the session
// wake starts, or why it is refused.
func SessionActionCommand(a *vmmdpb.RunSandboxAction, wake fcvm.SandboxWakeRequest) ([]string, string) {
	argv, _, _, problem := sessionActionCommand(a, wake)
	return argv, problem
}

// DesktopPointerMove is the move vmmd runs before a mouse_down or mouse_up
// with a point.
var DesktopPointerMove = desktopPointerMove

// RecordOnArgs is the record-on command for a start's recording.
var RecordOnArgs = recordOnArgs

// RecorderCmd is the guest command that records a session.
var RecorderCmd = recorderCmd

// WithActionID adds --action-id to an action's command.
var WithActionID = withActionID

// WithSandboxUsageEvery shortens how often RunSandbox reports a session's
// usage, for tests.
func (s *Server) WithSandboxUsageEvery(d time.Duration) *Server {
	s.sandboxUsageEvery = d
	return s
}

// WithSandboxReattachGrace shortens how long a detached session VM waits
// for a reattach, for tests.
func (s *Server) WithSandboxReattachGrace(d time.Duration) *Server {
	s.sandboxReattachGrace = d
	return s
}
