package api

// adr: 20261227155200 — exit snapshots: an ephemeral session's disk, saved
// as a checkpoint when the session ends.

// States of SandboxExitSnapshot.
const (
	// SandboxExitSnapshotPending: the session has not ended.
	SandboxExitSnapshotPending = "pending"
	// SandboxExitSnapshotSaved: CheckpointID holds the disk. The checkpoint
	// itself is saving until its upload finishes, then ready.
	SandboxExitSnapshotSaved = "saved"
	// SandboxExitSnapshotFailed: the session ended without one; Error says
	// why.
	SandboxExitSnapshotFailed = "failed"
)

// Codes of SandboxExitSnapshot.Error.
const (
	SandboxExitSnapshotCheckpointLimit = "checkpoint_limit"
	SandboxExitSnapshotNameTaken       = "checkpoint_exists"
	SandboxExitSnapshotGuestNotSynced  = "guest_not_synced"
	SandboxExitSnapshotCaptureFailed   = "capture_failed"
	SandboxExitSnapshotUnsupportedNode = "unsupported_node"
	SandboxExitSnapshotEndedByPlatform = "ended_by_platform"
	SandboxExitSnapshotNotCaptured     = "not_captured"
)

// sandboxExitSnapshotMessages explain the codes to customers.
var sandboxExitSnapshotMessages = map[string]string{
	SandboxExitSnapshotCheckpointLimit: "the account is at its plan's checkpoint limit; delete checkpoints you no longer need",
	SandboxExitSnapshotNameTaken:       "a checkpoint already has the exit snapshot's name",
	SandboxExitSnapshotGuestNotSynced:  "the sandbox did not write its files to disk in time",
	SandboxExitSnapshotCaptureFailed:   "the sandbox's disk could not be captured",
	SandboxExitSnapshotUnsupportedNode: "the sandbox's node cannot save a disk without its memory yet",
	SandboxExitSnapshotEndedByPlatform: "Gregale ended the sandbox, so its files were not kept",
	SandboxExitSnapshotNotCaptured:     "the sandbox's VM was gone before its disk was captured",
}

// SandboxExitSnapshot is what became of a session's snapshot_on_exit.
type SandboxExitSnapshot struct {
	State        string                  `json:"state"`
	CheckpointID string                  `json:"checkpoint_id,omitempty"`
	Error        *SandboxCheckpointError `json:"error,omitempty"`
}

// NewSandboxExitSnapshot is the view of a session that asked for an exit
// snapshot: its checkpoint and error as stored, and whether it has ended. An
// ended session with neither lost its VM before anything was captured.
func NewSandboxExitSnapshot(checkpointID, code string, ended bool) *SandboxExitSnapshot {
	switch {
	case checkpointID != "":
		return &SandboxExitSnapshot{State: SandboxExitSnapshotSaved, CheckpointID: checkpointID}
	case code == "" && !ended:
		return &SandboxExitSnapshot{State: SandboxExitSnapshotPending}
	case code == "":
		code = SandboxExitSnapshotNotCaptured
	}
	return &SandboxExitSnapshot{State: SandboxExitSnapshotFailed,
		Error: &SandboxCheckpointError{Code: code, Message: sandboxExitSnapshotMessages[code]}}
}
