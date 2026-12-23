package api

import "time"

// Agent contexts (ADR-20261027090019, named by ADR-20261218233807 amendment
// 6): a declared bundle of sources and permissions that agentd resolves into
// immutable versions, and that builder microVMs turn into the read-only
// drives a run mounts. apid owns the declaration; agentd owns versions.

// Source kinds a context accepts. Dynamic kinds (gregale_app, database, s3,
// connection, mcp) and uploaded files arrive in later rollout steps.
const (
	AgentContextSourceGit     = "git"
	AgentContextSourceDeps    = "deps"
	AgentContextSourcePackage = "package"
)

// Refresh policies: push rebuilds when a tracked branch moves (rollout step
// 8); manual rebuilds only on request.
const (
	AgentContextRefreshPush   = "push"
	AgentContextRefreshManual = "manual"
)

// Version states (agentd writes them).
const (
	AgentContextVersionBuilding = "building"
	AgentContextVersionReady    = "ready"
	AgentContextVersionFailed   = "failed"
	AgentContextVersionRetired  = "retired"
)

// Build request states.
const (
	AgentContextBuildPending   = "pending"
	AgentContextBuildResolving = "resolving"
	AgentContextBuildResolved  = "resolved"
	AgentContextBuildFailed    = "failed"
)

// Build request reasons.
const (
	AgentContextBuildCreate = "create"
	AgentContextBuildUpdate = "update"
	AgentContextBuildManual = "manual"
	AgentContextBuildPush   = "push"
)

// AgentContextSource is one declared source. Name is a DNS label unique in
// the context. git takes Repository (owner/name), Ref (a branch or a full
// commit SHA), an optional Path inside the repository and an optional
// InstallationID (default: the account's most recent installation). deps
// takes Command, run in the builder VM over the git source named by In (the
// only git source when omitted), and the Lockfiles that key its image.
// package takes Package, a context package reference (name@N or name@live).
type AgentContextSource struct {
	Name           string   `json:"name"`
	Kind           string   `json:"kind"`
	Repository     string   `json:"repository,omitempty"`
	Ref            string   `json:"ref,omitempty"`
	Path           string   `json:"path,omitempty"`
	InstallationID int64    `json:"installation_id,omitempty"`
	Command        string   `json:"command,omitempty"`
	In             string   `json:"in,omitempty"`
	Lockfiles      []string `json:"lockfiles,omitempty"`
	Package        string   `json:"package,omitempty"`
}

// AgentContextPermissions are what a context grants a run. A context only
// narrows the agent version's policy, never widens it. Deliveries are
// patterns such as pr:agent/* or branch:agent/*.
type AgentContextPermissions struct {
	Deliveries []string `json:"deliveries,omitempty"`
}

// CreateAgentContextRequest declares a context. Refresh defaults to push.
type CreateAgentContextRequest struct {
	Name        string                  `json:"name"`
	Description string                  `json:"description,omitempty"`
	Sources     []AgentContextSource    `json:"sources"`
	Permissions AgentContextPermissions `json:"permissions"`
	Refresh     string                  `json:"refresh,omitempty"`
}

// PatchAgentContextRequest changes a context; omitted fields stay. Changing
// sources requests a build.
type PatchAgentContextRequest struct {
	Description *string                  `json:"description,omitempty"`
	Sources     *[]AgentContextSource    `json:"sources,omitempty"`
	Permissions *AgentContextPermissions `json:"permissions,omitempty"`
	Refresh     *string                  `json:"refresh,omitempty"`
}

// AgentContext is a declared context with its newest version and build.
type AgentContext struct {
	Name        string                    `json:"name"`
	Description string                    `json:"description"`
	Sources     []AgentContextSource      `json:"sources"`
	Permissions AgentContextPermissions   `json:"permissions"`
	Refresh     string                    `json:"refresh"`
	Latest      *AgentContextDriveVersion `json:"latest_version,omitempty"`
	LastBuild   *AgentContextBuild        `json:"last_build,omitempty"`
	CreatedAt   time.Time                 `json:"created_at"`
	UpdatedAt   time.Time                 `json:"updated_at"`
}

// AgentContextDriveList is GET /v1/agent-contexts.
type AgentContextDriveList struct {
	Contexts []AgentContext `json:"contexts"`
}

// AgentContextRevision is one source pinned in a version: a git source's
// commit or a package's exact version. deps sources carry their command and
// lockfiles; the lockfiles' digests are fixed by the commit they run over.
type AgentContextRevision struct {
	Source         string   `json:"source"`
	Kind           string   `json:"kind"`
	Repository     string   `json:"repository,omitempty"`
	Ref            string   `json:"ref,omitempty"`
	Commit         string   `json:"commit,omitempty"`
	Path           string   `json:"path,omitempty"`
	InstallationID int64    `json:"installation_id,omitempty"`
	Command        string   `json:"command,omitempty"`
	In             string   `json:"in,omitempty"`
	Lockfiles      []string `json:"lockfiles,omitempty"`
	Package        string   `json:"package,omitempty"`
	PackageVersion int      `json:"package_version,omitempty"`
}

// AgentContextDriveVersion is one immutable version of a context. Its digest
// covers the revisions, the deps recipe and the agent base image, so the same
// inputs always reuse one version. Image sizes stay zero until the build job
// (rollout step 3) publishes the images.
type AgentContextDriveVersion struct {
	Version     int                    `json:"version"`
	Digest      string                 `json:"digest"`
	Status      string                 `json:"status"`
	BaseImage   string                 `json:"base_image"`
	Revisions   []AgentContextRevision `json:"revisions"`
	SourceBytes int64                  `json:"source_image_bytes"`
	DepsBytes   int64                  `json:"deps_image_bytes"`
	// PackagesBytes is the size of the /context image built from the
	// version's package sources (ADR-20261218233807 §2); 0: none.
	PackagesBytes int64      `json:"packages_image_bytes,omitempty"`
	ErrorCode     string     `json:"error_code,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	ReadyAt       *time.Time `json:"ready_at,omitempty"`
}

// AgentContextDriveVersionList is GET /v1/agent-contexts/{name}/versions.
type AgentContextDriveVersionList struct {
	Versions []AgentContextDriveVersion `json:"versions"`
}

// AgentContextBuild is one request to resolve and build a context. Version
// is set once agentd resolved it; Reused says an existing version matched.
type AgentContextBuild struct {
	ID          string     `json:"id"`
	Reason      string     `json:"reason"`
	State       string     `json:"state"`
	Version     *int       `json:"version,omitempty"`
	Reused      bool       `json:"reused,omitempty"`
	ErrorCode   string     `json:"error_code,omitempty"`
	Error       string     `json:"error,omitempty"`
	RequestedAt time.Time  `json:"requested_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

// AgentContextBuildList is GET /v1/agent-contexts/{name}/builds.
type AgentContextBuildList struct {
	Builds []AgentContextBuild `json:"builds"`
}
