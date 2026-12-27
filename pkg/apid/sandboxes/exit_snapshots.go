package sandboxes

import (
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261227155200 — exit snapshots.

// exitSnapshotAllowed checks that the account may save a session's disk when
// it ends: the switch, checkpoints for the account, and a plan with them.
func (h *Handler) exitSnapshotAllowed(acct state.Account) *api.Problem {
	switch {
	case !h.ExitSnapshots || !h.Persistent || !h.Checkpoints:
		return api.ErrSandboxUnsupported("snapshot_on_exit", "saving a sandbox's files when it ends is not available on this platform yet")
	case !h.capabilityOn(acct, checkpointsCapability):
		return api.ErrSandboxUnsupported("snapshot_on_exit", "saving a sandbox's files when it ends is not available to this account yet")
	case api.SandboxCheckpointsMax[acct.Plan.PlanIndex()] == 0:
		return api.ErrAgentLimit(acct.Plan, "SandboxCheckpointsMax", 0, 1)
	}
	return nil
}

// validExitSnapshot records snapshot_on_exit on a new session. Persistent
// sessions and named volumes keep their files already, and a session with an
// identity is never copied.
func (h *Handler) validExitSnapshot(acct state.Account, a *agentstore.SandboxAdmission, in api.CreateSandboxRequest) *api.Problem {
	if !in.SnapshotOnExit {
		return nil
	}
	if prob := h.exitSnapshotAllowed(acct); prob != nil {
		return prob
	}
	switch {
	case a.Kind == api.SandboxKindPersistent:
		return api.ErrValidation("snapshot_on_exit is for ephemeral sessions; a persistent one keeps its files while it is paused")
	case len(in.Volumes) > 0 || a.VolumeGB > 0:
		return api.ErrValidation("snapshot_on_exit cannot go with volumes, which keep their own data")
	case in.Identity != "":
		return api.ErrSandboxUnsupported("identity", "a session with an identity cannot be saved when it ends; use one without")
	}
	a.ExitSnapshot = true
	return nil
}

// checkpointExitSnapshot is validExitSnapshot for a session started from a
// checkpoint, whose shape is the checkpoint's.
func (h *Handler) checkpointExitSnapshot(acct state.Account, k agentstore.SandboxCheckpoint, body api.StartSandboxCheckpointRequest,
	a *agentstore.SandboxCheckpointStart) *api.Problem {
	if !body.SnapshotOnExit {
		return nil
	}
	if prob := h.exitSnapshotAllowed(acct); prob != nil {
		return prob
	}
	switch {
	case a.Kind == api.SandboxKindPersistent:
		return api.ErrValidation("snapshot_on_exit is for ephemeral sessions; a persistent one keeps its files while it is paused")
	case k.VolumeGB > 0:
		return api.ErrValidation("snapshot_on_exit cannot go with a checkpoint that has a workspace volume")
	}
	a.ExitSnapshot = true
	return nil
}
