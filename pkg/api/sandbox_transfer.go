package api

// SandboxTransferRequest is POST /v1/sandboxes/{id}/files:transfer
// (ADR-20261218140941 amendment 20): bring the file changes of another
// session into this one. Paths are inside /workspace.
type SandboxTransferRequest struct {
	From SandboxTransferSource `json:"from"`
	// Path is the directory to change; the source's when empty.
	Path string `json:"path,omitempty"`
	// OnConflict decides a path changed in both: fail (default), from or to.
	OnConflict string `json:"on_conflict,omitempty"`
	// Only takes just these files and directories.
	Only         []SandboxTransferPath `json:"only,omitempty"`
	AllowDeletes bool                  `json:"allow_deletes,omitempty"`
	NoMerge      bool                  `json:"no_merge,omitempty"`
	DryRun       bool                  `json:"dry_run,omitempty"`
}

// SandboxTransferSource is the session whose changes to take, with its own
// session token.
type SandboxTransferSource struct {
	SandboxID string `json:"sandbox_id"`
	Token     string `json:"token"`
	Path      string `json:"path,omitempty"`
}

// SandboxTransferPath is one path to take; Version, when set, stops the
// transfer if the source changed the file since.
type SandboxTransferPath struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
}
