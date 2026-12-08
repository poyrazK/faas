package agents

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
)

// Exec sessions (ADR-20261207200000): gregale_sandbox drives a session with
// the browser's action rows, one exec kind per call. The session's first
// action lists its workspace once it is ready, which tells the agent what
// it booted with; that kind also marks the session as gregale_sandbox's
// (SandboxThread.Exec).

// ExecOpen is what a gregale_sandbox open asks for: what the session boots
// (one of a preset, the account's template or a public image; the first
// preset when none is named), its network mode, RAM and lifetime.
type ExecOpen struct {
	Preset    string
	Image     string
	Template  string
	Network   string
	RAMMB     int
	LifetimeS int
	// Credentials are brokered secret group values (ADR-20261208174206 §8).
	Credentials []api.SandboxCredential
}

// CreateExecSession admits a gregale_sandbox session for a tool call with
// its first action, a file_list of the workspace. A retried call finds the
// session its first try created.
func (s *Store) CreateExecSession(ctx context.Context, a SandboxAdmission, call SandboxTaskCall) (sb Sandbox, existing bool, err error) {
	if a.Browser || a.DesktopResolution != "" || a.Task != nil {
		return Sandbox{}, false, errors.New("create exec session: a browser, desktop or task session")
	}
	return s.createActionSession(ctx, a, api.SandboxExecActionFileList, SandboxActionArgs{Exec: &api.SandboxExecAction{}}, call)
}
