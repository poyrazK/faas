// Package main's config — parsed from /etc/faas/vmmd.toml (or the path
// passed via --config). Each field is independent of every other so a
// partial config file plus defaults produces a working daemon.

package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/builderslots"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/role"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/vmmdmount"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Config is the on-disk representation of the daemon's TOML config.
// File reads use pelletier/go-toml/v2 (already a transitive dep of
// many tools; pinning it here makes the daemon's config story
// explicit).
type Config struct {
	// DatabaseVMs enables database VMs on a database node (ADR-1027).
	DatabaseVMs *DatabaseVMConfig `toml:"database_vms"`
	// NativeProcessRecovery enables journal-backed launch and strict recovery.
	// Experimental until the dedicated native VM/leak acceptance gates pass.
	NativeProcessRecovery bool `toml:"native_process_recovery"`
	// NativeSnapshotPublicationRoot is a pre-created private persistent
	// directory for immutable capture receipts and authorized retirement
	// tombstones. It is experimental and requires NativeProcessRecovery.
	NativeSnapshotPublicationRoot string `toml:"native_snapshot_publication_root"`
	// NativeImageStagingRoot is a pre-created private persistent disk
	// directory for native image and snapshot output claims. Configure it
	// before native recovery; it does not enable qualification capture.
	NativeImageStagingRoot string `toml:"native_image_staging_root"`
	// NativeRuntimeCapture runs ordinary park and warm captures through the
	// native producer instead of refusing them (ADR 20261022184951). It
	// requires native process recovery and both private roots above, and
	// stays off until native capture acceptance passes.
	NativeRuntimeCapture bool `toml:"native_runtime_capture"`
	// NativeRuntimeSnapshotRoot is the pre-created tree native runtime
	// captures publish to (ADR 20261022184951 amendment 1): owned by vmmd's
	// uid, no group write and no access for others (production
	// /srv/fc/native-snap, 2750 root:faas). NativeRuntimeCapture requires it.
	// Keep it configured after turning capture off: restores and collection
	// still read the snapshots it holds.
	NativeRuntimeSnapshotRoot string `toml:"native_runtime_snapshot_root"`
	// NativeLaunchOwnerRecords publishes ordinary native launches as
	// version-three records naming this vmmd incarnation, so a restarted
	// vmmd can prove it exited and clean up after it (ADR-2026101710
	// Amendment 1). Older vmmd binaries refuse such a journal: enable it only
	// once every compute node and any rollback target can read version three.
	NativeLaunchOwnerRecords bool `toml:"native_launch_owner_records"`
	// NativeQualificationCapture opens GitOps qualification capture, restore
	// and retirement on this host (ADR 20261023093000). It requires native
	// process recovery and both private roots above, and stays off on a host
	// whose native qualification acceptance has not passed.
	NativeQualificationCapture bool `toml:"native_qualification_capture"`
	// ResourceJournalDir persists lease intent and process incarnations before
	// resource creation (ADR-473). Keep it outside jail tmpfs and /run.
	ResourceJournalDir string `toml:"resource_journal_dir"`
	// ResourceJournalVolatileDir keeps tmpfs copies of journal records for a
	// restart on the same boot (ADR-20261026113920). It defaults to
	// /run/faas/vmmd-resources, and to none when
	// FAAS_VMMD_RESOURCE_JOURNAL_DIR moves the journal, so a private test
	// journal never reads another vmmd's copies.
	// FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_DIR overrides both; "" disables it.
	ResourceJournalVolatileDir string `toml:"resource_journal_volatile_dir"`
	// ResourceJournalVolatileWrites sends volatile journal commits only to
	// the tmpfs copies, so they skip the disk fsync (ADR-20261026113920). Off
	// by default. Older vmmd binaries ignore the copies, so turn it on only
	// where the rollback target is this release or later.
	// FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_WRITES overrides TOML.
	ResourceJournalVolatileWrites bool `toml:"resource_journal_volatile_writes"`
	// AdoptionRecord writes version-7 adoption blocks into the resource
	// journal (vmmd restart adoption ADR, slice 1). Older vmmd binaries
	// refuse to open a journal holding version 7, so turn it on only after
	// every compute node, and any rollback target, runs a version-7 reader.
	// Ignored with native_process_recovery.
	AdoptionRecord bool `toml:"adoption_record"`
	// AdoptRunningVMs adopts restart survivors whose records prove ownership
	// instead of quarantining them (vmmd restart adoption ADR, slice 2).
	// Requires adoption_record, so the next restart can adopt too.
	// Experimental until the fsn-4 adoption acceptance (slice 5) passes.
	AdoptRunningVMs bool `toml:"adopt_running_vms"`
	// AdoptAdmittedRuntimes also adopts guests booted under an ADR-595
	// runtime-admission receipt; schedd then re-binds their admission to
	// this process (docs/adr/20261018-runtime-admission-rebind.md). Off,
	// they are refused and re-admitted. Requires adopt_running_vms.
	AdoptAdmittedRuntimes bool `toml:"adopt_admitted_runtimes"`
	// AdoptSandboxSessions records adoptable sandbox sessions, hands them
	// to the successor at a stop and adopts them at startup
	// (ADR-20261122132055 amendment "adoption across a vmmd restart").
	// Off, a stop evacuates every session. A release without the step 1
	// reader cannot open a journal it wrote, so turn it on only once every
	// rollback target reads kind sandbox. Requires adopt_running_vms.
	AdoptSandboxSessions bool `toml:"adopt_sandbox_sessions"`
	// SandboxVolumeLazyLoad starts a session on a volume restored from its
	// backup before the volume's data is there, and downloads each chunk as
	// it is touched (ADR-20261227150000). Needs Linux 6.14; elsewhere, and
	// off, volumes are restored whole first.
	SandboxVolumeLazyLoad bool `toml:"sandbox_volume_lazy_load"`
	// SandboxVolumeBackupEvery is how often a named volume being written is
	// backed up (FAAS_SANDBOX_VOLUME_BACKUP_SEC, which agentd takes too).
	SandboxVolumeBackupEvery time.Duration `toml:"-"`
	// VolumeReadCacheGB bounds the volume versions kept for the node's apps
	// (FAAS_VMMD_VOLUME_READ_CACHE_GB, ADR-20261228093500 §3); 0 boots no app
	// with volumes.
	VolumeReadCacheGB int `toml:"-"`
	// AdoptionDriveBase writes each guest's drive layer key into its
	// adoption block, so an adopted guest's park uploads a drive delta
	// (ADR-20261115213230 amendment 1). Older vmmd binaries fail to open a
	// journal holding the field, so turn it on only after every compute
	// node, and any rollback target, runs a reader.
	AdoptionDriveBase bool `toml:"adoption_drive_base"`
	// FlatTenantCgroups launches every new tenant VM directly under
	// faas-tenant.slice instead of its plan's sub-slice
	// (ADR-20261109172421 step 6.5). This release adopts and tears down VMs
	// in either place; an older vmmd only knows the sub-slices, so turn it
	// off, and let flat VMs park, before rolling vmmd back past this
	// release. Not with native_process_recovery.
	FlatTenantCgroups bool `toml:"flat_tenant_cgroups"`
	// FailureReportDir is persistent root-owned storage for liveness/OOM
	// reports (ADR-471). Keep it outside /run and the Firecracker jail tmpfs.
	FailureReportDir string `toml:"failure_report_dir"`

	// PreparedNetworks bounds the cache of unused namespaces (ADR-149).
	// Defaults to api.DefaultPreparedNetworkCacheSize, or to zero under
	// NativeProcessRecovery; zero disables it; FAAS_PREPARED_NETWORKS
	// overrides TOML.
	PreparedNetworks int `toml:"prepared_networks"`
	// PreparedNetworksExplicit records that vmmd.toml or the environment
	// chose the size. A default-sized cache yields to a host without the
	// tenant bridge; an explicit one keeps failing startup.
	PreparedNetworksExplicit bool `toml:"-"`
	// PreparedSandboxNetworks lets registries- and web-mode sandbox
	// sessions claim prepared networks rendered for their mode (ADR-149
	// amendment 2026-12-21). Off by default (built dark);
	// FAAS_PREPARED_SANDBOX_NETWORKS=1 overrides TOML.
	PreparedSandboxNetworks bool `toml:"prepared_sandbox_networks"`
	// RestoreConcurrency bounds simultaneous Firecracker snapshot restores.
	// Three stays below the measured contention knee on four-vCPU hosts while
	// still sustaining a high restore rate. Operators can tune 1..64.
	RestoreConcurrency int `toml:"restore_concurrency"`
	// DisableRestorePrefetch turns off the ADR-225 restore working-set
	// prefetch. It is on by default; FAAS_RESTORE_PREFETCH=0 overrides TOML.
	DisableRestorePrefetch bool `toml:"disable_restore_prefetch"`
	// DisableFreePageReporting stops attaching the ADR-907 balloon that
	// returns guest-freed pages to the host. It is on by default on
	// Firecracker 1.14+; FAAS_FREE_PAGE_REPORTING=0 overrides TOML.
	DisableFreePageReporting bool `toml:"disable_free_page_reporting"`
	// DisableRestoreClockRealtime stops advancing a restored guest's
	// kvm-clock by the time its capture spent parked (ADR-20261109120000).
	// It is on by default on Firecracker 1.16+ hosts with the tsc
	// clocksource; FAAS_RESTORE_CLOCK_REALTIME=0 overrides TOML.
	DisableRestoreClockRealtime bool `toml:"disable_restore_clock_realtime"`
	// SandboxDiffSnapshots captures restored persistent sandbox sessions as
	// Diff snapshots merged over their parent image (ADR-20261122132055).
	// Off by default (built dark); FAAS_SANDBOX_DIFF_SNAPSHOTS=1 overrides
	// TOML.
	SandboxDiffSnapshots bool `toml:"sandbox_diff_snapshots"`
	// SandboxLiveMove lets sandbox sessions move to and from this node while
	// they run (ADR-20270101161500). Off by default (built dark);
	// FAAS_SANDBOX_LIVE_MOVE=1 overrides TOML. It turns SandboxDiffSnapshots
	// on too.
	SandboxLiveMove bool `toml:"sandbox_live_move"`
	// SandboxCaptureDeltas uploads a restored session's Diff pause capture
	// memory as a delta against its previous capture (ADR-20261122132055
	// memory delta amendment). Off by default (built dark); turn it on only
	// once every agent-pool node runs a reader. FAAS_SANDBOX_CAPTURE_DELTAS=1
	// overrides TOML.
	SandboxCaptureDeltas bool `toml:"sandbox_capture_deltas"`
	// SandboxDeadGuestKill ends the VM process of a sandbox session whose
	// guest stopped answering, so the session ends instead of staying ready
	// until its lifetime. Off by default: vmmd only logs such a guest.
	// FAAS_SANDBOX_DEAD_GUEST_KILL=1 overrides TOML.
	SandboxDeadGuestKill bool `toml:"sandbox_dead_guest_kill"`
	// SandboxFreezeReclaim squeezes an idle sandbox session's balloon before
	// its freeze and compresses the paused guest into memory-only swap
	// (ADR-20261205174347 §5). Off by default (built dark);
	// FAAS_SANDBOX_FREEZE_RECLAIM=1 overrides TOML.
	SandboxFreezeReclaim bool `toml:"sandbox_freeze_reclaim"`
	// SandboxReclaimWatermarkPercent gates that reclaim on node memory
	// (ADR-20261205174347 amendment 3): sessions are squeezed and compressed
	// only while the tenant slice's charged memory is at least this share
	// of the admission ceiling. 0, the default, reclaims on every freeze.
	// FAAS_SANDBOX_RECLAIM_WATERMARK_PERCENT overrides TOML.
	SandboxReclaimWatermarkPercent int `toml:"sandbox_reclaim_watermark_percent"`
	// SandboxFreezeDropCaches drops a session guest's clean page cache
	// before that squeeze, so a frozen session does not hold cache the
	// compressed pool cannot shrink (ADR-20261205174347 amendment 5). It
	// acts only on a freeze that reclaims. Off by default (built dark);
	// FAAS_SANDBOX_FREEZE_DROP_CACHES=1 overrides TOML.
	SandboxFreezeDropCaches bool `toml:"sandbox_freeze_drop_caches"`
	// SandboxCPUSlice launches sandbox session VMs in
	// faas-tenant-sandbox.slice, so they yield CPU to apps on a shared node
	// (ADR-20261205174347 amendment 2). Off by default; an older vmmd does
	// not look in that slice, so it goes on only once every rollback target
	// reads it. FAAS_SANDBOX_CPU_SLICE=1 overrides TOML.
	SandboxCPUSlice bool `toml:"sandbox_cpu_slice"`
	// SandboxCoreScheduling keeps sandbox session VMs from sharing a CPU
	// core with anything but sessions of the same account
	// (ADR-20261205174347 amendment 6). Off by default (built dark);
	// FAAS_SANDBOX_CORE_SCHEDULING=1 overrides TOML.
	SandboxCoreScheduling bool `toml:"sandbox_core_scheduling"`
	// DisableReleaseConnectionsOnDestroy stops asking an app guest to reset
	// its TCP connections before teardown destroys it (ADR-20261109130000).
	// It is on by default; FAAS_RELEASE_CONNECTIONS_ON_DESTROY=0 overrides TOML.
	DisableReleaseConnectionsOnDestroy bool `toml:"disable_release_connections_on_destroy"`
	// RestoreReseedThread boots app VMs whose Node processes answer the
	// restore reseed barrier from a native thread instead of their event
	// loop (ADR-20261024105607). Off by default; FAAS_RESTORE_RESEED_THREAD
	// overrides TOML.
	RestoreReseedThread bool `toml:"restore_reseed_thread"`
	// CPUTemplate is the Firecracker CPU template every guest boots with
	// (ADR-20261024225612), e.g. "T2CL" for a cell that mixes Cascade
	// Lake and Ice Lake nodes. Empty (the default) boots with the host's
	// CPUID. vmmd refuses to start when the host CPU is not one the
	// template is documented as safe on. FAAS_CPU_TEMPLATE overrides TOML.
	CPUTemplate string `toml:"cpu_template"`
	// QuietPause enables ADR-1151 quiet pause: vmmd pauses an eligible
	// instance's vCPUs between requests and resumes it on the next one.
	// On by default (ADR-1151 amendment 2026-10-27); schedd decides which
	// instances are eligible. FAAS_QUIET_PAUSE overrides TOML.
	QuietPause bool `toml:"quiet_pause"`
	// QuietPauseObserve runs quiet pause in observe mode: vmmd measures the
	// pauses it would make (vmmd_quiet_pause_observed_*) and pauses nothing,
	// so a node's traffic can be measured before quiet_pause is turned on.
	// quiet_pause wins when both are set. Off by default.
	// FAAS_QUIET_PAUSE_OBSERVE overrides TOML.
	QuietPauseObserve bool `toml:"quiet_pause_observe"`
	// IdleLadder selects the idle ladder mode (ADR-20261107122928,
	// proposed): "off" (the default), "observe" or "on". Observe measures,
	// for every request-serving instance whatever its declared pause, the
	// ladder level its idle time reaches, the RAM held at each level and the
	// billed MB-seconds the unbilled levels would not bill
	// (vmmd_idle_ladder_observed_*); it pauses nothing and runs beside quiet
	// pause. On also applies levels L1 and L2 to the instances quiet pause
	// pauses: it pauses them after 1 s, and reports those quiet for 10 s at
	// L2 (InstanceStats.idle_ladder_level), whose memory measured admission
	// charges with the frozen floor. On needs quiet_pause. FAAS_IDLE_LADDER
	// overrides TOML.
	IdleLadder string `toml:"idle_ladder"`
	// IdleLadderApps lets the idle ladder quiet-pause apps that declared no
	// pause (schedd marks them; ADR-20261107122928 §6), but only when its
	// activity guard agrees they are idle: no request for 1 s and, over that
	// second, VM CPU <= 10 ms and veth <= 512 bytes each way. Any inbound
	// byte on a paused app's veth resumes it. Needs idle_ladder = "on". Off
	// by default. FAAS_IDLE_LADDER_APPS overrides TOML.
	IdleLadderApps bool `toml:"idle_ladder_apps"`
	// IdleLadderCompress applies the idle ladder's L3 and L4
	// (ADR-20261107122928): vmmd ages a quiet-paused VM's memory after the
	// guest ran and, at 60 s and 180 s of quiet, compresses into memory-only
	// zswap every multi-gen LRU generation but the youngest 3 and 2. A wake
	// over its budget (100 ms, or the instance's restore time if shorter)
	// makes the app keep one more generation. Needs idle_ladder = "on", and
	// does nothing on a node without the zswap role or the multi-gen LRU.
	// Off by default. FAAS_IDLE_LADDER_COMPRESS overrides TOML.
	IdleLadderCompress bool `toml:"idle_ladder_compress"`
	// AgentWaitPause enables the model-wait pause of agent runs
	// (ADR-20261027090012): vmmd pauses a run VM while it waits on the
	// outbound relay and nothing else, and resumes it on the relay's next
	// bytes. schedd marks which runs are eligible. Off by default.
	AgentWaitPause bool `toml:"agent_wait_pause"`
	// InvokeHookBackoff stops per-request invoke extension events to an
	// instance for extension.InvokeUnavailableBackoff after its guest reports
	// that no extension endpoint is listening (ADR-20261025150000). On by
	// default (amendment 2026-10-27); FAAS_INVOKE_HOOK_BACKOFF overrides TOML.
	InvokeHookBackoff bool `toml:"invoke_hook_backoff"`
	// BridgeStreamHeadroom lets vmmd open another HTTP/2 connection to an
	// instance's stream bridge when one is at its stream cap instead of
	// queueing requests, sizes the bridge's guest pool to that cap and
	// shortens its guest dial timeout (ADR-20261026120000). On by default
	// (amendment 2026-10-27); FAAS_BRIDGE_STREAM_HEADROOM overrides TOML.
	BridgeStreamHeadroom bool `toml:"bridge_stream_headroom"`
	// StreamBridgeGOMAXPROCS and StreamBridgeGOGC set GOMAXPROCS and GOGC
	// for the stream bridges vmmd starts from now on, one per instance.
	// 0 keeps Go's default (one P per host CPU, GOGC=100). A bridge relays a
	// single VM capped at one core, and Go's scheduler was 26–33% of the
	// request path's daemon profiles on 2026-10-25, so a node A/B measures
	// these before they get defaults. FAAS_STREAM_BRIDGE_GOMAXPROCS and
	// FAAS_STREAM_BRIDGE_GOGC override TOML.
	StreamBridgeGOMAXPROCS int `toml:"stream_bridge_gomaxprocs"`
	StreamBridgeGOGC       int `toml:"stream_bridge_gogc"`
	// LocalDataSocket serves this node's gatewayd-internal on
	// api.VmmdLocalDataSocket: no TLS, only the gateway's uid by peer
	// credentials and only its forwarding RPCs (ADR-20261030230157). Off by
	// default; off also removes a socket an earlier run left, so the gateway
	// goes back to mTLS. FAAS_VMMD_LOCAL_DATA_SOCKET overrides TOML.
	LocalDataSocket bool `toml:"local_data_socket"`
	// RequireSecretBinding refuses runtime secret envelopes that carry no
	// account binding (ADR-20261023173624, contract step). Off by default;
	// the seal_domains role turns it on once every stored envelope is
	// bound. FAAS_RUNTIME_SECRET_BINDING_REQUIRED overrides TOML.
	RequireSecretBinding bool `toml:"require_secret_binding"`
	// RuntimeSecretSignatureKeysFile holds the public keys apid's runtime
	// secret signatures verify against (ADR 20261028161502, amendment 1).
	// Set, vmmd refuses a runtime secret whose signature does not verify.
	// It needs the compute-node database the signatures live in.
	// FAAS_RUNTIME_SECRET_SIGNATURE_KEYS_FILE overrides TOML.
	RuntimeSecretSignatureKeysFile string `toml:"runtime_secret_signature_keys_file"`
	// RequireRuntimeSecretSignatures also refuses unsigned runtime secrets
	// (the contract step). It needs RuntimeSecretSignatureKeysFile.
	// FAAS_RUNTIME_SECRET_SIGNATURE_REQUIRED overrides TOML.
	RequireRuntimeSecretSignatures bool `toml:"require_runtime_secret_signatures"`
	// RuntimeSealDomainContracted drops the fleet and host identities
	// (ADR 20261022111812, contract step): vmmd opens runtime secrets with
	// the runtime seal domain alone and registry passwords with the build
	// domain alone, and refuses to start without both. The seal_domains
	// role sets it once `seal-domain migrate --check` passes for both.
	// FAAS_SEAL_DOMAIN_RUNTIME_CONTRACTED overrides TOML.
	RuntimeSealDomainContracted bool `toml:"runtime_seal_domain_contracted"`
	// RuntimeSealDomainRetired (ADR-20261110210000 slice 3e): this node
	// holds no runtime identity; it opens runtime secrets through secretd
	// and seals crash-capture keys to the runtime recipient. It needs
	// RuntimeSealDomainContracted and FAAS_RUNTIME_SECRET_OPENER=secretd,
	// and refuses to start while a runtime identity is left on disk.
	// FAAS_SEAL_DOMAIN_RUNTIME_RETIRED overrides TOML.
	RuntimeSealDomainRetired bool `toml:"runtime_seal_domain_retired"`
	// BuildSealDomainRetired (ADR-20261110210000 slice 3g-3): this node
	// holds no build identity; builder VMs pull their app's private
	// registries through the secretd-backed vsock mirror and vmmd opens no
	// registry password. It needs RuntimeSealDomainContracted and
	// FAAS_VMMD_BUILD_REGISTRY_MIRROR=secretd, and refuses to start while a
	// build identity is left on disk.
	// FAAS_SEAL_DOMAIN_BUILD_RETIRED overrides TOML.
	BuildSealDomainRetired bool `toml:"build_seal_domain_retired"`
	// PmemBaseDir enables per-account pmem bases (ADR-908): app VMs map a
	// reflinked per-account copy of their base with DAX instead of reading
	// it over virtio-blk. "auto" (the default) keeps each copy on the mount
	// that holds its base; a path must be on that same mount. Empty or
	// "off" keeps virtio-blk. FAAS_PMEM_BASE_DIR overrides TOML.
	PmemBaseDir string `toml:"pmem_base_dir"`
	// SocketPath is the unix-domain socket the gRPC server binds when
	// ListenAddr is empty. Defaults to /run/faas/vmmd.sock.
	// ADR-015 dictates mode 0660 group `faas`.
	SocketPath string `toml:"socket_path"`

	// ListenAddr is the location-transparent gRPC listen target
	// (issue #95, ADR-025). Accepts unix:///path, tcp://host:port, or
	// dns:///host:port (the latter only valid for dial, never bind).
	// When empty, falls back to unix://+SocketPath for backwards
	// compatibility. tcp targets require all TLS paths to be set.
	ListenAddr string `toml:"listen_addr"`

	// MetricsAddr is the optional bind address for /metrics.
	// Empty disables the metrics endpoint.
	MetricsAddr string `toml:"metrics_addr"`
	// Metrics listener timeouts (ADR-122). Each knob falls back to
	// the corresponding api.Metrics*SecondsDefault when zero.
	// MaxHeaderBytes is int64 to mirror api.DefaultMaxHeaderBytes.
	MetricsReadTimeout    time.Duration `toml:"metrics_read_timeout"`
	MetricsWriteTimeout   time.Duration `toml:"metrics_write_timeout"`
	MetricsIdleTimeout    time.Duration `toml:"metrics_idle_timeout"`
	MetricsMaxHeaderBytes int64         `toml:"metrics_max_header_bytes"`

	// OwnerUser is the uid that owns the socket file. Defaults to
	// the daemon's own uid (lookups by name first). Only consulted
	// when the resolved listen target is a unix socket.
	OwnerUser string `toml:"owner_user"`

	// Server-mTLS material (issue #95). All three paths empty =>
	// no TLS; all three set => RequireAndVerifyClientCert. Partial
	// cluster => startup error naming the missing fields.
	TLSCertPath string `toml:"tls_cert_path"`
	TLSKeyPath  string `toml:"tls_key_path"`
	TLSCAPath   string `toml:"tls_ca_path"`
	// ServiceProxyCAPath is the public trust anchor staged into app guests
	// for opt-in HTTPS calls to <service>.internal. Empty disables guest
	// staging and the :443 netns admission rule.
	ServiceProxyCAPath string `toml:"service_proxy_ca_path"`
	// DataAPIInspectionCAPath names operator-owned public CA certificates for
	// the native PostgreSQL inspection; empty leaves the probe unavailable.
	DataAPIInspectionCAPath string `toml:"data_api_inspection_ca_path"`

	// ScheddClientTLS is the client mTLS material vmmd uses to dial
	// schedd for the capacity publisher (ADR-052 / issue #95 slice 2).
	// Empty cluster => no TLS, single-box default; full cluster => mTLS
	// to remote schedd. Partial cluster => startup error. The leaf is
	// vmmd's per-role client cert (CommonName "vmmd.faas", EKU
	// ClientAuth only — issued by `gregale pki init` as
	// /etc/faas/tls/vmmd/schedd-client.{crt,key}).
	ScheddClientCertPath string `toml:"schedd_client_cert_path"`
	ScheddClientKeyPath  string `toml:"schedd_client_key_path"`
	ScheddClientCAPath   string `toml:"schedd_client_ca_path"`

	// AdvisoryClientTLS is the client mTLS material vmmd uses to
	// dial apid's advisory listener (ADR-052). Same contract as
	// ScheddClientTLS; the leaf is /etc/faas/tls/vmmd/apid-client.{crt,key}.
	AdvisoryClientCertPath string `toml:"advisory_client_cert_path"`
	AdvisoryClientKeyPath  string `toml:"advisory_client_key_path"`
	AdvisoryClientCAPath   string `toml:"advisory_client_ca_path"`

	// KernelKey is the StorageBackend key for the Firecracker kernel
	// artifact vmmd loads on cold boot (issue #96 / ADR-025 axis 2 / PR
	// #116). The local backend's Get resolves it to the same file the
	// legacy KernelPath config used (so single-box behaviour is
	// preserved); the OCI backend fetches over HTTP. Derived from
	// storagekey.Kernel(fcVersion) at startup once the running FC version
	// is detected (cmd/vmmd/main.go). Overridable via toml for tests
	// that pin a specific kernel key.
	KernelKey string `toml:"kernel_key"`
	// KernelDigest is the release kernel's sha256 (the signed manifest's
	// release.kernel_digest). When set and kernel_key is not, vmmd boots
	// the content-addressed key kernel/<fc_version>-<digest>
	// (ADR-20261112030000 amendment 1), so a release can change the
	// kernel's bytes under the same Firecracker version. Ansible sets it
	// with FAAS_VMMD_KERNEL_DIGEST, which overrides the TOML. Empty keeps
	// the version-only key kernel/<fc_version>.
	KernelDigest string `toml:"kernel_digest"`
	// KernelPath mirrors pkg/fcvm.Paths.Kernel. Deprecated: with #96
	// (PR #116) the kernel flows through StorageBackend like every
	// other artifact. Kept for source compatibility with existing
	// vmmd.toml fixtures; main.go resolves KernelKey after FC version
	// detection and prefers it. Startup logs both so an operator can
	// spot drift between the two.
	KernelPath string `toml:"kernel_path"`

	// ComputeNode is the vmmd self-registration block (issue #98 /
	// ADR-028). vmmd Upserts its own row in compute_nodes at startup
	// so schedd knows it exists without an operator POST. Empty
	// NodeName = "no self-registration" (legacy single-box dev path
	// that relies on the default-local seed from migration 00024).
	ComputeNode ComputeNodeConfig `toml:"compute_node"`

	// DBURL is the Postgres DSN vmmd uses for the
	// compute_nodes self-registration upsert at startup. Required
	// when [compute_node].name is set; optional when NodeName is
	// empty. Configure it on default-local nodes to enforce managed
	// PostgreSQL cutover admission; DB-less nodes cannot participate in drains.
	// Default empty; FAAS_VMMD_DBURL env var overrides for the
	// containerised deployments that prefer env-only config.
	DBURL string `toml:"db_url"`

	// ParentMountCap bounds the registry size for the ADR-053
	// parent-mount loopback table (cmd/vmmd/main.go wires
	// pkg/vmmdmount.Registry). Default 16 matches the worst-case
	// staging parallelism on a one-box fleet (a rebuild + the
	// four child runtimes + headroom); operators can dial it up
	// on boxes that drive larger fleet-wide rebuilds.
	ParentMountCap int `toml:"parent_mount_cap"`

	// ParentMountMaxAge is the orphan-sweep threshold. Anything
	// older when the sweep tick fires is force-umounted. Default
	// 30 min — a normal mkfs.ext4 -d over a ~280 MB debian userland
	// takes seconds; a hung imaged child surfaces long before
	// the sweep kicks in.
	ParentMountMaxAge time.Duration `toml:"parent_mount_max_age"`

	// ParentSweepInterval is the cadence of the orphan sweep
	// goroutine. Default 30 s; tight enough to keep the worst-case
	// "hung imaged + orphan mount" window bounded without burning
	// CPU on idle fleets.
	ParentSweepInterval time.Duration `toml:"parent_sweep_interval"`

	// EgressOperatorAllowlist is the path to a TOML file vmmd
	// reads at startup AND on SIGHUP (issue #679 / PR-A). Every
	// CIDR in the file is additive to every tenant's
	// apps.egress_allowlist — operators can ONLY ADD
	// reachability, never subtract. Empty disables the bundle
	// (default — preserves today's behaviour). vmmd issues a
	// Warn at startup if the path is set but the file does
	// not exist (operator may have misconfigured the path).
	//
	// See pkg/vmmd/egress_bundle.go for the bundle loader and
	// /etc/faas/egress/operator_allowlist.toml for the on-disk
	// shape.
	EgressOperatorAllowlist string `toml:"egress_operator_allowlist"`

	// StaticEgressIPBundlePath (ADR-119 redesign) is the path to
	// the operator-supplied static egress IP TOML. vmmd reads it
	// at startup AND on SIGHUP; each entry is an (account_id,
	// app_id, ip) tuple the operator has pre-provisioned on the
	// host's AS (Hetzner additional IP, AWS EIP, etc.). The
	// bundle drives three things:
	//
	//   1. The bridge alias set on br-tenants (existing
	//      SetStaticEgressIPAliases path).
	//   2. The host renderer's StaticEgressRules list (the
	//      authoritative SNAT source — pkg/netns/policy.go).
	//   3. The Postgres gate table provisioned_static_egress_ips
	//      that the apid PUT path reads to validate the
	//      customer's pin belongs to an operator-provisioned IP.
	//
	// Empty disables the bundle (default — no static egress IPs
	// until the operator provisions them). vmmd warns at startup
	// if the path is set but the file does not exist.
	//
	// See cmd/vmmd/egress_static_ip_bundle.go for the loader +
	// SIGHUP watcher; /etc/faas/egress/static_egress_ips.toml
	// for the on-disk shape.
	StaticEgressIPBundlePath string `toml:"static_egress_ip_bundle"`

	// Workload identity signing material. When KeyPath is empty the guest
	// endpoint remains installed but returns identity_not_configured. The
	// issuer and key id are copied into every assertion; TTL is bounded to
	// 30..3600 seconds by loadWorkloadIdentitySigner.
	WorkloadIdentityKeyPath string        `toml:"workload_identity_key_path"`
	WorkloadIdentityIssuer  string        `toml:"workload_identity_issuer"`
	WorkloadIdentityKeyID   string        `toml:"workload_identity_key_id"`
	WorkloadIdentityTTL     time.Duration `toml:"workload_identity_ttl"`

	// NodeKeyPath is the on-disk path to the slice-3 per-node
	// ECDSA P-256 signing key vmmd uses to sign CapacityReport
	// (ADR-053). Defaults to defaultNodeKeyPath
	// (/etc/faas/secrets/vmmd/node.key); operators can override
	// here when the canonical install path is wrong (e.g.
	// Air-gapped fleet whose PKI is rooted on a read-only mount,
	// or a CI fixture that wants the key in a tmpdir). Mode is
	// strictly 0400 root:root — loadNodeSigningKey refuses
	// anything looser.
	//
	// Wired alongside TLSCertPath on purpose: both are
	// daemon-level secrets (not per-tenant, not per-app), and
	// the canonical install puts both under /etc/faas/secrets/.
	// Env override `FAAS_VMMD_NODE_KEY_PATH` continues to win
	// over the toml value for the containerised-deploys path
	// (no toml in those images).
	NodeKeyPath string `toml:"node_key_path"`

	// Role is the box shape this vmmd inhabits (Gate-B; env
	// override FAAS_VMMD_ROLE wins when set). vmmd is a
	// compute-only daemon — it refuses to start under
	// RoleControlPlane. RoleSingleBox is the default and lets
	// single-box dev boot unmoved. The host_vars setting
	// `faas_box_role: compute-only` propagates through ansible
	// to FAAS_VMMD_ROLE on the vmmd unit; a missing env keeps
	// the field at RoleSingleBox.
	Role role.Role `toml:"role"`
}

// ComputeNodeConfig is the [compute_node] TOML section. Field naming
// tracks pkg/state.ComputeNode 1:1; values flow into the upsert
// after the resource sizing checks (VPCPUs > 0, MemMB > 0, etc.).
//
// TargetURL is the dial target schedd/gatewayd use to reach this
// vmmd (the value written to compute_nodes.target_url on
// self-registration). It is intentionally separate from ListenAddr
// (the bind address) — a sensible bind like `tcp://0.0.0.0:50051`
// is NOT a routable dial target, and using the bind form as the
// dial target silently routes wakes to the local host's own vmmd
// instead of the second box. Operators on a multi-box fleet MUST
// set this to a routable FQDN or IP (e.g. `tcp://vmmd-2.faas:50051`)
// or set OverlayIP (auto-detected via tailscale) and leave
// TargetURL empty to let ResolveTargetURL derive it. The empty
// fallback (legacy default-local single-box path) is
// `unix://`+SocketPath.
type ComputeNodeConfig struct {
	// CPUTemplate and CPUModel are not configuration: resolveCPUIdentity
	// fills them from cpu_template and the probed host CPU before
	// registration (ADR-20261024225612).
	CPUTemplate        string `toml:"-"`
	CPUModel           string `toml:"-"`
	NodeName           string `toml:"name"`                 // defaults to short hostname when empty
	TargetURL          string `toml:"target_url"`           // dial target written to compute_nodes.target_url
	VPCPUs             int    `toml:"vpcpus"`               // total vCPUs this box offers
	MemMB              int    `toml:"mem_mb"`               // total RAM in MiB
	MaxConcurrency     int    `toml:"max_concurrency"`      // parallel live instances
	AdmissionCeilingMB int    `toml:"admission_ceiling_mb"` // Σ(ram_mb + 8) cap
	// VCPUBudget is the per-node vCPU admission ceiling (migration 00123,
	// Tier A2). schedd's NodeLedger checks vCPU against this value rather
	// than the legacy fleet-wide api.VCPUSlots constant. Defaults to
	// api.VCPUSlots (160) when 0; operators on heterogeneous fleets dial
	// it per-host via [compute_node].vcpu_budget or FAAS_VCPU_BUDGET. The
	// SQL CHECK constraint (vcpu_budget > 0) means non-positive values
	// would also fail at upsert — fail fast at LoadConfig instead.
	VCPUBudget int    `toml:"vcpu_budget"`
	OverlayIP  string `toml:"overlay_ip"` // Tailscale/Wireguard IP; auto-detected when empty
	// HostBridgeCIDR is the per-host bridge CIDR (the /16 the veth
	// host-side addresses live in). Mega-PR-B Commit 1 supersedes
	// the former pkg/netns Go const; defaults to
	// api.DefaultHostBridgeCIDR() (10.100.0.0/16) when empty. The
	// bridge IP is the .1 of whatever CIDR the operator ships.
	// Single-host dev keeps the default; multi-host deployments
	// override per-host via env-overlay or TOML.
	HostBridgeCIDR string `toml:"host_bridge_cidr"`
	// ForwardTargetURL is this node's forwardd overlay target
	// (tcp://host:port), written to compute_nodes.forward_target_url at
	// registration. Empty clears the column, so callers forward through
	// vmmd (connection-survival ADR §1, slice 6). FAAS_FORWARD_TARGET_URL
	// overrides it; the forwardd_service role sets that drop-in only on
	// nodes whose forwardd listens on the overlay.
	ForwardTargetURL string `toml:"forward_target_url"`
	// PublicIface is the host's outward-facing NIC used by the runtime
	// nftables renderer. The deployment sets FAAS_PUBLIC_IFACE from the same
	// Ansible fact/host variable that renders /etc/nftables.conf, so wake-time
	// policy rebuilds cannot drift back to the compiled eth0 default.
	PublicIface string `toml:"public_iface"`
	// TenantEgressIface (ADR-372) sends tenant egress through the egress
	// gateway tunnel instead of PublicIface. Ansible sets
	// FAAS_TENANT_EGRESS_IFACE from the same host variable that renders
	// /etc/nftables.conf, so runtime policy rebuilds keep the tunnel path.
	TenantEgressIface string `toml:"tenant_egress_iface"`
	// TenantIPv6 (ADR-20261213134629 §6) gives VMs leaving from the node
	// IPv6 egress; the runtime host policy then masquerades
	// netns.TenantIPv6Prefix out PublicIface, as Ansible renders it.
	TenantIPv6 bool `toml:"tenant_ipv6"`
	// AgentGatewayUplinkIface and AgentGatewayUplinkCIDR are a node-placed
	// agent gateway's uplink (ADR-20261117185346 amendment 2026-12-06):
	// the host end of the veth out of its namespace and the link's prefix.
	// Ansible sets FAAS_AGENT_GATEWAY_UPLINK_IFACE and _CIDR on the node
	// that runs it, so runtime policy rebuilds keep its way out.
	AgentGatewayUplinkIface string `toml:"agent_gateway_uplink_iface"`
	AgentGatewayUplinkCIDR  string `toml:"agent_gateway_uplink_cidr"`
	// AgentGatewayUplinkCIDR6 is the uplink's IPv6 link when the gateway
	// carries IPv6 (FAAS_AGENT_GATEWAY_UPLINK_CIDR6, ADR-20261213134629
	// amendment 2026-12-18); the host forwards and masquerades it too.
	AgentGatewayUplinkCIDR6 string `toml:"agent_gateway_uplink_cidr6"`
	// PrivateIngressCIDRs and PrivateIngressTCPPorts preserve the
	// deployment-owned control-plane ingress rules across runtime nftables
	// rebuilds. Both are supplied by the vmmd systemd egress drop-in.
	PrivateIngressCIDRs    []string `toml:"private_ingress_cidrs"`
	PrivateIngressTCPPorts []int    `toml:"private_ingress_tcp_ports"`
	// PrivateControlIngressCIDRs, when set, replaces PrivateIngressCIDRs as
	// the sources of the control-plane rule: the control plane's exact
	// addresses (ADR-20261110120000). PrivateIngressCIDRs keeps the wider
	// list for a vmmd that predates these fields.
	PrivateControlIngressCIDRs []string `toml:"private_control_ingress_cidrs"`
	// PrivatePeerIngressCIDRs and PrivatePeerIngressTCPPorts admit the other
	// compute nodes to the ports they use on this one (vmmd forwards, schedd
	// wakes), as the boot policy's compute-peer rule does.
	PrivatePeerIngressCIDRs    []string `toml:"private_peer_ingress_cidrs"`
	PrivatePeerIngressTCPPorts []int    `toml:"private_peer_ingress_tcp_ports"`
	// TangIngressCIDRs and TangIngressTCPPorts admit the fleet to this
	// node's Tang key server (ADR-20261109120000), as the boot policy's
	// faas_tang_allowed_cidrs rule does. Without them the first runtime
	// rebuild drops that rule, and a host whose encrypted data volume is
	// bound to this node's Tang cannot unlock at its next boot.
	TangIngressCIDRs    []string `toml:"tang_ingress_cidrs"`
	TangIngressTCPPorts []int    `toml:"tang_ingress_tcp_ports"`
	// PublicIngressCIDRs, when set, restricts the public 80/443 accept to
	// these sources, as the nftables role does for
	// faas_cloudflare_origin_only. The vmmd egress drop-in supplies
	// Cloudflare's pinned ranges (ADR-20261102081618 §2).
	PublicIngressCIDRs []string `toml:"public_ingress_cidrs"`
	// PublicEntryAddrs, when set, are this compute edge's public entry
	// addresses with no proxy in front, as the nftables role renders for
	// faas_public_entry_addrs (ADR-20261103163954 §2): 443 from every source
	// to them only, nothing else to them. Takes precedence over
	// PublicIngressCIDRs, which the drop-in sends beside it for a vmmd that
	// predates this field.
	PublicEntryAddrs []string `toml:"public_entry_addrs"`
	// PublicEntryNoHTTP closes port 80 on the entry addresses when the edge
	// runs no HTTP redirect (FAAS_PUBLIC_ENTRY_HTTP=off).
	PublicEntryNoHTTP bool `toml:"public_entry_no_http"`
	// PeerEntryAddrs are the other compute edges' IPv4 entry addresses, as
	// the nftables role renders for faas_peer_entry_addrs
	// (ADR-20261123100000): a guest's 443 call to one is DNATed to this
	// node's own entry address, so app-to-app calls stay on the node.
	PeerEntryAddrs []string `toml:"peer_entry_addrs"`
	// OverlayCIDR is the per-host overlay subnet the vmmd overlay
	// detector prefers when multiple IPv4 candidates come back from
	// `tailscale ip -4` (Mega-PR-B Commit 3). Defaults to
	// api.DefaultOverlayCIDR() (Tailscale 100.64.0.0/10) when empty.
	// The same CIDR is rendered into the host forward chain's
	// overlay-accept rules (Commit 2) so mesh traffic survives the
	// §11 RFC1918 deny.
	OverlayCIDR string `toml:"overlay_cidr"`
	// OverlayInterface is the optional NIC pin used by
	// cmd/vmmd/overlay_detect.go::OverlayDetector. When set, the
	// detector shells out to `ip -4 -o addr show dev <iface>` and
	// returns that interface's IPv4 address, bypassing the
	// CIDR-preference scoring path. When the pinned NIC has no
	// IPv4 address the detector falls back to PreferCIDR scoring
	// (preserves the v1 contract). Empty keeps the existing
	// auto-detect behavior. Operators with multiple NICs (LAN +
	// tail/wg) on a single host use this to disambiguate.
	OverlayInterface string `toml:"overlay_interface"`
	// PrivateNetworkTransportEnabled turns on the Gregale-owned node-to-node
	// VXLAN seam. It is disabled by default until the operator has provisioned
	// a shared encrypted overlay for every node in the region.
	PrivateNetworkTransportEnabled bool `toml:"private_network_transport_enabled"`
	PrivateNetworkTransportMTU     int  `toml:"private_network_transport_mtu"`
	// ServiceTCPEnabled turns on private TCP service addressing (ADR-576):
	// every new netns admits guest TCP to api.ServiceAddressCIDR, the runtime
	// host policy DNATs it onto the tenant-bridge service listeners, and the
	// node records compute_nodes.service_address_ready_at so service DNS only
	// hands addresses to instances whose netns carries the admission.
	ServiceTCPEnabled bool `toml:"service_tcp_enabled"`
	// DatabaseRouteEnabled turns on the managed-database route (ADR-1027):
	// every new netns admits guest TCP to api.DatabaseRouteAddress on the
	// PostgreSQL port, and the runtime host policy DNATs it onto the
	// gatewayd-internal forwarder that relays to pgproxyd. Pair with the
	// nftables role's faas_database_route_enabled and gatewayd-internal's
	// database_route_listen.
	DatabaseRouteEnabled bool `toml:"database_route_enabled"`
	// InternalEgressCIDRs and InternalEgressHosts are public destinations
	// that are still Gregale's own, so a guest's traffic to them is internal
	// egress, not billed (ADR-20261114100000 amendment 2026-11-23): the
	// nodes' entry addresses (app-to-app calls, object storage and telemetry
	// by public hostname) and the managed PostgreSQL provider's regional
	// endpoints, whose traffic the database's own egress allowance covers.
	// Hosts are re-resolved every few minutes; addresses seen in the last day
	// stay internal so DNS rotation does not bill a long session. A namespace
	// takes the set current when it is prepared. FAAS_VMMD_INTERNAL_EGRESS_CIDRS
	// and FAAS_VMMD_INTERNAL_EGRESS_HOSTS (comma-separated) win.
	InternalEgressCIDRs []string `toml:"internal_egress_cidrs"`
	InternalEgressHosts []string `toml:"internal_egress_hosts"`
	// PrivateNetworkTransportInterface is the underlay NIC used for VXLAN
	// packets. Empty falls back to OverlayInterface, which keeps the common
	// Tailscale/WireGuard deployment concise.
	PrivateNetworkTransportInterface string `toml:"private_network_transport_interface"`
	// PrivateNetworkTransportPeers lists the IPv4 overlay addresses of the
	// other compute nodes in this region. The local OverlayIP is excluded.
	PrivateNetworkTransportPeers []string `toml:"private_network_transport_peers"`
}

// ResolveListenTarget returns the gRPC target the server should bind.
// ListenAddr wins when set; otherwise unix://+SocketPath. Returns the
// resolved target string (already wire.ParseTarget-compatible).
func (c *Config) ResolveListenTarget() string {
	if c.ListenAddr != "" {
		return c.ListenAddr
	}
	return "unix://" + c.SocketPath
}

// ResolveTargetURL returns the dial target schedd/gatewayd use to
// reach this vmmd. Explicit TargetURL wins; otherwise falls back to
// `tcp://`+OverlayIP+`:50051` when OverlayIP is set; otherwise
// unix://+SocketPath for single-box default-local. The resolved
// string is wire.ParseTarget-compatible. Pair this with
// ResolveListenTarget — they answer different questions:
// ResolveListenTarget is "what do I bind to",
// ResolveTargetURL is "what do others dial to reach me".
func (c *Config) ResolveTargetURL() string {
	if url := strings.TrimSpace(c.ComputeNode.TargetURL); url != "" {
		return url
	}
	if ip := strings.TrimSpace(c.ComputeNode.OverlayIP); ip != "" {
		return "tcp://" + ip + ":50051"
	}
	return "unix://" + c.SocketPath
}

// LoadServerTLS returns the server's mTLS config when all three paths
// are set, or (nil, nil) when none are set. A partial cluster is
// rejected — the wire helper returns the error verbatim so callers see
// which fields are missing.
func (c *Config) LoadServerTLS() (*tls.Config, error) {
	return wire.LoadServerTLSConfig(c.TLSCertPath, c.TLSKeyPath, c.TLSCAPath)
}

// LoadServerTLSWithVerifier is the ADR-056 variant of LoadServerTLS
// that attaches a wire.NodeVerifier to the server's TLS config. A
// nil verifier is the single-box / pre-slice-3 case (no verifier
// installed; stdlib trust alone runs).
func (c *Config) LoadServerTLSWithVerifier(v wire.NodeVerifier) (*tls.Config, error) {
	return wire.LoadServerTLSConfigWithVerifier(c.TLSCertPath, c.TLSKeyPath, c.TLSCAPath, v)
}

// LoadServerTLSWithPrefixAndVerifierAndReload is the ADR-052 §5
// / PR-E variant: per-handshake verifier + SIGHUP-driven cert
// rotation. nil v and nil reload are tolerated and degrade to
// LoadServerTLS (no hook, no callback) — same back-compat shape
// as LoadServerTLSWithVerifier. The reload closure is consulted
// by stdlib's per-handshake GetConfigForClient callback.
func (c *Config) LoadServerTLSWithPrefixAndVerifierAndReload(v wire.NodeVerifier, reload wire.ReloadFunc) (*tls.Config, error) {
	return wire.LoadServerTLSConfigWithPrefixAndVerifierAndReload("", c.TLSCertPath, c.TLSKeyPath, c.TLSCAPath, v, reload)
}

// LoadScheddClientTLS returns the client mTLS config vmmd uses to
// dial schedd for the capacity publisher (ADR-052). Empty cluster
// returns (nil, nil); partial cluster is rejected.
func (c *Config) LoadScheddClientTLS() (*tls.Config, error) {
	return wire.LoadClientTLSConfigWithPrefix("schedd_client_", c.ScheddClientCertPath, c.ScheddClientKeyPath, c.ScheddClientCAPath)
}

// LoadScheddClientTLSWithVerifier is the ADR-056 variant of
// LoadScheddClientTLS. Same contract: nil verifier → no hook
// installed; prefix ("schedd_client_") names missing fields.
func (c *Config) LoadScheddClientTLSWithVerifier(v wire.NodeVerifier) (*tls.Config, error) {
	return wire.LoadClientTLSConfigWithPrefixAndVerifier("schedd_client_", c.ScheddClientCertPath, c.ScheddClientKeyPath, c.ScheddClientCAPath, v)
}

// LoadScheddClientTLSWithPrefixAndVerifierAndReload is the
// ADR-052 §5 / PR-E variant. Same nil-tolerance contract as the
// server variant: nil v / nil reload degrade to the no-hook /
// no-callback shape (LoadScheddClientTLS). The reload closure
// re-issues the client leaf on every handshake via stdlib's
// GetClientCertificate; trust root is fixed at construction per
// ADR-052 §Risks "CA rotation pain".
func (c *Config) LoadScheddClientTLSWithPrefixAndVerifierAndReload(v wire.NodeVerifier, reload wire.ReloadFunc) (*tls.Config, error) {
	return wire.LoadClientTLSConfigWithPrefixAndVerifierAndReload("schedd_client_", c.ScheddClientCertPath, c.ScheddClientKeyPath, c.ScheddClientCAPath, v, reload)
}

// LoadAdvisoryClientTLS returns the client mTLS config vmmd uses to
// dial apid's advisory listener (ADR-052). Empty cluster returns
// (nil, nil); partial cluster is rejected.
func (c *Config) LoadAdvisoryClientTLS() (*tls.Config, error) {
	return wire.LoadClientTLSConfigWithPrefix("advisory_client_", c.AdvisoryClientCertPath, c.AdvisoryClientKeyPath, c.AdvisoryClientCAPath)
}

// MetricsListener returns the *http.Server timeouts + MaxHeaderBytes
// for vmmd's metrics listener (ADR-122). Each knob falls back to the
// corresponding api.Metrics*SecondsDefault when the TOML field is
// zero. Same shape as cmd/{meterd,schedd}/config.go::MetricsListener
// so a future daemon can lift the helper verbatim.
func (c *Config) MetricsListener() (read, write, idle time.Duration, maxHeaderBytes int64) {
	read = c.MetricsReadTimeout
	if read == 0 {
		read = time.Duration(api.MetricsReadTimeoutSecondsDefault) * time.Second
	}
	write = c.MetricsWriteTimeout
	if write == 0 {
		write = time.Duration(api.MetricsWriteTimeoutSecondsDefault) * time.Second
	}
	idle = c.MetricsIdleTimeout
	if idle == 0 {
		idle = time.Duration(api.MetricsIdleTimeoutSecondsDefault) * time.Second
	}
	maxHeaderBytes = c.MetricsMaxHeaderBytes
	if maxHeaderBytes == 0 {
		maxHeaderBytes = api.DefaultMaxHeaderBytes
	}
	return
}

// LoadConfig reads a TOML file at path and returns the parsed Config with
// defaults filled in. A missing file is not an error if defaults suffice;
// in that case an empty config is returned.
func LoadConfig(path string) (*Config, error) {
	return loadConfig(path, os.ReadFile)
}

// Release checks parse the exact config bytes whose digest they verified.
// The daemon keeps its existing file reader and all normalization/overrides.
func loadConfig(path string, readConfig func(string) ([]byte, error)) (*Config, error) {
	// Size the node from the machine it is on, not from the single-box
	// constants. The old defaults advertised 56,000 MB / 47,600 MB on every
	// host regardless of hardware, so a 16 GiB compute node told schedd it
	// had roughly three times the memory it really has and admission
	// enforced invariant §6.2-2 against a figure the host could not honour.
	// DeriveNodeSizing reproduces the §13 constants exactly on the 64 GB
	// reference box, so this is a generalisation rather than a new policy.
	// Explicit [compute_node] fields and FAAS_* overrides still win below.
	sizing := api.DeriveNodeSizing(hostMemTotalMB(), hostCPUs())
	// Sizing decides what schedd will admit onto this host, so it must be
	// visible without reading the database. "derived" means the host was
	// probed; "single-box-fallback" means detection failed and the legacy
	// constants apply, which on small hardware is the overcommitting case
	// an operator needs to notice.
	sizingSource := "derived"
	if hostMemTotalMB() <= 0 {
		sizingSource = "single-box-fallback"
	}
	slog.Default().Info("vmmd: compute node sizing resolved",
		"source", sizingSource,
		"host_mem_mb", hostMemTotalMB(),
		"host_cpus", hostCPUs(),
		"mem_mb", sizing.MemMB,
		"tenant_slice_max_mb", sizing.TenantSliceMaxMB,
		"tenant_budget_mb", sizing.TenantBudgetMB,
		"admission_ceiling_mb", sizing.AdmissionCeilingMB,
		"non_tenant_reserve_mb", sizing.NonTenantReserveMB,
		"vcpu_slots", sizing.VCPUSlots)
	c := &Config{
		ResourceJournalDir:         "/var/lib/faas/vmmd-resources",
		ResourceJournalVolatileDir: "/run/faas/vmmd-resources",
		FailureReportDir:           "/var/lib/faas/vmmd-failures",
		SocketPath:                 "/run/faas/vmmd.sock",
		RestoreConcurrency:         3,
		// ADR-149 (amended 2026-10-12): on unless vmmd.toml or
		// FAAS_PREPARED_NETWORKS sets 0, or native recovery is on
		// (below), so a node does not depend on an Ansible drop-in to
		// skip network setup on its restores.
		PreparedNetworks: api.DefaultPreparedNetworkCacheSize,
		// ADR-908 (amended 2026-10-12): per-account pmem bases on by
		// default. Bases without the pmem label, filesystems without
		// reflink and native recovery all keep virtio-blk.
		PmemBaseDir: fcvm.PmemBaseDirAuto,
		// On by default since the 2026-10-27 production measurements
		// (ADR-1151, ADR-20261025150000 and ADR-20261026120000
		// amendments): release rollouts re-render vmmd.toml from the
		// manifest, so a node-local TOML edit could not keep them on.
		// vmmd.toml or FAAS_QUIET_PAUSE / FAAS_INVOKE_HOOK_BACKOFF /
		// FAAS_BRIDGE_STREAM_HEADROOM = false turns one off.
		QuietPause:           true,
		InvokeHookBackoff:    true,
		BridgeStreamHeadroom: true,
		// KernelPath is the deprecated host-path default; main.go
		// resolves KernelKey from storagekey.Kernel(fcVersion) after FC
		// detection. The default here keeps pre-#116 vmmd.toml
		// fixtures working until operators migrate.
		KernelPath: "/srv/fc/base/vmlinux-6.1",
		OwnerUser:  "faas-vmmd",
		// Parent-mount registry defaults — see ADR-053 / field docs.
		// Cap=DefaultCap (16), MaxAge=ParentMountMaxAge (30m),
		// Sweep=ParentSweepInterval (30s). Operators dial these
		// for larger fleets; the constants live in pkg/vmmdmount
		// so any other consumer (e.g. a hypothetical test helper)
		// shares the same baseline.
		ParentMountCap:      vmmdmount.DefaultCap,
		ParentMountMaxAge:   vmmdmount.ParentMountMaxAge,
		ParentSweepInterval: 30 * time.Second,
		ComputeNode: ComputeNodeConfig{
			// Defaults match the synthetic default-local row seeded
			// by migration 00024 so single-box dev (no overlay)
			// still has a coherent self-registration on first boot.
			// Operators scaling beyond one box override every
			// [compute_node] field explicitly via vmmd.toml.
			// Sizing now comes from DeriveNodeSizing (above): the
			// 64 GB reference box still resolves to 56_000 / 47_600 /
			// 160, matching the MemStore seed and migration 00123's
			// vcpu_budget > 0 CHECK, while smaller hosts register the
			// capacity they actually have. Heterogeneous fleets can
			// still pin any field via [compute_node] or FAAS_*.
			// vpcpus is the PHYSICAL CPU count. pkg/sched's
			// cpuBudgetMillicores multiplies it by spec §1's
			// CPUOvercommit, so storing the already-overcommitted
			// VCPUSlots here would apply the factor twice. When the
			// host could not be probed, HostCPUs is 0 and the legacy
			// VCPUSlots constant stands in, matching the fallback the
			// rest of this block uses.
			VPCPUs:             vpcpusDefault(sizing),
			MemMB:              sizing.MemMB,
			MaxConcurrency:     200,
			AdmissionCeilingMB: sizing.AdmissionCeilingMB,
			VCPUBudget:         sizing.VCPUSlots,
		},
	}
	preparedNetworksSet := false
	b, err := readConfig(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("vmmd: read %q: %w", path, err)
		}
		// Missing-file path: fall through with c as the defaults-only
		// config. The env-overlay block below applies FAAS_NODE_NAME,
		// FAAS_HOST_BRIDGE_CIDR, FAAS_OVERLAY_INTERFACE,
		// FAAS_VCPU_BUDGET, and FAAS_VMMD_ROLE just as it does on the
		// parsed-TOML path; the role-against-env call happens here too.
		// (Historically this branch early-returned before the env-
		// overlays ran — issue #938 / PR-A exposes that as a bug
		// because FAAS_VCPU_BUDGET=0 silently bypassed the
		// non-positive validator.)
	} else if md, err := toml.Decode(string(b), c); err != nil {
		return nil, fmt.Errorf("vmmd: parse %q: %w", path, err)
	} else {
		preparedNetworksSet = md.IsDefined("prepared_networks")
	}
	c.PreparedNetworksExplicit = preparedNetworksSet
	// The restart adoption switches can also come from the unit environment,
	// so a rollout turns them on per node without editing vmmd.toml
	// (ansible vmmd_adoption_record, vmmd_adopt_running_vms,
	// vmmd_adopt_admitted_runtimes). A set variable overrides the TOML.
	for _, sw := range []struct {
		env string
		dst *bool
	}{
		{"FAAS_VMMD_ADOPTION_RECORD", &c.AdoptionRecord},
		{"FAAS_VMMD_ADOPT_RUNNING_VMS", &c.AdoptRunningVMs},
		{"FAAS_VMMD_ADOPT_ADMITTED_RUNTIMES", &c.AdoptAdmittedRuntimes},
		{"FAAS_VMMD_ADOPT_SANDBOX_SESSIONS", &c.AdoptSandboxSessions},
		{"FAAS_VMMD_ADOPTION_DRIVE_BASE", &c.AdoptionDriveBase},
		{"FAAS_VMMD_SANDBOX_VOLUME_LAZY_LOAD", &c.SandboxVolumeLazyLoad},
		{"FAAS_VMMD_FLAT_TENANT_CGROUPS", &c.FlatTenantCgroups},
	} {
		if v := os.Getenv(sw.env); v != "" {
			on, perr := strconv.ParseBool(v)
			if perr != nil {
				return nil, fmt.Errorf("vmmd: %s must be a boolean (got %q)", sw.env, v)
			}
			*sw.dst = on
		}
	}
	if c.SandboxVolumeBackupEvery, err = api.ParseSandboxVolumeBackupSec(os.Getenv("FAAS_SANDBOX_VOLUME_BACKUP_SEC")); err != nil {
		return nil, fmt.Errorf("vmmd: %w", err)
	}
	c.VolumeReadCacheGB = api.VolumeReadCacheDefaultGB
	if v := strings.TrimSpace(os.Getenv("FAAS_VMMD_VOLUME_READ_CACHE_GB")); v != "" {
		if c.VolumeReadCacheGB, err = strconv.Atoi(v); err != nil || c.VolumeReadCacheGB < 0 {
			return nil, fmt.Errorf("vmmd: FAAS_VMMD_VOLUME_READ_CACHE_GB must be a whole number of GB (got %q)", v)
		}
	}
	if v := strings.TrimSpace(os.Getenv("FAAS_VMMD_KERNEL_DIGEST")); v != "" {
		c.KernelDigest = v
	}
	// ADR-171 amendment 2: code-run templates need the private native tree;
	// the compute role sets it per node without editing vmmd.toml.
	if v := strings.TrimSpace(os.Getenv("FAAS_VMMD_NATIVE_RUNTIME_SNAPSHOT_ROOT")); v != "" {
		c.NativeRuntimeSnapshotRoot = v
	}
	if c.KernelDigest != "" && storagekey.KernelForDigest("v", c.KernelDigest) == "" {
		return nil, fmt.Errorf("vmmd: kernel_digest must be 64 hexadecimal characters (got %q)", c.KernelDigest)
	}
	// Native recovery refuses the cache until its claims are journaled
	// (ADR-568), so the default must not stop such a node from starting.
	if c.NativeProcessRecovery && !preparedNetworksSet {
		c.PreparedNetworks = 0
	}
	if c.AdoptAdmittedRuntimes && !c.AdoptRunningVMs {
		return nil, errors.New("vmmd: adopt_admitted_runtimes requires adopt_running_vms = true")
	}
	if c.AdoptSandboxSessions && !c.AdoptRunningVMs {
		return nil, errors.New("vmmd: adopt_sandbox_sessions requires adopt_running_vms = true")
	}
	if c.FlatTenantCgroups && c.NativeProcessRecovery {
		return nil, errors.New("vmmd: flat_tenant_cgroups is not supported with native_process_recovery")
	}
	if err := validateAdoptionConfig(c.AdoptionRecord, c.AdoptRunningVMs, c.NativeProcessRecovery); err != nil {
		return nil, err
	}
	if err := validateNativeSnapshotPublicationConfig(c.NativeProcessRecovery, c.NativeSnapshotPublicationRoot); err != nil {
		return nil, err
	}
	if err := validateNativeImageStagingConfig(c.NativeProcessRecovery, c.NativeImageStagingRoot); err != nil {
		return nil, err
	}
	if err := validateNativeRuntimeCaptureConfig(c); err != nil {
		return nil, err
	}
	if err := validateNativeQualificationCaptureConfig(c); err != nil {
		return nil, err
	}
	// Gate-B: resolve Role AFTER toml.Unmarshal so the post-decode
	// c.Role is consulted against FAAS_VMMD_ROLE. Setting Role in
	// the defaults-struct literal lets toml.Unmarshal overwrite it,
	// which would silently make the env override dead. The role
	// gate at boot calls role.Require to refuse to start under the
	// wrong box shape.
	c.Role = role.FromConfig(string(c.Role), "FAAS_VMMD_ROLE")
	// The reserve subtracted above assumed the single-box shape, which
	// charges this host the full §13 control-plane slice (Postgres, apid,
	// meterd, githubd, gatewayd-public). Under RoleComputeOnly none of
	// those daemons may even start, so re-derive with the compute-only
	// reserve now that the role is known. Only fields still holding the
	// single-box default are replaced: an explicit [compute_node] value in
	// vmmd.toml, and the FAAS_COMPUTE_* overlay applied further down, both
	// stay authoritative. The reserve funds the node's provisioned reserved
	// builder slots (FAAS_BUILDER_RESERVED_SLOTS, ADR-20261118154632
	// amendment 1), as node_join's sizing does.
	if c.Role == role.RoleComputeOnly {
		builderReserved := builderslots.ReservedFromEnv(os.Getenv)
		computeSizing := api.DeriveNodeSizingForRoleWithBuilders(hostMemTotalMB(), hostCPUs(), api.NodeShapeComputeOnly, builderReserved)
		if c.ComputeNode.AdmissionCeilingMB == sizing.AdmissionCeilingMB {
			c.ComputeNode.AdmissionCeilingMB = computeSizing.AdmissionCeilingMB
		}
		slog.Default().Info("vmmd: compute node sizing re-derived for role",
			"role", string(c.Role),
			"builder_reserved_slots", builderReserved,
			"non_tenant_reserve_mb", computeSizing.NonTenantReserveMB,
			"tenant_slice_max_mb", computeSizing.TenantSliceMaxMB,
			"tenant_budget_mb", computeSizing.TenantBudgetMB,
			"admission_ceiling_mb", computeSizing.AdmissionCeilingMB,
			"single_box_admission_ceiling_mb", sizing.AdmissionCeilingMB)
	}
	// Mega-PR-A (issue #911 / ADR-110 PR-1): env-var overlay for
	// [compute_node].name so the systemd drop-in (deploy/ansible/
	// roles/vmmd_service/files/faas-vmmd.service.d/
	// 99-faas-node-name.conf) can override the TOML value on every
	// box. The vmmd ComputeNode self-registration (cmd/vmmd/register.go)
	// writes this name into compute_nodes.name at startup, so the
	// env overlay is the load-bearing identity for the multi-box
	// handshake. Empty keeps the TOML value (single-box dev back-
	// compat — short hostname).
	if v := os.Getenv("FAAS_NODE_NAME"); v != "" {
		c.ComputeNode.NodeName = v
	}
	// Public multi-box deployment overlay: keep the bind target and the
	// routable dial target in deployment-owned systemd drop-ins rather than
	// asking an operator to patch compute_nodes.target_url by hand. The two
	// values intentionally remain separate: vmmd may bind to 0.0.0.0 while
	// schedd/gatewayd must dial a routable address for this host.
	if v := os.Getenv("FAAS_VMMD_LISTEN_ADDR"); v != "" {
		c.ListenAddr = v
	}
	if v := os.Getenv("FAAS_VMMD_TARGET_URL"); v != "" {
		c.ComputeNode.TargetURL = v
	}
	if v := os.Getenv("FAAS_FORWARD_TARGET_URL"); v != "" {
		c.ComputeNode.ForwardTargetURL = v
	}
	// Mega-PR-B (issue #911 / ADR-110 Tier-1 BLOCKING Commit 1):
	// env-var overlay for [compute_node].host_bridge_cidr so the
	// per-host bridge CIDR is configurable without a TOML edit
	// (mirrors the FAAS_NODE_NAME pattern above). The default
	// single-host bridge CIDR lives in pkg/api.DefaultHostBridgeCIDR().
	// Empty keeps the TOML value (or the api default when TOML is
	// also empty).
	if v := os.Getenv("FAAS_HOST_BRIDGE_CIDR"); v != "" {
		c.ComputeNode.HostBridgeCIDR = v
	}
	if v := os.Getenv("FAAS_PUBLIC_IFACE"); v != "" {
		c.ComputeNode.PublicIface = v
	}
	if v := os.Getenv("FAAS_TENANT_EGRESS_IFACE"); v != "" {
		c.ComputeNode.TenantEgressIface = v
	}
	if strings.TrimSpace(os.Getenv("FAAS_TENANT_IPV6")) == "1" {
		c.ComputeNode.TenantIPv6 = true
	}
	if v := os.Getenv("FAAS_AGENT_GATEWAY_UPLINK_IFACE"); v != "" {
		c.ComputeNode.AgentGatewayUplinkIface = v
	}
	if v := os.Getenv("FAAS_AGENT_GATEWAY_UPLINK_CIDR"); v != "" {
		c.ComputeNode.AgentGatewayUplinkCIDR = v
	}
	if v := os.Getenv("FAAS_AGENT_GATEWAY_UPLINK_CIDR6"); v != "" {
		c.ComputeNode.AgentGatewayUplinkCIDR6 = v
	}
	if v := os.Getenv("FAAS_PRIVATE_INGRESS_CIDRS"); v != "" {
		c.ComputeNode.PrivateIngressCIDRs = splitNonEmpty(v)
	}
	if v := os.Getenv("FAAS_PUBLIC_INGRESS_CIDRS"); v != "" {
		c.ComputeNode.PublicIngressCIDRs = splitNonEmpty(v)
	}
	if v := os.Getenv("FAAS_PRIVATE_CONTROL_INGRESS_CIDRS"); v != "" {
		c.ComputeNode.PrivateControlIngressCIDRs = splitNonEmpty(v)
	}
	if v := os.Getenv("FAAS_PRIVATE_PEER_INGRESS_CIDRS"); v != "" {
		c.ComputeNode.PrivatePeerIngressCIDRs = splitNonEmpty(v)
	}
	if v := os.Getenv("FAAS_PRIVATE_PEER_INGRESS_TCP_PORTS"); v != "" {
		ports, perr := parseTCPPorts(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_PRIVATE_PEER_INGRESS_TCP_PORTS %q invalid: %w", v, perr)
		}
		c.ComputeNode.PrivatePeerIngressTCPPorts = ports
	}
	if v := os.Getenv("FAAS_TANG_INGRESS_CIDRS"); v != "" {
		c.ComputeNode.TangIngressCIDRs = splitNonEmpty(v)
	}
	if v := os.Getenv("FAAS_TANG_INGRESS_TCP_PORTS"); v != "" {
		ports, perr := parseTCPPorts(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_TANG_INGRESS_TCP_PORTS %q invalid: %w", v, perr)
		}
		c.ComputeNode.TangIngressTCPPorts = ports
	}
	if v := os.Getenv("FAAS_PUBLIC_ENTRY_ADDRS"); v != "" {
		c.ComputeNode.PublicEntryAddrs = splitNonEmpty(v)
	}
	if v := os.Getenv("FAAS_PUBLIC_ENTRY_HTTP"); v != "" {
		c.ComputeNode.PublicEntryNoHTTP = strings.EqualFold(strings.TrimSpace(v), "off")
	}
	if v := os.Getenv("FAAS_PEER_ENTRY_ADDRS"); v != "" {
		c.ComputeNode.PeerEntryAddrs = splitNonEmpty(v)
	}
	if v := os.Getenv("FAAS_PRIVATE_INGRESS_TCP_PORTS"); v != "" {
		ports, perr := parseTCPPorts(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_PRIVATE_INGRESS_TCP_PORTS %q invalid: %w", v, perr)
		}
		c.ComputeNode.PrivateIngressTCPPorts = ports
	}
	// PR scale-out tier-1 residual (issue #911 / ADR-110 / Gap #5):
	// env-var overlay for [compute_node].overlay_interface so
	// operators with multiple NICs can pin the overlay detector
	// without editing vmmd.toml on every box. Mirrors the
	// FAAS_HOST_BRIDGE_CIDR pattern above. Empty keeps the TOML
	// value (or the auto-detect default when TOML is also empty).
	if v := os.Getenv("FAAS_OVERLAY_INTERFACE"); v != "" {
		c.ComputeNode.OverlayInterface = v
	}
	if v := os.Getenv("FAAS_OVERLAY_IP"); v != "" {
		c.ComputeNode.OverlayIP = v
	}
	if v := os.Getenv("FAAS_PRIVATE_NETWORK_TRANSPORT_ENABLED"); v != "" {
		parsed, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_PRIVATE_NETWORK_TRANSPORT_ENABLED %q invalid: %w", v, perr)
		}
		c.ComputeNode.PrivateNetworkTransportEnabled = parsed
	}
	if v := os.Getenv("FAAS_SERVICE_TCP_ENABLED"); v != "" {
		parsed, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SERVICE_TCP_ENABLED %q invalid: %w", v, perr)
		}
		c.ComputeNode.ServiceTCPEnabled = parsed
	}
	// ADR-1027: Ansible sets it from the manifest's managed_postgres.app_route,
	// with the nftables role's faas_database_route_enabled.
	if v := os.Getenv("FAAS_VMMD_DATABASE_ROUTE_ENABLED"); v != "" {
		parsed, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_VMMD_DATABASE_ROUTE_ENABLED %q invalid: %w", v, perr)
		}
		c.ComputeNode.DatabaseRouteEnabled = parsed
	}
	if v, ok := os.LookupEnv("FAAS_VMMD_INTERNAL_EGRESS_CIDRS"); ok {
		c.ComputeNode.InternalEgressCIDRs = splitCommaList(v)
	}
	if v, ok := os.LookupEnv("FAAS_VMMD_INTERNAL_EGRESS_HOSTS"); ok {
		c.ComputeNode.InternalEgressHosts = splitCommaList(v)
	}
	if _, err := parseInternalEgressCIDRs(c.ComputeNode.InternalEgressCIDRs); err != nil {
		return nil, err
	}
	if v := os.Getenv("FAAS_PRIVATE_NETWORK_TRANSPORT_MTU"); v != "" {
		mtu, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("vmmd: invalid private transport MTU: %w", err)
		}
		c.ComputeNode.PrivateNetworkTransportMTU = mtu
	}
	if v := os.Getenv("FAAS_PRIVATE_NETWORK_TRANSPORT_INTERFACE"); v != "" {
		c.ComputeNode.PrivateNetworkTransportInterface = v
	}
	if v := os.Getenv("FAAS_PRIVATE_NETWORK_TRANSPORT_PEERS"); v != "" {
		c.ComputeNode.PrivateNetworkTransportPeers = splitNonEmpty(v)
	}
	// Production capacity is host-specific. The manifest renderer cannot own
	// these values because one fleet can contain different machine sizes, so
	// node_join derives them from Ansible facts and publishes this drop-in
	// contract. Apply the whole set after TOML parsing so vmmd registration and
	// the operator's pre-registration use the same physical host limits instead
	// of falling back to the legacy 160-vCPU / 56-GB single-box defaults.
	capacityOverlays := []struct {
		name string
		dst  *int
	}{
		{name: "FAAS_COMPUTE_VCPUS", dst: &c.ComputeNode.VPCPUs},
		{name: "FAAS_COMPUTE_MEM_MB", dst: &c.ComputeNode.MemMB},
		{name: "FAAS_COMPUTE_MAX_CONCURRENCY", dst: &c.ComputeNode.MaxConcurrency},
		{name: "FAAS_COMPUTE_ADMISSION_CEILING_MB", dst: &c.ComputeNode.AdmissionCeilingMB},
		{name: "FAAS_VCPU_BUDGET", dst: &c.ComputeNode.VCPUBudget},
	}
	for _, overlay := range capacityOverlays {
		if v := os.Getenv(overlay.name); v != "" {
			n, perr := strconv.Atoi(v)
			if perr != nil || n <= 0 {
				return nil, fmt.Errorf("vmmd: %s %q must be a positive integer", overlay.name, v)
			}
			*overlay.dst = n
		}
	}
	if v := os.Getenv("FAAS_PREPARED_NETWORKS"); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil || n < 0 || n > api.MaxPreparedNetworkCacheSize {
			return nil, fmt.Errorf("vmmd: FAAS_PREPARED_NETWORKS must be between 0 and %d", api.MaxPreparedNetworkCacheSize)
		}
		c.PreparedNetworks = n
		c.PreparedNetworksExplicit = true
	}
	if v := os.Getenv("FAAS_PREPARED_SANDBOX_NETWORKS"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_PREPARED_SANDBOX_NETWORKS must be a boolean (got %q)", v)
		}
		c.PreparedSandboxNetworks = enabled
	}
	if v := os.Getenv("FAAS_RESTORE_CONCURRENCY"); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil || n < 1 || n > 64 {
			return nil, fmt.Errorf("vmmd: FAAS_RESTORE_CONCURRENCY must be between 1 and 64")
		}
		c.RestoreConcurrency = n
	}
	if v := os.Getenv("FAAS_RESTORE_PREFETCH"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_RESTORE_PREFETCH must be a boolean (got %q)", v)
		}
		c.DisableRestorePrefetch = !enabled
	}
	if v := os.Getenv("FAAS_QUIET_PAUSE"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_QUIET_PAUSE must be a boolean (got %q)", v)
		}
		c.QuietPause = enabled
	}
	if v := os.Getenv("FAAS_QUIET_PAUSE_OBSERVE"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_QUIET_PAUSE_OBSERVE must be a boolean (got %q)", v)
		}
		c.QuietPauseObserve = enabled
	}
	if v := os.Getenv("FAAS_IDLE_LADDER"); v != "" {
		c.IdleLadder = v
	}
	if v := os.Getenv("FAAS_IDLE_LADDER_APPS"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_IDLE_LADDER_APPS must be a boolean (got %q)", v)
		}
		c.IdleLadderApps = enabled
	}
	if v := os.Getenv("FAAS_IDLE_LADDER_COMPRESS"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_IDLE_LADDER_COMPRESS must be a boolean (got %q)", v)
		}
		c.IdleLadderCompress = enabled
	}
	idleLadder, ierr := parseIdleLadderMode(c.IdleLadder)
	if ierr != nil {
		return nil, ierr
	}
	c.IdleLadder = idleLadder
	if c.IdleLadder == idleLadderOn && !c.QuietPause {
		return nil, fmt.Errorf("vmmd: idle_ladder = on needs quiet_pause on (FAAS_IDLE_LADDER, FAAS_QUIET_PAUSE)")
	}
	if c.IdleLadderApps && c.IdleLadder != idleLadderOn {
		return nil, fmt.Errorf("vmmd: idle_ladder_apps needs idle_ladder = on (FAAS_IDLE_LADDER_APPS, FAAS_IDLE_LADDER)")
	}
	if c.IdleLadderCompress && c.IdleLadder != idleLadderOn {
		return nil, fmt.Errorf("vmmd: idle_ladder_compress needs idle_ladder = on (FAAS_IDLE_LADDER_COMPRESS, FAAS_IDLE_LADDER)")
	}
	if v := os.Getenv("FAAS_VMMD_AGENT_WAIT_PAUSE"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_VMMD_AGENT_WAIT_PAUSE must be a boolean (got %q)", v)
		}
		c.AgentWaitPause = enabled
	}
	if v, ok := os.LookupEnv("FAAS_CPU_TEMPLATE"); ok {
		c.CPUTemplate = strings.TrimSpace(v)
	}
	if !fcvm.ValidCPUTemplate(c.CPUTemplate) {
		return nil, fmt.Errorf("vmmd: cpu_template %q is not one of %s (empty for none)", c.CPUTemplate, strings.Join(fcvm.CPUTemplateNames(), ", "))
	}
	if v := os.Getenv("FAAS_RUNTIME_SECRET_BINDING_REQUIRED"); v != "" {
		required, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_RUNTIME_SECRET_BINDING_REQUIRED must be a boolean (got %q)", v)
		}
		c.RequireSecretBinding = required
	}
	if v, ok := os.LookupEnv("FAAS_RUNTIME_SECRET_SIGNATURE_KEYS_FILE"); ok {
		c.RuntimeSecretSignatureKeysFile = strings.TrimSpace(v)
	}
	if v := os.Getenv("FAAS_RUNTIME_SECRET_SIGNATURE_REQUIRED"); v != "" {
		required, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_RUNTIME_SECRET_SIGNATURE_REQUIRED must be a boolean (got %q)", v)
		}
		c.RequireRuntimeSecretSignatures = required
	}
	if v := os.Getenv("FAAS_SEAL_DOMAIN_RUNTIME_CONTRACTED"); v != "" {
		contracted, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SEAL_DOMAIN_RUNTIME_CONTRACTED must be a boolean (got %q)", v)
		}
		c.RuntimeSealDomainContracted = contracted
	}
	if v := os.Getenv("FAAS_SEAL_DOMAIN_RUNTIME_RETIRED"); v != "" {
		retired, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SEAL_DOMAIN_RUNTIME_RETIRED must be a boolean (got %q)", v)
		}
		c.RuntimeSealDomainRetired = retired
	}
	if v := os.Getenv("FAAS_SEAL_DOMAIN_BUILD_RETIRED"); v != "" {
		retired, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SEAL_DOMAIN_BUILD_RETIRED must be a boolean (got %q)", v)
		}
		c.BuildSealDomainRetired = retired
	}
	if c.RequireRuntimeSecretSignatures && c.RuntimeSecretSignatureKeysFile == "" {
		return nil, errors.New("vmmd: requiring runtime secret signatures needs runtime_secret_signature_keys_file (FAAS_RUNTIME_SECRET_SIGNATURE_KEYS_FILE)")
	}
	if v := os.Getenv("FAAS_BRIDGE_STREAM_HEADROOM"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_BRIDGE_STREAM_HEADROOM must be a boolean (got %q)", v)
		}
		c.BridgeStreamHeadroom = enabled
	}
	for _, knob := range []struct {
		env, key string
		value    *int
	}{
		{"FAAS_STREAM_BRIDGE_GOMAXPROCS", "stream_bridge_gomaxprocs", &c.StreamBridgeGOMAXPROCS},
		{"FAAS_STREAM_BRIDGE_GOGC", "stream_bridge_gogc", &c.StreamBridgeGOGC},
	} {
		if v := os.Getenv(knob.env); v != "" {
			n, perr := strconv.Atoi(v)
			if perr != nil {
				return nil, fmt.Errorf("vmmd: %s must be an integer (got %q)", knob.env, v)
			}
			*knob.value = n
		}
		if *knob.value < 0 {
			return nil, fmt.Errorf("vmmd: %s (%s) must be 0 for Go's default or a positive integer (got %d)", knob.key, knob.env, *knob.value)
		}
	}
	if v := os.Getenv("FAAS_VMMD_LOCAL_DATA_SOCKET"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_VMMD_LOCAL_DATA_SOCKET must be a boolean (got %q)", v)
		}
		c.LocalDataSocket = enabled
	}
	if v := os.Getenv("FAAS_INVOKE_HOOK_BACKOFF"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_INVOKE_HOOK_BACKOFF must be a boolean (got %q)", v)
		}
		c.InvokeHookBackoff = enabled
	}
	if v := os.Getenv("FAAS_RESTORE_RESEED_THREAD"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_RESTORE_RESEED_THREAD must be a boolean (got %q)", v)
		}
		c.RestoreReseedThread = enabled
	}
	if v, ok := os.LookupEnv("FAAS_PMEM_BASE_DIR"); ok {
		c.PmemBaseDir = v
	}
	if v := os.Getenv("FAAS_FREE_PAGE_REPORTING"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_FREE_PAGE_REPORTING must be a boolean (got %q)", v)
		}
		c.DisableFreePageReporting = !enabled
	}
	if v := os.Getenv("FAAS_RESTORE_CLOCK_REALTIME"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_RESTORE_CLOCK_REALTIME must be a boolean (got %q)", v)
		}
		c.DisableRestoreClockRealtime = !enabled
	}
	if v := os.Getenv("FAAS_SANDBOX_DIFF_SNAPSHOTS"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SANDBOX_DIFF_SNAPSHOTS must be a boolean (got %q)", v)
		}
		c.SandboxDiffSnapshots = enabled
	}
	if v := os.Getenv("FAAS_SANDBOX_LIVE_MOVE"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SANDBOX_LIVE_MOVE must be a boolean (got %q)", v)
		}
		c.SandboxLiveMove = enabled
	}
	// Without Diff captures each round of a move would stop the guest for its
	// whole memory.
	c.SandboxDiffSnapshots = c.SandboxDiffSnapshots || c.SandboxLiveMove
	if v := os.Getenv("FAAS_SANDBOX_CAPTURE_DELTAS"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SANDBOX_CAPTURE_DELTAS must be a boolean (got %q)", v)
		}
		c.SandboxCaptureDeltas = enabled
	}
	if v := os.Getenv("FAAS_SANDBOX_DEAD_GUEST_KILL"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SANDBOX_DEAD_GUEST_KILL must be a boolean (got %q)", v)
		}
		c.SandboxDeadGuestKill = enabled
	}
	if v := os.Getenv("FAAS_SANDBOX_FREEZE_RECLAIM"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SANDBOX_FREEZE_RECLAIM must be a boolean (got %q)", v)
		}
		c.SandboxFreezeReclaim = enabled
	}
	if v := os.Getenv("FAAS_SANDBOX_RECLAIM_WATERMARK_PERCENT"); v != "" {
		pct, perr := strconv.Atoi(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SANDBOX_RECLAIM_WATERMARK_PERCENT must be an integer (got %q)", v)
		}
		c.SandboxReclaimWatermarkPercent = pct
	}
	if v := os.Getenv("FAAS_SANDBOX_FREEZE_DROP_CACHES"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SANDBOX_FREEZE_DROP_CACHES must be a boolean (got %q)", v)
		}
		c.SandboxFreezeDropCaches = enabled
	}
	if c.SandboxReclaimWatermarkPercent < 0 || c.SandboxReclaimWatermarkPercent > api.SandboxReclaimWatermarkPercentMax {
		return nil, fmt.Errorf("vmmd: sandbox reclaim watermark %d%% is outside 0..%d", c.SandboxReclaimWatermarkPercent, api.SandboxReclaimWatermarkPercentMax)
	}
	if v := os.Getenv("FAAS_SANDBOX_CPU_SLICE"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SANDBOX_CPU_SLICE must be a boolean (got %q)", v)
		}
		c.SandboxCPUSlice = enabled
	}
	if v := os.Getenv("FAAS_SANDBOX_CORE_SCHEDULING"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_SANDBOX_CORE_SCHEDULING must be a boolean (got %q)", v)
		}
		c.SandboxCoreScheduling = enabled
	}
	if v := os.Getenv("FAAS_RELEASE_CONNECTIONS_ON_DESTROY"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_RELEASE_CONNECTIONS_ON_DESTROY must be a boolean (got %q)", v)
		}
		c.DisableReleaseConnectionsOnDestroy = !enabled
	}
	// A shared acceptance host runs several vmmd builds over time; each test
	// run points its own vmmd at a private journal so a record written by a
	// newer build cannot stop an older one from starting.
	if v := os.Getenv("FAAS_VMMD_RESOURCE_JOURNAL_DIR"); v != "" {
		if !filepath.IsAbs(v) {
			return nil, fmt.Errorf("vmmd: FAAS_VMMD_RESOURCE_JOURNAL_DIR must be absolute (got %q)", v)
		}
		c.ResourceJournalDir = v
		c.ResourceJournalVolatileDir = ""
	}
	if v, ok := os.LookupEnv("FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_DIR"); ok {
		if v != "" && !filepath.IsAbs(v) {
			return nil, fmt.Errorf("vmmd: FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_DIR must be absolute (got %q)", v)
		}
		c.ResourceJournalVolatileDir = v
	}
	if v := os.Getenv("FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_WRITES"); v != "" {
		enabled, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, fmt.Errorf("vmmd: FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_WRITES must be a boolean (got %q)", v)
		}
		c.ResourceJournalVolatileWrites = enabled
	}
	if c.ResourceJournalVolatileWrites && c.ResourceJournalVolatileDir == "" {
		return nil, errors.New("vmmd: resource_journal_volatile_writes needs resource_journal_volatile_dir")
	}
	if c.RestoreConcurrency < 1 || c.RestoreConcurrency > 64 {
		return nil, fmt.Errorf("vmmd: restore_concurrency must be between 1 and 64 (got %d)", c.RestoreConcurrency)
	}
	// Issue #938 / PR-A: reject non-positive TOML values for
	// [compute_node].vcpu_budget at LoadConfig rather than letting them
	// reach the upsert (where migration 00123's CHECK constraint would
	// trip the self-registration fail-closed path). The env-overlay
	// block above already enforces the same rule for FAAS_VCPU_BUDGET.
	// Zero is rejected here even though the struct-default path silently
	// defaults to api.VCPUSlots — a TOML `vcpu_budget = 0` is an
	// explicit operator mistake, not an omitted field.
	//
	// Asymmetry with cmd/vmmd/register.go (review finding #4 on PR #940):
	// LoadConfig rejects <= 0 because that's a valid Go zero value in
	// the TOML-decoded struct; registerComputeNode accepts 0 and falls
	// back to api.VCPUSlots because the test seam
	// (register_test.go:TestRegisterComputeNode_DefaultsVCPUBudgetFromAPI)
	// calls the function directly with the struct-default zero value
	// to pin the omitted-field fallback. The two layers are
	// therefore deliberately inconsistent: LoadConfig = "explicit
	// zero is an operator error", register = "zero is the omitted-
	// field-default sentinel". Unifying them is fine, but pin the
	// test that exercises the fallback before doing so.
	if c.ComputeNode.VCPUBudget <= 0 {
		return nil, fmt.Errorf("vmmd: [compute_node].vcpu_budget must be > 0 (got %d)", c.ComputeNode.VCPUBudget)
	}
	// Issue #900: reject a wildcard [compute_node].target_url at
	// LoadConfig. The bind form `tcp://0.0.0.0:50051` (or `tcp://[::]:50051`)
	// is a valid listen target but NOT a routable dial target — schedd/
	// gatewayd on the second box would dial 0.0.0.0:50051 and resolve to
	// the local host, silently routing wakes to the wrong daemon. The
	// fallback chain in ResolveTargetURL is correct for unset
	// target_url; this gate fires only on the explicit-override slot
	// where the operator copy-pasted the bind form. The error lands
	// where the operator is editing (vmmd.toml) and exits before FC
	// detect, host-key load, or DB connect have spent the operator's
	// time. FQDNs are accepted as-is (the verifier and the dialer
	// resolve them); only an Unspecified IP host is rejected.
	if raw := strings.TrimSpace(c.ComputeNode.TargetURL); raw != "" {
		if wildcard, err := targetURLIsWildcardDial(raw); err != nil {
			return nil, fmt.Errorf("vmmd: [compute_node].target_url %q invalid: %w", raw, err)
		} else if wildcard {
			return nil, fmt.Errorf(
				"vmmd: [compute_node].target_url %q is a bind form (0.0.0.0 / ::) — "+
					"set a routable FQDN or IP for multi-box routing, or use [compute_node].overlay_ip to auto-derive. "+
					"Docs: docs/runbooks/multi-host-rollout.md §3.5",
				raw)
		}
	}
	if raw := strings.TrimSpace(c.ComputeNode.ForwardTargetURL); raw != "" {
		if err := validateForwardTargetURL(raw); err != nil {
			return nil, fmt.Errorf("vmmd: [compute_node].forward_target_url %q invalid: %w", raw, err)
		}
	}
	// Mega-PR-B review M3: validate [compute_node].overlay_cidr
	// against the §11 deny set at config-load time, BEFORE vmmd
	// accepts any traffic or registers with schedd. The render-time
	// panic in pkg/netns.HostPolicy.Render stays as belt-and-braces
	// for programmatic misuse (a future caller could mutate the
	// HostPolicy struct post-load), but operators editing vmmd.toml
	// get a clear startup error naming both CIDRs instead of a
	// crash-loop on the first pg_notify EgressPolicyChanged reload.
	// The validator is the same one the renderer uses — single
	// source of truth for the subset check, no drift between the
	// load-time and render-time gates.
	if overlay := strings.TrimSpace(c.ComputeNode.OverlayCIDR); overlay != "" {
		if err := netns.ValidateOverlayCIDRs([]string{overlay}, netns.NewDefaultDenySet()); err != nil {
			return nil, fmt.Errorf("vmmd: [compute_node].overlay_cidr %q invalid: %w", overlay, err)
		}
	}
	// PR scale-out tier-1 residual (Gap #3): validate the bridge
	// CIDR against the slot-allocator contract — must be a /16 (the
	// only prefix length that leaves room for `fcvm.Allocator` to
	// hand out per-VM /30 leases without spilling into the next
	// host's range). Reject at config-load time with a clear startup
	// error naming the offending CIDR.
	if bridge := strings.TrimSpace(c.ComputeNode.HostBridgeCIDR); bridge != "" {
		if err := validateHostBridgeCIDR(bridge); err != nil {
			return nil, fmt.Errorf("vmmd: [compute_node].host_bridge_cidr %q invalid: %w", bridge, err)
		}
	}
	if iface := strings.TrimSpace(c.ComputeNode.PublicIface); iface != "" {
		if err := validatePublicIface(iface); err != nil {
			return nil, fmt.Errorf("vmmd: [compute_node].public_iface %q invalid: %w", iface, err)
		}
		c.ComputeNode.PublicIface = iface
	}
	if iface := strings.TrimSpace(c.ComputeNode.TenantEgressIface); iface != "" {
		if err := validatePublicIface(iface); err != nil {
			return nil, fmt.Errorf("vmmd: [compute_node].tenant_egress_iface %q invalid: %w", iface, err)
		}
		c.ComputeNode.TenantEgressIface = iface
	}
	if err := validateAgentGatewayUplink6(c.ComputeNode.AgentGatewayUplinkIface, c.ComputeNode.AgentGatewayUplinkCIDR6); err != nil {
		return nil, err
	}
	if err := validateAgentGatewayUplink(c.ComputeNode.AgentGatewayUplinkIface, c.ComputeNode.AgentGatewayUplinkCIDR); err != nil {
		return nil, err
	}
	if mtu := c.ComputeNode.PrivateNetworkTransportMTU; mtu != 0 && (mtu < 576 || mtu > 1500) {
		return nil, fmt.Errorf("vmmd: private_network_transport_mtu must be between 576 and 1500")
	}
	if iface := strings.TrimSpace(c.ComputeNode.PrivateNetworkTransportInterface); iface != "" {
		if err := validatePublicIface(iface); err != nil {
			return nil, fmt.Errorf("vmmd: [compute_node].private_network_transport_interface %q invalid: %w", iface, err)
		}
		c.ComputeNode.PrivateNetworkTransportInterface = iface
	}
	for i, raw := range c.ComputeNode.PrivateNetworkTransportPeers {
		addr, perr := netip.ParseAddr(strings.TrimSpace(raw))
		if perr != nil || !addr.Is4() {
			return nil, fmt.Errorf("vmmd: private_network_transport_peers[%d] %q must be an IPv4 address", i, raw)
		}
		c.ComputeNode.PrivateNetworkTransportPeers[i] = addr.String()
	}
	if c.ComputeNode.PrivateNetworkTransportEnabled && strings.TrimSpace(c.ComputeNode.PrivateNetworkTransportInterface) == "" && strings.TrimSpace(c.ComputeNode.OverlayInterface) == "" {
		return nil, fmt.Errorf("vmmd: private network transport requires private_network_transport_interface or overlay_interface")
	}
	if len(c.ComputeNode.PrivateIngressCIDRs) > 0 && len(c.ComputeNode.PrivateIngressTCPPorts) == 0 {
		return nil, fmt.Errorf("vmmd: private_ingress_cidrs requires private_ingress_tcp_ports")
	}
	if len(c.ComputeNode.PrivateIngressTCPPorts) > 0 && len(c.ComputeNode.PrivateIngressCIDRs) == 0 {
		return nil, fmt.Errorf("vmmd: private_ingress_tcp_ports requires private_ingress_cidrs")
	}
	for i, raw := range c.ComputeNode.PrivateIngressCIDRs {
		prefix, perr := netip.ParsePrefix(strings.TrimSpace(raw))
		if perr != nil {
			return nil, fmt.Errorf("vmmd: private_ingress_cidrs[%d] %q invalid: %w", i, raw, perr)
		}
		c.ComputeNode.PrivateIngressCIDRs[i] = prefix.Masked().String()
	}
	for _, port := range c.ComputeNode.PrivateIngressTCPPorts {
		if port < 1 || port > 65535 {
			return nil, fmt.Errorf("vmmd: private_ingress_tcp_ports contains invalid TCP port %d", port)
		}
	}
	if err := validatePrivatePeerIngress(&c.ComputeNode); err != nil {
		return nil, err
	}
	for i, raw := range c.ComputeNode.PublicIngressCIDRs {
		prefix, perr := netip.ParsePrefix(strings.TrimSpace(raw))
		if perr != nil {
			return nil, fmt.Errorf("vmmd: public_ingress_cidrs[%d] %q invalid: %w", i, raw, perr)
		}
		c.ComputeNode.PublicIngressCIDRs[i] = prefix.Masked().String()
	}
	if err := validatePublicEntryAddrs(c.ComputeNode); err != nil {
		return nil, err
	}
	return c, nil
}

// validatePublicEntryAddrs holds each entry address to the form the nftables
// role writes verbatim, so the boot policy and vmmd's runtime policy stay
// byte-identical.
func validatePublicEntryAddrs(cfg ComputeNodeConfig) error {
	for i, raw := range cfg.PublicEntryAddrs {
		addr, err := netip.ParseAddr(raw)
		if err != nil {
			return fmt.Errorf("vmmd: public_entry_addrs[%d] %q invalid: %w", i, raw, err)
		}
		if addr.Zone() != "" || addr.Is4In6() || addr.String() != raw {
			return fmt.Errorf("vmmd: public_entry_addrs[%d] %q must be a plain address in canonical form (%s)", i, raw, addr.Unmap().WithZone(""))
		}
	}
	for i, raw := range cfg.PeerEntryAddrs {
		addr, err := netip.ParseAddr(raw)
		if err != nil {
			return fmt.Errorf("vmmd: peer_entry_addrs[%d] %q invalid: %w", i, raw, err)
		}
		if !addr.Is4() || addr.String() != raw {
			return fmt.Errorf("vmmd: peer_entry_addrs[%d] %q must be a plain IPv4 address in canonical form", i, raw)
		}
		if slices.Contains(cfg.PublicEntryAddrs, raw) {
			return fmt.Errorf("vmmd: peer_entry_addrs[%d] %q is this node's own entry address", i, raw)
		}
	}
	return nil
}

func validateAdoptionConfig(record, adopt, nativeRecovery bool) error {
	if adopt && !record {
		return errors.New("vmmd: adopt_running_vms requires adoption_record = true")
	}
	if adopt && nativeRecovery {
		return errors.New("vmmd: adopt_running_vms is not available with native_process_recovery")
	}
	return nil
}

func validateNativeSnapshotPublicationConfig(nativeRecovery bool, root string) error {
	return validateNativePrivateRootConfig(nativeRecovery, root, "native_snapshot_publication_root")
}

// The native producer needs its publication journal and persistent output
// staging; without them every capture would refuse at preflight.
func validateNativeRuntimeCaptureConfig(c *Config) error {
	if root := c.NativeRuntimeSnapshotRoot; root != "" && (!filepath.IsAbs(root) || filepath.Clean(root) != root || root == string(filepath.Separator)) {
		return errors.New("vmmd: native_runtime_snapshot_root must be a clean absolute non-root path")
	}
	if c.NativeLaunchOwnerRecords && !c.NativeProcessRecovery {
		return errors.New("vmmd: native_launch_owner_records requires native_process_recovery = true")
	}
	if !c.NativeRuntimeCapture {
		return nil
	}
	if !c.NativeProcessRecovery || c.NativeSnapshotPublicationRoot == "" || c.NativeImageStagingRoot == "" || c.NativeRuntimeSnapshotRoot == "" {
		return errors.New("vmmd: native_runtime_capture requires native_process_recovery = true, native_snapshot_publication_root, native_image_staging_root and native_runtime_snapshot_root")
	}
	return nil
}

// Qualification capture publishes through the native producer and restores
// through the journal-backed lifecycle; without them every attempt would be
// refused after a candidate had already booted.
func validateNativeQualificationCaptureConfig(c *Config) error {
	if !c.NativeQualificationCapture {
		return nil
	}
	if !c.NativeProcessRecovery || c.NativeSnapshotPublicationRoot == "" || c.NativeImageStagingRoot == "" {
		return fmt.Errorf("vmmd: native_qualification_capture requires native_process_recovery = true, native_snapshot_publication_root and native_image_staging_root")
	}
	return nil
}

func validateNativeImageStagingConfig(nativeRecovery bool, root string) error {
	return validateNativePrivateRootConfig(nativeRecovery, root, "native_image_staging_root")
}

func validateNativePrivateRootConfig(nativeRecovery bool, root, field string) error {
	if root == "" {
		return nil
	}
	if !nativeRecovery {
		return fmt.Errorf("vmmd: %s requires native_process_recovery = true", field)
	}
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == string(filepath.Separator) {
		return fmt.Errorf("vmmd: %s must be a clean absolute non-root path", field)
	}
	return nil
}

func splitNonEmpty(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func parseTCPPorts(raw string) ([]int, error) {
	parts := splitNonEmpty(raw)
	ports := make([]int, 0, len(parts))
	for _, part := range parts {
		port, err := strconv.Atoi(part)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("%q must be an integer from 1 through 65535", part)
		}
		ports = append(ports, port)
	}
	if len(ports) == 0 {
		return nil, fmt.Errorf("must contain at least one TCP port")
	}
	return ports, nil
}

func validatePublicIface(iface string) error {
	// Linux IFNAMSIZ includes the trailing NUL, so an interface name can use
	// at most 15 bytes. Restrict the deployment value to the kernel's normal
	// interface-name alphabet before it reaches nftables or systemd logs.
	if iface == "" {
		return fmt.Errorf("must not be empty")
	}
	if len(iface) > 15 {
		return fmt.Errorf("must be at most 15 bytes")
	}
	for _, r := range iface {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == ':' {
			continue
		}
		return fmt.Errorf("contains unsupported character %q", r)
	}
	return nil
}

// validateAgentGatewayUplink checks a node-placed agent gateway's uplink:
// both fields or neither, a valid interface name and a private IPv4 prefix.
func validateAgentGatewayUplink(iface, cidr string) error {
	iface, cidr = strings.TrimSpace(iface), strings.TrimSpace(cidr)
	if iface == "" && cidr == "" {
		return nil
	}
	if iface == "" || cidr == "" {
		return errors.New("vmmd: FAAS_AGENT_GATEWAY_UPLINK_IFACE and FAAS_AGENT_GATEWAY_UPLINK_CIDR go together")
	}
	if err := validatePublicIface(iface); err != nil {
		return fmt.Errorf("vmmd: FAAS_AGENT_GATEWAY_UPLINK_IFACE %q invalid: %w", iface, err)
	}
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || !prefix.Addr().Is4() || !prefix.Addr().IsPrivate() {
		return fmt.Errorf("vmmd: FAAS_AGENT_GATEWAY_UPLINK_CIDR %q must be a private IPv4 prefix", cidr)
	}
	return nil
}

// validateAgentGatewayUplink6 checks the uplink's IPv6 link: it needs the
// uplink interface, and is a ULA prefix (agentproxy.UplinkIPv6Prefix).
func validateAgentGatewayUplink6(iface, cidr string) error {
	cidr = strings.TrimSpace(cidr)
	if cidr == "" {
		return nil
	}
	if strings.TrimSpace(iface) == "" {
		return errors.New("vmmd: FAAS_AGENT_GATEWAY_UPLINK_CIDR6 needs FAAS_AGENT_GATEWAY_UPLINK_IFACE")
	}
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || !prefix.Addr().Is6() || prefix.Addr().Is4In6() || !prefix.Addr().IsPrivate() {
		return fmt.Errorf("vmmd: FAAS_AGENT_GATEWAY_UPLINK_CIDR6 %q must be a unique-local IPv6 prefix", cidr)
	}
	return nil
}

// runtimeHostPolicy seeds the policy vmmd re-renders after every VM cache
// mutation. serviceHTTPS mirrors whether the private service HTTPS listener
// is staged on this node (ADR-576 keeps service-address :443 off otherwise).
func runtimeHostPolicy(cfg ComputeNodeConfig, bridge netip.Prefix, serviceHTTPS bool) netns.HostPolicy {
	policy := netns.DefaultHostPolicy
	if iface := strings.TrimSpace(cfg.PublicIface); iface != "" {
		policy.PublicIface = iface
	}
	policy.TenantEgressIface = strings.TrimSpace(cfg.TenantEgressIface)
	policy.MasqueradeCIDR = bridge.Masked().String()
	if cfg.TenantIPv6 {
		policy.MasqueradeCIDR6 = netns.TenantIPv6Prefix.String()
	}
	if iface := strings.TrimSpace(cfg.AgentGatewayUplinkIface); iface != "" {
		if prefix, err := netip.ParsePrefix(strings.TrimSpace(cfg.AgentGatewayUplinkCIDR)); err == nil {
			policy.AgentGatewayUplink = &netns.LocalUplink{Iface: iface, Prefix: prefix.Masked()}
			if p6, err := netip.ParsePrefix(strings.TrimSpace(cfg.AgentGatewayUplinkCIDR6)); err == nil && p6.Addr().Is6() {
				policy.AgentGatewayUplink.Prefix6 = p6.Masked()
			}
		}
	}
	controlSources := cfg.PrivateIngressCIDRs
	if len(cfg.PrivateControlIngressCIDRs) > 0 {
		controlSources = cfg.PrivateControlIngressCIDRs
	}
	policy.PrivateInputAllowRules = appendPrivateInputRules(policy.PrivateInputAllowRules, controlSources, cfg.PrivateIngressTCPPorts)
	policy.PrivateInputAllowRules = appendPrivateInputRules(policy.PrivateInputAllowRules, cfg.PrivatePeerIngressCIDRs, cfg.PrivatePeerIngressTCPPorts)
	policy.PrivateInputAllowRules = appendPrivateInputRules(policy.PrivateInputAllowRules, cfg.TangIngressCIDRs, cfg.TangIngressTCPPorts)
	for _, raw := range cfg.PublicIngressCIDRs {
		if prefix, err := netip.ParsePrefix(raw); err == nil {
			policy.PublicInputSourceCIDRs = append(policy.PublicInputSourceCIDRs, prefix.Masked())
		}
	}
	for _, raw := range cfg.PublicEntryAddrs {
		if addr, err := netip.ParseAddr(raw); err == nil {
			policy.PublicEntryAddrs = append(policy.PublicEntryAddrs, addr)
		}
	}
	policy.PublicEntryNoHTTP = cfg.PublicEntryNoHTTP
	for _, raw := range cfg.PeerEntryAddrs {
		if addr, err := netip.ParseAddr(raw); err == nil {
			policy.PeerEntryAddrs = append(policy.PeerEntryAddrs, addr)
		}
	}
	if cfg.ServiceTCPEnabled {
		policy.ServiceTCP = netns.NewServiceTCPHostPolicy(api.ServiceAddressCIDR(), bridge.Masked().Addr().Next(), api.ServiceTCPProxyPort, serviceHTTPS)
	}
	if cfg.DatabaseRouteEnabled {
		policy.DatabaseRoute = netns.NewDatabaseRouteHostPolicy(api.DatabaseRouteAddress(), bridge.Masked().Addr().Next(), api.DatabaseRouteProxyPort)
	}
	return policy
}

// validateHostBridgeCIDR is the Gap #3 wiring gate for the bridge
// CIDR override. Returns an error when:
//   - the CIDR is unparseable
//   - the prefix length is not /16 (the only size that maps cleanly
//     to per-VM /30 leases; smaller leaves gaps, larger would overflow
//     the slot space)
//   - the input is not in network form (e.g. "10.42.0.5/16" rather
//     than "10.42.0.0/16"). The slot allocator re-masks the input
//     before assigning .2 / .3 / .4 /etc., so a non-network host
//     would silently re-anchor to the masked form — rejecting at
//     load time surfaces the operator's intent.
//
// Empty input is treated as "use the default" — the caller is
// expected to skip the call when the TOML/env value is empty so the
// default branch in cmd/vmmd/main.go::runWithDeps can apply
// api.DefaultHostBridgeCIDR() after the bridge-CIDR byte identity is
// confirmed against the slot allocator.
//
// NOTE: the §11 deny catalog applies to TENANT egress, not host
// infrastructure. The host bridge IP is a /30 gateway from the
// physical NIC into the per-VM netns; the deny rules live on the
// per-netns forward chain and the host forward chain AFTER the
// bridge, so the bridge IP itself is never subject to the deny
// catalog. Operators are expected to use RFC1918 ranges for the
// per-host bridge (the canonical default is 10.100.0.0/16) —
// rejecting those would defeat the entire Gap #3 use case.
func validateHostBridgeCIDR(cidr string) error {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		return fmt.Errorf("parse: %w", err)
	}
	if prefix.Bits() != 16 {
		return fmt.Errorf("prefix length must be /16 (got /%d); per-VM /30 leases only fit a /16", prefix.Bits())
	}
	if prefix.Masked() != prefix {
		return fmt.Errorf("CIDR %q is not in network form (the host bits must be zero); use %q", cidr, prefix.Masked().String())
	}
	return nil
}

// targetURLIsWildcardDial is the issue #900 load-time gate for
// [compute_node].target_url. It returns true when raw is a tcp://
// URL whose host is an Unspecified IPv4 (0.0.0.0) or IPv6 (::) address
// — the bind form copy-pasted into the dial-target slot. The error
// return is for parse failures the caller should surface (the load
// path wraps it with the offending field name).
//
// Non-tcp schemes (unix://, dns://) never have an IP host:
//   - unix:// — no host at all.
//   - dns:// — authority is a hostname; the dialer resolves it.
//
// FQDNs on tcp:// are accepted as-is. The verifier and the
// dialer both resolve names; assuming routability matches the
// v1 wire contract (ADR-025 / pkg/wire/grpc.go).
//
// wire.ParseTarget strips the IPv6 brackets in the parsed Address
// (e.g. Address=":::50051" for tcp://[::]:50051 — see
// pkg/wire/grpc.go:103). net.SplitHostPort does NOT understand
// that unbracketed IPv6 form, so we split on the LAST colon to
// peel off the port. This matches the v1 wire contract: the
// authority is always host:port, and the port is the rightmost
// `:`. The only multi-colon host form is IPv6 literal, which
// netip.ParseAddr will accept either way.
//
// The helper is package-private; the only caller is LoadConfig
// above.
func targetURLIsWildcardDial(raw string) (bool, error) {
	t, err := wire.ParseTarget(raw)
	if err != nil {
		return false, fmt.Errorf("parse: %w", err)
	}
	if t.Scheme != wire.SchemeTCP {
		return false, nil
	}
	host := t.Address
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	return ipLiteralIsWildcard(host), nil
}

// ipLiteralIsWildcard classifies an address string as a wildcard
// (bind-form) address. Returns false for any value that is not an
// IP literal (FQDNs, named hosts); those cannot be a bind form and
// are the verifier/dialer's job to resolve.
//
// Factored out of targetURLIsWildcardDial so the
// netip.ParseAddr error path lives in a helper whose `(bool, error)`
// return is never bound — the wildcard caller does not propagate
// the parse error (a non-IP host isn't an error; see comment on
// targetURLIsWildcardDial).
func ipLiteralIsWildcard(host string) bool {
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return !ip.IsValid() || ip.IsUnspecified()
}

// vpcpusDefault is the physical CPU count vmmd should advertise as
// compute_nodes.vpcpus. It falls back to the legacy single-box constant only
// when the host probe failed, so a node never registers vpcpus=0 and trips
// migration 00123's positive-value CHECK.
func vpcpusDefault(sizing api.NodeSizing) int {
	if sizing.HostCPUs > 0 {
		return sizing.HostCPUs
	}
	return api.VCPUSlots
}

// resourceJournal locates the resource journal and its tmpfs copies.
func (c *Config) resourceJournal() fcvm.ResourceJournalConfig {
	return fcvm.ResourceJournalConfig{
		Dir:            c.ResourceJournalDir,
		VolatileDir:    c.ResourceJournalVolatileDir,
		VolatileWrites: c.ResourceJournalVolatileWrites,
	}
}

// Idle ladder modes (ADR-20261107122928).
const (
	idleLadderOff     = "off"
	idleLadderObserve = "observe"
	idleLadderOn      = "on"
)

// parseIdleLadderMode normalizes idle_ladder / FAAS_IDLE_LADDER; empty is off.
func parseIdleLadderMode(v string) (string, error) {
	switch mode := strings.ToLower(strings.TrimSpace(v)); mode {
	case "", idleLadderOff:
		return idleLadderOff, nil
	case idleLadderObserve, idleLadderOn:
		return mode, nil
	default:
		return "", fmt.Errorf("vmmd: idle_ladder (FAAS_IDLE_LADDER) must be off, observe or on (got %q)", v)
	}
}

// forwardTargetURLPattern mirrors compute_nodes_forward_target_url_chk
// (migration 20261211060345100), so a bad value fails at LoadConfig
// rather than at the registration upsert.
var forwardTargetURLPattern = regexp.MustCompile(`^tcp://[^/\s]+:[0-9]{1,5}$`)

// validateForwardTargetURL accepts a routable tcp://host:port dial
// target for forwardd's overlay listener.
func validateForwardTargetURL(raw string) error {
	if !forwardTargetURLPattern.MatchString(raw) {
		return errors.New("want tcp://host:port")
	}
	wildcard, err := targetURLIsWildcardDial(raw)
	if err != nil {
		return err
	}
	if wildcard {
		return errors.New("a bind form (0.0.0.0 / ::) is not a routable dial target")
	}
	return nil
}
