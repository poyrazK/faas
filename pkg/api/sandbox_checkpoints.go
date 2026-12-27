package api

// Sandbox checkpoints (ADR-20261209094558 §1): a running session's memory
// and disk captured once, for any number of sessions to start from until
// the checkpoint is deleted.

import (
	"fmt"
	"net/http"
	"time"
)

// Checkpoint states.
const (
	SandboxCheckpointSaving = "saving"
	SandboxCheckpointReady  = "ready"
	SandboxCheckpointFailed = "failed"
)

// Checkpoint problem codes.
const (
	// CodeSandboxNotCheckpointable: the session is not running (ready or
	// frozen), or is a task or closing.
	CodeSandboxNotCheckpointable = "sandbox_not_checkpointable"
	// CodeSandboxCheckpointExists: the account has a checkpoint of that name.
	CodeSandboxCheckpointExists = "sandbox_checkpoint_exists"
	// CodeSandboxCheckpointNotFound: no such checkpoint, or a deleted one.
	CodeSandboxCheckpointNotFound = "sandbox_checkpoint_not_found"
	// CodeSandboxCheckpointNotReady: the checkpoint is still saving or failed.
	CodeSandboxCheckpointNotReady = "sandbox_checkpoint_not_ready"
)

// CreateSandboxCheckpointRequest is POST /v1/sandboxes/{id}/checkpoints.
type CreateSandboxCheckpointRequest struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
}

// StartSandboxCheckpointRequest is POST /v1/sandbox-checkpoints/{id}/start:
// Count sessions (1 to SandboxForkMax) from the checkpoint, of Kind
// (ephemeral unless asked), labelled Labels (the checkpoint's otherwise).
type StartSandboxCheckpointRequest struct {
	Count  int               `json:"count,omitempty"`
	Kind   string            `json:"kind,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
	// SnapshotOnExit is CreateSandboxRequest's, for each session.
	SnapshotOnExit bool `json:"snapshot_on_exit,omitempty"`
}

// StartSandboxCheckpointResponse lists the sessions a start queued, each
// with its session token.
type StartSandboxCheckpointResponse struct {
	Sessions []Sandbox `json:"sessions"`
}

// SandboxCheckpoint is one checkpoint.
type SandboxCheckpoint struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// State is saving (the capture is being taken or uploaded), ready or
	// failed; Error says why one failed.
	State           string                  `json:"state"`
	Error           *SandboxCheckpointError `json:"error,omitempty"`
	SourceSandboxID string                  `json:"source_sandbox_id"`
	Labels          map[string]string       `json:"labels,omitempty"`
	// StoredBytes is what the checkpoint keeps stored (its memory capture
	// and its volume backup's data), billed as sandbox storage.
	StoredBytes int64                  `json:"stored_bytes"`
	Shape       SandboxCheckpointShape `json:"shape"`
	CreatedAt   time.Time              `json:"created_at"`
	ReadyAt     *time.Time             `json:"ready_at,omitempty"`
	// DiskOnly: it holds the disk without the memory, so sessions started
	// from it boot fresh, and ExpiresAt is when it is deleted. Both are set
	// on an exit snapshot (ADR-20261227155200).
	DiskOnly  bool       `json:"disk_only,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// SandboxCheckpointShape is the source's shape: every session started from
// the checkpoint has it.
type SandboxCheckpointShape struct {
	Kind        string `json:"kind"`
	Preset      string `json:"preset"`
	Image       string `json:"image,omitempty"`
	RAMMB       int    `json:"ram_mb"`
	VCPU        int    `json:"vcpu,omitempty"`
	NetworkMode string `json:"network_mode"`
	VolumeGB    int    `json:"volume_gb,omitempty"`
	Browser     bool   `json:"browser,omitempty"`
	Docker      bool   `json:"docker,omitempty"`
}

// SandboxCheckpointError says why a checkpoint failed.
type SandboxCheckpointError struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// SandboxCheckpointList is GET /v1/sandbox-checkpoints, newest first.
type SandboxCheckpointList struct {
	Items []SandboxCheckpoint `json:"items"`
}

// ValidSandboxCheckpointName reports a checkpoint name: 1-63 lowercase
// letters, digits and inner hyphens, as a template's.
func ValidSandboxCheckpointName(name string) bool { return ValidSandboxTemplateName(name) }

// ErrSandboxCheckpointExists is a checkpoint naming one the account has.
func ErrSandboxCheckpointExists(name string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxCheckpointExists, "Sandbox checkpoint exists",
		fmt.Sprintf("the account already has a sandbox checkpoint named %q; delete it or pick another name", name))
}

// ErrSandboxCheckpointNotFound is a reference to no live checkpoint.
func ErrSandboxCheckpointNotFound(ref string) *Problem {
	return NewProblem(http.StatusNotFound, CodeSandboxCheckpointNotFound, "Sandbox checkpoint not found",
		fmt.Sprintf("the account has no sandbox checkpoint %q", ref))
}

// ErrSandboxCheckpointNotReady is a start from a checkpoint still saving or
// failed.
func ErrSandboxCheckpointNotReady(ref, state string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxCheckpointNotReady, "Sandbox checkpoint not ready",
		fmt.Sprintf("sandbox checkpoint %q is %s; sessions start from it once it is ready", ref, state))
}

// ErrSandboxNotCheckpointable is a checkpoint of a session that is not
// running, or is a task or closing.
func ErrSandboxNotCheckpointable() *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxNotCheckpointable, "Sandbox cannot be checkpointed",
		"only a running session (ready or frozen) is checkpointed; not a paused, starting or closing session, nor a task. Resume a paused session first")
}
