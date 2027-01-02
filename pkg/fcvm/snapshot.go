package fcvm

import (
	"context"
	"github.com/onebox-faas/faas/pkg/runtimeadmission"
	"github.com/onebox-faas/faas/pkg/storage"
)

// FAAS_BASE_IMAGE_VERSION is the per-image-version stamp the
// h2c-capable base rootfs image is published under. Mirrors
// Snapshot.FCVersion (ADR-005) but for the wire-protocol-capable
// base image rather than Firecracker itself.
//
// Apps adopting app_protocol ∈ {http2, grpc} must adopt this version
// of the base image (the H2C-capable runner listener — stdlib
// srv.Protocols.SetUnencryptedHTTP2(true) — is part of the image);
// apps staying on app_protocol=http1 ride the unchanged H1+chunked
// bridge path and are unaffected.
//
// The imaged F3 sweep in pkg/imaged/handler.go::MarkAppProtocolSnapshotsStale
// (ADR-127 §D1) flips every non-stale snapshot whose deployment's
// app.app_protocol ∈ {http2, grpc} when this constant is bumped.
// Lazy re-snapshot per ADR-005 handles the cold-boot spike
// transparently.
//
// Version history:
//   - v1 (2026-08-23): initial value post PR #1050 (ADR-126).
const FAAS_BASE_IMAGE_VERSION = "v1"

// Snapshot park/wake (ADR-005). A snapshot is a *cache*, never the truth:
// Firecracker only guarantees a snapshot loads on the exact version that made it,
// so every snapshot is pinned to its `fc_version`. On a Firecracker upgrade all
// snapshots go stale and apps lazily re-snapshot via cold boot. Therefore wake
// must NEVER depend on a snapshot existing — cold boot from rootfs always works
// and is the fallback for a missing, stale, or version-mismatched snapshot.

// Snapshot is the metadata for one parked deployment's snapshot (mirrors the
// `snapshots` table, spec §5). StorageKey is the canonical key the mem and
// vmstate blobs live under in the StorageBackend; vmmd resolves it to local
// staging paths before loading. After #96 slice 3, this struct no longer
// carries per-instance local paths — those are vmmd-internal concerns
// populated from Storage.Get and never leave the daemon.
type Snapshot struct {
	DeploymentID string
	FCVersion    string // the Firecracker version that made it; load only on a match
	VMStatePath  string // vmstate file (caller-supplied legacy field; survives until #91 follow-up)
	// StorageKey (issue #96 / ADR-025 axis 2) is the canonical key the
	// mem blob lives under in the StorageBackend. Required since #96
	// slice 3 (F-1 contract on CreateSnapshot).
	StorageKey string
	// VMStateStorageKey (issue #121 / ADR-025 axis 2 slice 4) is the
	// canonical key the vmstate blob lives under when the new
	// StorageBackend carrier is used. The legacy single-box / default
	// path uses VMStatePath instead (a vmmd-internal host file); the
	// remote path populates this instead and leaves VMStatePath empty.
	// Mutually inclusive — both may be set when the caller populated
	// both proto fields — but VMStateStorageKey is the authoritative
	// locator when non-empty (Usable() honours both, Manager picks
	// accordingly).
	VMStateStorageKey string
	MemBytes          int64
	Stale             bool // set true on FC upgrade or a failed restore
	// Networkless is true only for snapshots of a guest without a network
	// device, such as the execution runtime catalog's plain templates. Ordinary app snapshots must never be selected by the
	// dedicated execution restore path.
	Networkless bool
	// CaptureID and SealedKey mark an ADR-733 sealed crash capture; the
	// Manager opens the key and sets Storage before restoring.
	CaptureID string
	SealedKey []byte
	// SealedCache marks a sealed park or warm snapshot (ADR-20261110210000
	// slice 3d-3) rather than a crash capture: it is cache, so a key that
	// cannot be opened or a failed restore cold boots (ADR-005).
	SealedCache bool
	// Storage, when set, carries a sealed crash capture's objects
	// (ADR-733): the backing identity is verified and the capture restored
	// through it instead of the shared store.
	Storage storage.StorageBackend
}

// Usable reports whether snap can be loaded by the given running Firecracker
// version: it must be non-nil, not stale, have a mem storage key + at least
// one vmstate locator (path OR storage key), and match the version.
// ADR-005 + #121: cold-boot fallback always works, so a snap with no
// vmstate locator at all is not "usable" but also not a fault here —
// Manager.Wake treats it as cold-boot.
func (snap *Snapshot) Usable(currentFCVersion string) bool {
	if snap == nil || snap.Stale {
		return false
	}
	// Mem F-1 contract: StorageKey required since #96 slice 3.
	if snap.StorageKey == "" {
		return false
	}
	// Vmstate via either locator (legacy host path or new
	// StorageBackend key). Default-local single-box keeps the host
	// path branch bit-for-bit; remote nodes use the storage key.
	if snap.VMStateStorageKey == "" && snap.VMStatePath == "" {
		return false
	}
	return snap.FCVersion == currentFCVersion
}

// WakeMethod is how an instance was (or will be) brought up.
type WakeMethod int

const (
	// WakeColdBoot boots from rootfs (the always-works path, ADR-005).
	WakeColdBoot WakeMethod = iota
	// WakeRestore loads a snapshot (the fast path, ~150–300 ms).
	WakeRestore
)

func (w WakeMethod) String() string {
	if w == WakeRestore {
		return "restore"
	}
	return "cold_boot"
}

// PlanWake picks the wake method: restore iff the snapshot is usable on the
// current Firecracker version, else cold boot. This is the WAKING branch of the
// state machine (spec §6.1).
func PlanWake(snap *Snapshot, currentFCVersion string) WakeMethod {
	if snap.Usable(currentFCVersion) {
		return WakeRestore
	}
	return WakeColdBoot
}

// RestoreSpec locates the snapshot files to load into a fresh netns and the
// images the restored VM still references (spec §4.4).
//
// Drive paths + Kernel are required because Park→Kill removes the entire
// chroot (it lives on tmpfs — see vmm.Kill). The snapshot itself records the
// chroot-relative basename of every backing file, so on Restore we must
// re-stage the kernel and the drives under the same basenames in the new
// chroot before loading the snapshot. Without this the snapshot's recorded
// drive path resolves to a file that no longer exists and Firecracker 400s
// with "Error manipulating the backing file: No such file or directory".
//
// VsockDevice is the same device BuildColdBootConfig attaches on the cold-boot
// path; the VMM PUTs /vsock after /snapshot/load and dials it to fire the
// guest's post-restore resume hook (spec §4.8, §11 V6, ADR-022). nil is
// tolerated (test seam) but production always sets it.
//
// #96 (ADR-025 axis 2) — StorageKey is the canonical key the mem blob
// lives under in the StorageBackend. The VMM resolves it via Storage.Get
// into a tmp file whose absolute path is then used as the FC restore
// source. The local driver on the production box maps "snap/" to
// /srv/fc/snap and the resolution is essentially a stat; the OCI driver
// streams the bytes over HTTP.
//
// #121 (ADR-025 axis 2 slice 4) — VMStateStorageKey is the canonical key
// the vmstate blob lives under when the new StorageBackend carrier is
// used. When non-empty, the VMM resolves it via Storage.Get into a tmp
// file used as the FC restore source for vmstate specifically, leaving
// the legacy VMStatePath branch untouched. Default-local single-box
// always sends the empty value so the host-path behaviour is preserved.
type RestoreSpec struct {
	// Only RestoreSnapshotVerified can attach protected catalog inputs. This
	// private carrier is not a wire capability or a measured restore receipt.
	verifiedSnapshot *verifiedSnapshotRestore
	VMStatePath      string
	Tap              string
	// Issue #96 / ADR-025 axis 2 (PR #116): KernelKey / BaseKey /
	// LayerKey are the StorageBackend keys that the restore path
	// materializes via Storage.Get before re-staging as basenames
	// under the new jail chroot (the previous chroot was erased by
	// Park→Kill). Names changed from *Path → *Key to match the new
	// semantics; type stays string so call sites only need a name
	// update.
	KernelKey string
	BaseKey   string
	LayerKey  string
	// VCPUs is the guest vCPU count the wake asked for (ADR-20261101160231).
	// Firecracker restores the count the snapshot was captured with, so a
	// restore that comes up with another count is refused and the wake
	// cold-boots. Zero skips the check.
	VCPUs       int
	VsockDevice *VsockDevice
	// Workloads (issue #463 / ADR-069 / PR-B) is the per-workload
	// drive set, mirroring ColdBootSpec.Workloads. Restore
	// materializes each entry's StorageKey via Storage.Get and
	// re-stages the ext4s as basenames under the new chroot
	// before the FC snapshot-load. Empty = legacy single-
	// workload path (LayerKey above). Additive per ADR-016.
	Workloads []WorkloadSpec
	// SecretsEnvJSON and APIEnvJSON are the already-prepared runtime env
	// files. Restore stages them before /snapshot/load so the resumed guest
	// sees the same container contract as a cold boot.
	SecretsEnvJSON []byte
	APIEnvJSON     []byte
	// ServiceDiscoveryIP refreshes the guest resolver before snapshot load so
	// a VM restored on another compute node uses that node's bridge address.
	ServiceDiscoveryIP string
	// Networkless is the restore counterpart of ColdBootSpec.Networkless. The
	// snapshot must have been captured from an execution-shaped guest; the
	// manager never permits an ordinary app wake to select this path.
	Networkless bool
	// StorageKey is the prefix-matched key under which the mem blob lives
	// (e.g. "snap/<deploymentID>/mem"). Restore resolves it via
	// Storage.Get into a tmp file used as the FC restore source.
	StorageKey string
	// VMStateStorageKey (issue #121 / ADR-025 axis 2 slice 4) is the
	// prefix-matched key under which the vmstate blob lives
	// (e.g. "snap/<deploymentID>/vmstate"). When non-empty, Restore
	// resolves it via Storage.Get into a tmp file used as the FC
	// restore source for vmstate specifically. When empty, Restore
	// falls back to VMStatePath (default-local behaviour).
	VMStateStorageKey string
	// HealthcheckPath is the HTTP readiness path. Empty preserves the
	// legacy TCP probe unless HealthcheckGRPC selects the standard gRPC
	// health.v1 Check action. Both probe types target <HostIP>:8080.
	// Forwarded from WakeRequest by Manager.bringUp.
	HealthcheckPath string
	// ProbeHost (ADR-20261119140000) is the Host header readiness GETs
	// send; empty sends the instance address.
	ProbeHost string
	// HealthcheckGRPC selects standard gRPC health.v1 Check readiness. An
	// empty service checks overall server health.
	HealthcheckGRPC        bool
	HealthcheckGRPCService string
	// ImageHealthcheckRequired requires a fresh guest command check before readiness (ADR-683).
	ImageHealthcheckRequired bool
	// StartupDeadlineS is the per-app readiness budget. 0 means use the
	// vmmd default, preserving restores from pre-M3 callers.
	StartupDeadlineS int
	// SkipReady is set for builder and networkless execution restores. These
	// guests do not expose the application HTTP readiness port; builders use a
	// build handoff and executions use the vsock protocol. App restores keep
	// the normal probe.
	SkipReady bool
	// EphemeralWritable is set for warm builder restores. The retained builder
	// drive is already isolated to one slot, so the VMM may link or bind it
	// directly into the new jail. App restores keep the copy-on-write path.
	EphemeralWritable bool
	// KeepPaused asks the VMM to leave the restored guest paused. This is the
	// vmmd half of the provisioned warm-pool contract: the VM remains resident
	// for a later in-place resume and must not run guest-init yet.
	KeepPaused bool
	// Prepare (ADR-192) carries the Manager.Wake phase durations that ran
	// before Restore was entered, so the wake.restore_breakdown event can
	// attribute the whole vmmd window rather than only the JailerVMM part.
	Prepare WakePrepareTimings
	// AgentInput and InputKey are the restore counterparts of
	// ColdBootSpec's: an agent run VM's input drive, staged at its fixed
	// capacity so it matches the drive the snapshot was captured with.
	AgentInput bool
	InputKey   string
	// SandboxVolume is the restore counterpart of ColdBootSpec's: the
	// session's workspace volume, bound in under the name its capture
	// recorded.
	SandboxVolume string
	// SandboxNamedVolumes are the restore counterpart of ColdBootSpec's: a
	// fork's or checkpoint's read-only versions, or a resume's drives with
	// its writer's volume, staged under the jail names the capture recorded
	// (ADR-20261209094558 §2.5).
	SandboxNamedVolumes []SandboxNamedVolumeDrive
	// SandboxLayerBytes is the restore counterpart of ColdBootSpec's: the
	// staged drive1 is sparse-extended to it before the load.
	SandboxLayerBytes int64
	// bootGrownLayer refuses a snapshot whose drive1 is smaller than
	// SandboxLayerBytes: its guest grew the filesystem at boot and would not
	// see space added now.
	bootGrownLayer bool
	// sandboxTrackDirty marks a sandbox session's restore from a snapshot,
	// its own capture or a warm one; vmmd loads it with dirty page tracking
	// when diff captures are on (ADR-20261122132055, ADR-20261124075005
	// amendment 6), and the restored image is its first capture's parent.
	sandboxTrackDirty bool
	// Storage, when set, carries a sealed crash capture's memory, vmstate,
	// private drive and backing identity (a crashcrypt.Backend decrypting
	// on read). Those objects are copied into this instance's staging and
	// never resolved through the shared store's local paths.
	Storage storage.StorageBackend
}

// WakePrepareTimings (ADR-192) are the Manager.Wake phases that precede the
// JailerVMM restore/boot window. They previously reached only the slog
// phase line, so a wake that spent seconds acquiring a lease or building a
// network namespace showed up on the customer timeline as an unexplained
// gap between wake.boot_started and the first vmmd phase.
type WakePrepareTimings struct {
	LeaseAcquireMs int64
	EnvPrepareMs   int64
	PreNetworkMs   int64
	SetupNetworkMs int64
	// Backing is the ADR-510 snapshot backing check bringUp runs after the
	// network and before the restore. Zero when no check ran.
	Backing BackingCheckTimings
}

// SnapshotSpec is where to write a new snapshot's files (spec §4.4).
//
// StorageKey is the canonical key the mem blob will be Put under. The
// VMM allocates StageMemPath under os.TempDir(), stages the FC-paused
// mem file there, streams the file into the configured StorageBackend
// at StorageKey, and removes the tmp after a successful Put.
// StageMemPath is therefore vmmd-internal and never round-trips across
// the wire (after #96 slice 3 removed the mem_path proto field).
//
// #121 (ADR-025 axis 2 slice 4) — VMStateStorageKey is the canonical key
// the vmstate blob will be Put under, mirroring StorageKey for mem.
// When non-empty, the VMM streams the FC-paused vmstate file into the
// configured StorageBackend at VMStateStorageKey and the host VMStatePath
// is left unused (logged as metadata only). When empty, the VMM keeps
// the legacy moveOut(VMStatePath) behaviour bit-for-bit.
type SnapshotSpec struct {
	operatorGeneration string // ADR-1525: checked before quiet resume or snapshot.
	// Only Manager can populate the retained parent. Wire callers never supply
	// an admission receipt as authority for a snapshot of another live VM.
	admittedParent         runtimeadmission.Receipt
	admittedGrant          *runtimeadmission.SnapshotGrant
	functionMigrationGrant *runtimeadmission.FunctionMigrationGrant
	functionMigration      *FunctionMigrationBinding
	// Only Manager.Park and Manager.WarmSnapshot set this, for ordinary
	// protocol-1 captures on a native recovery host (ADR 20261022184951).
	nativeRuntime *nativeRuntimeCaptureRequest
	StageMemPath  string // vmmd-allocated; never caller-supplied post-#96 slice 3
	VMStatePath   string // host location vmmd hands to the FC socket during pause
	// StorageKey (mem only) is the storage key the mem blob is published
	// under post-snapshot.
	StorageKey string
	// VMStateStorageKey (issue #121 / ADR-025 axis 2 slice 4) is the
	// storage key the vmstate blob is published under post-snapshot.
	// Semantically optional: empty ⇒ the VMM keeps the legacy
	// VMStatePath host-file path (single-box behaviour, unchanged);
	// non-empty ⇒ the VMM publishes via Storage.Put at this key.
	VMStateStorageKey string
	// ResumeBeforePublish is set only by the warm-snapshot path. Once
	// Firecracker has atomically created the local snapshot files, resume
	// the guest before slower shared-storage uploads so ordinary traffic is
	// paused for snapshot creation rather than registry latency. Qualified
	// Node resource recovery, migration and terminal park leave this false.
	ResumeBeforePublish bool
	// BeforeCheckpoint requests the guest-local callback before capture.
	// Qualified Node warm captures recover resources under the same flight;
	// ordinary warm and unqualified migration captures must leave this false.
	BeforeCheckpoint bool
	// Storage, when set, carries this capture's objects instead of the
	// shared backend (ADR-733 sealed crash captures: a crashcrypt.Backend
	// that stores only ciphertext). Local-path publication is disabled.
	Storage storage.StorageBackend
	// whilePaused runs once the snapshot files exist and before the guest
	// resumes (a sandbox fork clones the session's volume there,
	// ADR-20261122132055 §3). Its error fails the capture.
	whilePaused func() error
	// memDeltaBase is a sandbox pause capture's delta base, the mem key of
	// the session's previous capture (ADR-20261122132055 memory delta
	// amendment); memDeltaUsed, when set, receives the base the memory
	// upload was handed ("" when it uploads whole).
	memDeltaBase string
	memDeltaUsed *string
	// captured, when set, runs once a park's capture succeeded: the guest is
	// stopped and its namespace is still there.
	captured func(ctx context.Context)
	// diskOnly captures the private drive alone (a sandbox filesystem
	// pause, ADR-20261224185300): no memory, vmstate or backing is written.
	// StorageKey still names the capture; its drive key derives from it.
	diskOnly bool
}

// SnapshotInfo is the result of a snapshot create.
type SnapshotInfo struct {
	MemBytes     int64
	VMStateBytes int64
	// StoredBytes is the filesystem allocation consumed by the published
	// memory, vmstate, and coupled private-drive artifacts. It intentionally
	// differs from the logical lengths above for sparse filesystems.
	StoredBytes int64
	// Native byte evidence only; current approval and durable restore admission
	// remain separate gates. Legacy captures leave this zero.
	Capture runtimeadmission.SnapshotCapture `json:"Capture,omitzero"`
}

func (s SnapshotInfo) Equal(other SnapshotInfo) bool {
	return s.MemBytes == other.MemBytes && s.VMStateBytes == other.VMStateBytes &&
		s.StoredBytes == other.StoredBytes && s.Capture.Equal(other.Capture)
}

func (s SnapshotInfo) IsZero() bool {
	return s.MemBytes == 0 && s.VMStateBytes == 0 && s.StoredBytes == 0 && s.Capture.IsZero()
}
