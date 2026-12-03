package api

// An ephemeral sandbox session's drive1 is its workspace, sparse-extended to
// SandboxWorkspaceMaxMB on the node's disk (ADR-20261027090013 amendment "workspace disk").
// Nothing reserves that space: vmmd refuses a new session for capacity while
// the filesystem holding its drive1 has less than the operator's
// sandbox_node_min_free_disk_gb free, so schedd places it elsewhere or
// later. 0 turns the floor off. The default is twice the largest workspace
// (Scale's 10 GB), low enough for small dev and test hosts.
const (
	SandboxNodeMinFreeDiskGBDefault = 20
	SandboxNodeMinFreeDiskGBMax     = 10_000
)

// ValidSandboxNodeMinFreeDiskGB reports whether gb is a floor vmmd accepts.
func ValidSandboxNodeMinFreeDiskGB(gb int) bool {
	return gb >= 0 && gb <= SandboxNodeMinFreeDiskGBMax
}
