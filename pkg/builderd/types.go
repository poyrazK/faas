// Package builderd — driver-agnostic types shared between the metal
// implementation (vm_metal.go, //go:build metal) and the orchestrator
// (builderd.go, no tag). Splitting these out avoids the orchestrator
// referring to types that aren't visible in non-metal builds.

package builderd

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// VM is the small builder-VM surface the orchestrator consumes.
// The metal implementation lives in vm_metal.go; the non-metal stub in vm_stub.go.
type VM interface {
	Spawn(ctx context.Context, req VMRequest) (BuildHandle, error)
	WaitForCompletion(ctx context.Context, h BuildHandle) (BuildOutcome, error)
	// Cancel interrupts the VM without taking over export and cleanup from
	// WaitForCompletion. Notifications trigger it promptly; the orchestrator
	// also polls the durable claim while waiting and retries failed stops.
	Cancel(ctx context.Context, buildID string) error
}

// EnvironmentLogVM is an optional live diagnostic transport; older owners
// retain completed-build tail diagnostics.
type EnvironmentLogVM interface {
	StreamEnvironmentBuildLogs(context.Context, BuildHandle, func(string, bool) error) error
}

// WarmVM is the optional transport capability for the guaranteed builder
// slot. Keeping it separate from VM preserves the cold-build fallback for
// older vmmd nodes and for unit-test fakes during a rolling deployment.
type WarmVM interface {
	VM
	FirecrackerVersion(ctx context.Context) (string, error)
	RestoreWarmBuilder(ctx context.Context, req VMRequest, snapshot WarmSnapshot) (BuildHandle, error)
	WaitForWarmCompletion(ctx context.Context, h BuildHandle) (BuildOutcome, WarmSnapshot, error)
	DeleteWarmSnapshot(ctx context.Context, snapshot WarmSnapshot) error
}

// BuildConsoleVM is the optional capability to follow a running builder's
// console. builderd reads BuildKit's step lines from it while the build runs,
// so a deploy shows "[3/12] RUN mvn package" instead of going quiet until the
// VM exits (retail-store feedback A3, 2026-11-17). FollowBuildConsole calls
// line for each console line, oldest first, until the VM's console closes or
// ctx ends. Its error only costs the live steps; the build is unaffected.
type BuildConsoleVM interface {
	FollowBuildConsole(ctx context.Context, h BuildHandle, line func(string)) error
}

// DeferredCacheVM is the optional capability behind DeferCacheExport
// (ADR-20261029171525). When WaitForCompletion reports
// BuildOutcome.DependencyCacheDeferred, it has kept the build drive, and the
// orchestrator passes the handle to exactly one of these methods.
type DeferredCacheVM interface {
	VM
	// ExportDeferredCache boots a second VM on the kept drive, waits for it to
	// export only the dependency cache, and publishes that cache. The drive is
	// removed on every path. An error costs only the next build's cache. The
	// outcome carries the run's log tail whenever the VM wrote a result.
	ExportDeferredCache(ctx context.Context, h BuildHandle) (BuildOutcome, error)
	// DiscardDeferredCache removes the kept drive without exporting.
	DiscardDeferredCache(h BuildHandle)
}

// DeferredCacheInstanceSuffix names the second VM of a deferred cache
// export: instance "build-<id>-cache". Cancel(buildID + suffix) stops it.
const DeferredCacheInstanceSuffix = "-cache"

// DeferredCacheSpec is what a deferred cache export's second VM boots with:
// the build's manifest and plan.
type DeferredCacheSpec struct {
	Manifest api.BuildManifest
	Plan     string
}

// VMRequest is the input to a builder VM spawn. The orchestrator at
// builderd.go::ProcessOne populates this from a queued Build row.
type VMRequest struct {
	// Borrowed runs the builder on a borrowed builder slot, in
	// faas-borrowed.slice (ADR-20261118154632).
	Borrowed bool
	// SliceShared reports whether this build has shared faas-cp-build.slice
	// with another builder since its slot was granted. The slice's oom_kill
	// counter then cannot say whose VM was killed, so only the VM's own exit
	// status classifies an OOM (ADR-20261118154632 amendment 1). nil means
	// never shared.
	SliceShared           func() bool `json:"-"`
	BuildDependencyDigest string      `json:"build_dependency_digest,omitempty"`
	PublicBuildURLs       map[string]string
	DockerfileBuild       *api.DockerfileBuildOptions // Compose build.args/target (ADR-20261019142544)
	FunctionImage         *api.FunctionImage          // what a function adds to its runtime base (ADR-20261225170000)
	GoCommand             string                      // cmd/<name> a Go module build compiles (ADR-20261025134512)
	// BuildSecrets is the ciphertext of the app secrets the build mounts
	// (ADR-20261022185329); vmmd opens it into the builder VM.
	BuildSecrets []SealedBuildSecret
	BuildID      string
	TenantID     string
	DeploymentID string
	SourcePath   string // tarball or dockerfile source on disk
	// ServiceContextArchives are host paths of the service:<name> context
	// images (ADR-20261209221722) by context index; the drive stages each at
	// api.DockerfileBuildServiceContextArchive.
	ServiceContextArchives map[int]string
	SourceSHA256           string // digest already verified by the orchestrator
	SourceRoot             string // repository-relative build root inside the archive; empty = archive root
	DockerfilePath         string // relative to SourceRoot; empty selects Dockerfile
	Framework              Framework
	Runtime                string // app runtime id (node22, python312, go124-alpine, ...)
	RuntimeBaseRef         string // resolved OCI ref used by Railpack for this build
	IssueSourceMaps        *api.IssueSourceMapBuildConfig
	Function               bool // handler build; allows markerless Node/Python sources
	SharedRuntime          bool // container app built on a shared runner base (H10-140)
	NextStandalone         bool // build Next.js apps with standalone output (ADR-20261124160000)
	// NextDeploymentID is the ID a Next.js build stamps on its own requests,
	// or "" for none (ADR-20261225160000).
	NextDeploymentID string
	// NodeTrace lists the node_modules files a Node app's StartCommand
	// (the app's own, "" for Railpack's) and ReleaseCommand load
	// (ADR-20261130205742).
	NodeTrace      bool
	StartCommand   string
	ReleaseCommand string
	// DevWatchCommand builds a watch-mode developer image (ADR-1170).
	DevWatchCommand string
	// DevWatchHost is the developer app's public hostname for that image.
	DevWatchHost string
	// DependencyCacheKey is a platform-derived, tenant-scoped digest. Empty
	// keeps the builder fully ephemeral; developer sessions set it so matching
	// BuildKit layers can cross otherwise-isolated builder VM lifetimes.
	DependencyCacheKey string
	BypassBuildCache   bool
	// DependencyCacheSeedKey names the account's cache family
	// (dependencyCacheFamilyKey). When DependencyCacheKey has no cache yet,
	// the build starts from the family's latest published cache instead of
	// cold; it still publishes only to DependencyCacheKey. Empty for builds
	// with build secrets or registry credentials.
	DependencyCacheSeedKey string
	LogPath                string // build log appended by the VM
	RAMMB                  int    // from the plan's BuildVMRAMMB (spec §1, §4.5)
	TimeoutSec             int    // wall-clock build budget (0 ⇒ pkg/api/limits.go default)
	// Plan is the owning account's plan tier. vmmd validates it on
	// CreateColdBoot (issue #301 / ADR-043) and routes the builder VM
	// into the per-plan cgroup sub-slice. Empty = legacy path that
	// vmmd now rejects; the orchestrator always populates it.
	Plan string
	// KeepWarm asks the guest to remain in a host-controlled wait state after
	// a successful build so vmmd can capture a reusable builder snapshot.
	// The guaranteed-slot orchestrator sets it only after the vmmd warm
	// transport capability has been confirmed.
	KeepWarm bool
	// LayerCompression is the build manifest's LayerCompression: "" for
	// BuildKit's gzip or api.BuildLayerCompressionZstd.
	LayerCompression string
	// BuildKitSnapshotter is the build manifest's BuildKitSnapshotter.
	BuildKitSnapshotter string
	// CompilerCache asks the guest to keep the app's compiler output beside
	// its dependency cache (ADR-20270102110000).
	CompilerCache bool
	// DeferCacheExport asks the guest to export the dependency cache after the
	// image handoff, from a second VM (DeferredCacheVM).
	DeferCacheExport bool
	// WarmScopeKey identifies the app/runtime scope allowed to reuse a warm
	// builder drive. It is host metadata and is never written into the guest.
	WarmScopeKey string
	// RegistryCredentials are the app's sealed registry credentials a
	// Dockerfile build pulls its base images with (ADR-20261026091500);
	// vmmd opens them into the builder VM's Docker config.
	RegistryCredentials []SealedRegistryCredential
	// BuildKitSeedOnly marks the run that creates the node's BuildKit seed
	// (ADR-20261030122204): Spawn gives it an empty drive2, and the caller
	// keeps that drive as the seed when the run succeeds.
	BuildKitSeedOnly bool
}

// VMResult is the legacy single-step result — kept for backwards compat
// with the cache-hit path (no VM spawn). New code uses BuildOutcome.
type VMResult struct {
	LayerPath string
	Bytes     int64
	ExitCode  int
	LogBytes  int64
}

// BuildHandle is what Spawn returns; it's the caller's handle into a running
// (or recently-running) builder VM. Always pair with WaitForCompletion.
type BuildHandle struct {
	Instance                string    // "build-<BuildID>" — the vmmd instance name
	HostDrive1              string    // host-side 28 GiB tmp file (cleaned up by WaitForCompletion)
	ExportDir               string    // host dir vmmd copies build-done.json + /build/out/* into
	BuildID                 string    // echoes req.BuildID
	TimeoutSec              int       // wall-clock budget the caller selected
	StartedAt               time.Time // when Spawn returned; for log lines / metrics
	DependencyCacheKey      string    // cache generation to publish after success
	DependencyCacheSeedKey  string    // cache family to record DependencyCacheKey under after publish
	DependencyCacheRestored bool      // a prior BuildKit cache was staged into drive1
	WarmScopeKey            string    // scope bound to a retained warm drive
	// BuilderSliceOOMKillsAtStart snapshots the parent builder slice's
	// cumulative oom_kill counter before vmmd starts this operation. While
	// this build is the slice's only builder (SliceShared reports false), a
	// later delta belongs to it and can be reported even when Firecracker dies
	// before writing build-done.json.
	BuilderSliceOOMKillsAtStart uint64
	BuilderSliceOOMCounterValid bool
	// SliceShared is VMRequest.SliceShared.
	SliceShared func() bool `json:"-"`
	// Borrowed is a builder on a borrowed slot (ADR-20261118154632). It runs
	// outside faas-cp-build.slice, so that slice's oom_kill counter says
	// nothing about it.
	Borrowed bool
	// DeferredCache is set when the build's manifest asked the guest to defer
	// its dependency-cache export.
	DeferredCache *DeferredCacheSpec
	// HostSeedDrive is the build's drive2: its copy of the node's BuildKit
	// seed, or the empty drive of a seed run. WaitForCompletion removes a
	// copy; a seed run's caller installs or removes its drive.
	HostSeedDrive string
	// SeedOnly marks a seed run.
	SeedOnly bool
}

// BuildOutcome is what WaitForCompletion returns. The orchestrator at
// builderd.go::ProcessOne turns this into a deployable RootfsPath on success
// or a marked-failed build row on failure. Named BuildOutcome to avoid
// clashing with the orchestrator's BuildResult (whole-ProcessOne return).
type BuildOutcome struct {
	// PreemptedForTenants: vmmd destroyed this borrowed builder because
	// tenants needed its memory (ADR-20261118154632).
	PreemptedForTenants   bool
	BuildDependencyDigest string `json:"build_dependency_digest,omitempty"`
	PublicBuildURLsSHA256 string
	DockerfileBuildSHA256 string
	GoCommand             string // the Go command the guest built; empty from older guests
	FunctionImageSHA256   string // the function image the guest built; empty from older guests
	BuildID               string // echoes handle.BuildID
	InstanceID            string // echoes handle.Instance
	// ExportDir is the node-local handoff directory. imaged leases image.tar
	// while publishing; BuildExportSweepLoop removes it after the durable
	// deployment reference is released or the bounded recovery window expires.
	ExportDir    string
	OCIImage     string // absolute path to the produced OCI tarball
	LogTailBytes int64  // bytes guest-init wrote to build-done.json's `log_tail`
	LogTail      string // bounded guest/Railpack output recovered from build-done.json
	ExitCode     int    // the in-VM build's exit code (0 = success)
	FailureClass string // mirrors builderd's FailureClass table; "" on success
	// FailureCode is the RFC 7807 stable code guest-init stamped on
	// BuildDone.FailureCode (app_arch_mismatch / dep_install_failed).
	// Error-explanations cluster (spec §6.4 amendment 1): empty on
	// legacy builds; populated when guest-init could identify the
	// root cause at exit time. The orchestrator's ProcessOne
	// stamps this on the deployment row via SetDeploymentFailedEx
	// so the customer sees hint/why/fix from pkg/whycopy.
	FailureCode string
	// FailurePkg is the package manager discriminator for
	// dep_install_failed (npm / pip / go / cargo). Empty for
	// every other code; the orchestrator templates this into
	// the whycopy Observed renderer's Fix field.
	FailurePkg string
	// Toolchain versions are reported by guest-init from the binaries that
	// actually ran inside the builder VM.
	BuildkitVer string
	RailpackVer string
	// DevPatch is guest-init's ADR-740 source map for a successful build.
	DevPatch *api.DevPatchSourceMap
	// SharedRuntime is guest-init's shared-runtime classification of a
	// successful Node app build (H10-140). Informational for now.
	SharedRuntime *api.SharedRuntimeVerdict
	// Dependency-cache publication is best-effort and never changes the build
	// result. The orchestrator surfaces a warning when the next sync will be cold.
	DependencyCacheStored     bool
	DependencyCacheStoreError string
	// DependencyCacheSharedBytes: bytes of the stored cache that link to
	// shared platform layers instead of being its own (ADR-20261031103801).
	DependencyCacheSharedBytes int64
	// DependencyCacheUnchanged: the guest kept the imported cache because
	// the build's plan and install inputs matched it, so nothing was stored.
	DependencyCacheUnchanged bool
	// DependencyCacheDeferred: the guest exported only the image, and the
	// driver kept the drive for DeferredCacheVM.ExportDeferredCache.
	DependencyCacheDeferred bool
	// Timings is where the build spent its time in the builder VM, as the
	// guest reported it; nil from older guests.
	Timings *api.BuildTimings
	// WarmSnapshotError reports a non-fatal cache-capture failure. The build
	// artifact remains authoritative and can still complete successfully.
	WarmSnapshotError string
	// BuilderSliceOOMKills is the parent faas-cp-build.slice oom_kill delta
	// observed while this build was the slice's only builder.
	BuilderSliceOOMKills uint64
	// BuildKitSeeded reports that BuildKit ran on the seeded drive2
	// (api.BuildDone.BuildKitSeeded).
	BuildKitSeeded bool
}
