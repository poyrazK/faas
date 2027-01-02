package fcvm

import (
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/builderslots"
	"github.com/onebox-faas/faas/pkg/dbguest"
)

// Firecracker machine config + jailer invocation builders (spec §4.4, Appendix
// B). These are pure functions: given a spec they produce the exact JSON and
// argv, so the wiring is unit-testable without KVM. The metal layer marshals the
// JSON and execs the jailer.

// VMConfig is the Firecracker configuration file (`--config-file`). JSON tags
// match the Firecracker API schema exactly — do not rename.
type VMConfig struct {
	BootSource    BootSource `json:"boot-source"`
	Drives        []Drive    `json:"drives"`
	MachineConfig Machine    `json:"machine-config"`
	// NetworkInterfaces is never nil: Firecracker 1.7 rejects a JSON null
	// here ("expected a sequence"), so networkless execution and database
	// VMs (ADR-1027) carry an empty list.
	NetworkInterfaces []NetIface `json:"network-interfaces"`
	// Entropy is an empty object to attach virtio-rng (always on, spec §11).
	Entropy *Entropy `json:"entropy,omitempty"`
	// VsockDevice, when set, attaches a vsock device (ADR-022). The host dials
	// it from outside the chroot to trigger the post-restore resume hook
	// (guest/init/resume.go). Always attached on cold boot too, so the cold-
	// boot fallback path matches the restore path's device layout.
	//
	// JSON tag is `vsock` (NOT `vsock-device`) to match the Firecracker
	// config-file schema (FC swagger FullVmConfiguration.vsock). The wire
	// shape inside is identical to the Vsock type the PUT /vsock API
	// endpoint accepts.
	VsockDevice *VsockDevice `json:"vsock,omitempty"`
	// Balloon, when set, attaches a never-inflated balloon whose only job is
	// free page reporting (ADR-907). JailerVMM.WithFreePageReporting sets it
	// at boot; the config builders leave it nil.
	Balloon *Balloon `json:"balloon,omitempty"`
	// Pmem, when set, attaches the shared base as a virtio-pmem device
	// mounted with DAX instead of drive0 (ADR-908). JailerVMM.WithPmemBase
	// sets it at boot from a per-account copy; the builders leave it nil.
	Pmem []Pmem `json:"pmem,omitempty"`
	// EphemeralWritable is true only for builder VMs. Their drive1 is a
	// unique scratch image deleted immediately after export, so provisioning
	// may hard-link it instead of copying multi-gigabyte bytes. App and
	// networkless execution VMs keep the default false and retain copy-on-write
	// isolation.
	EphemeralWritable bool `json:"-"`
}

// VsockDevice is the Firecracker vsock binding the host uses to dial the guest
// after a restore. guest_cid must be unique per live instance on the host (we
// derive it from Lease.Slot, see GuestVsockCID). uds_path is the in-chroot
// path the jailer creates automatically; the host side of the wire reaches it
// through chrootRoot(instance).
//
// JSON tags match the Firecracker `Vsock` schema (FC swagger). `vsock_id`
// is deprecated in FC and we don't send it; the field is kept for
// documentation of why the wire tag is empty.
type VsockDevice struct {
	// ID is unused on the wire (vsock_id is deprecated in FC). Kept for
	// in-memory bookkeeping only — the JSON tag is `json:"-"` so it never
	// reaches the FC config file.
	ID string `json:"-"`
	// GuestCID is the per-instance slot-derived CID (Lease.Slot +
	// VsockCIDBase). FC requires min 3; VsockCIDBase = 0x100 satisfies.
	GuestCID uint32 `json:"guest_cid"`
	// UDSSocket is the in-chroot AF_UNIX path Firecracker listens on for
	// host-initiated connections (the host writes "CONNECT <port>\n" then
	// proxies the byte stream to the guest's AF_VSOCK listener).
	UDSSocket string `json:"uds_path"`
}

type BootSource struct {
	KernelImagePath string `json:"kernel_image_path"`
	BootArgs        string `json:"boot_args"`
}

// Drive is one virtio-blk device. The two-drive scheme (spec §4.6): drive0 is the
// shared read-only base rootfs, drive1 the per-app writable layer. Never flatten.
type Drive struct {
	DriveID      string       `json:"drive_id"`
	PathOnHost   string       `json:"path_on_host"`
	IsRootDevice bool         `json:"is_root_device"`
	IsReadOnly   bool         `json:"is_read_only"`
	RateLimiter  *RateLimiter `json:"rate_limiter,omitempty"`
	// CacheType is empty (Firecracker's "Unsafe") for app layers, which are
	// disposable. Database volumes set DriveCacheWriteback (ADR-1027).
	CacheType string `json:"cache_type,omitempty"`
	// GrowToBytes, when larger than the staged copy, sparse-extends the
	// staged writable drive to this size before the VM starts; the guest
	// grows its filesystem online (a sandbox session's drive1,
	// ADR-20261027090013 amendment). Never sent to Firecracker.
	GrowToBytes int64 `json:"-"`
}

// DriveCacheWriteback makes Firecracker advertise flush support and fsync
// the host file on every guest flush. The default "Unsafe" ignores guest
// flushes: acceptable for disposable app layers, data loss for a database
// volume (ADR-1027).
const DriveCacheWriteback = "Writeback"

// RateLimiter is Firecracker's device rate limiter: token buckets on bytes
// and on operations.
type RateLimiter struct {
	Bandwidth *TokenBucket `json:"bandwidth,omitempty"`
	Ops       *TokenBucket `json:"ops,omitempty"`
}

// TokenBucket refills Size tokens every RefillTimeMs; OneTimeBurst tokens are
// available once on top.
type TokenBucket struct {
	Size         int64 `json:"size"`
	OneTimeBurst int64 `json:"one_time_burst,omitempty"`
	RefillTimeMs int64 `json:"refill_time"`
}

type Machine struct {
	VcpuCount  int  `json:"vcpu_count"`
	MemSizeMib int  `json:"mem_size_mib"`
	Smt        bool `json:"smt"`
	// CPUTemplate is the static Firecracker CPU template, e.g. "T2CL"
	// (ADR-20261024225612). Empty omits the field: the guest sees the
	// host's CPUID. JailerVMM.WithCPUTemplate sets it at boot.
	CPUTemplate string `json:"cpu_template,omitempty"`
}

type NetIface struct {
	IfaceID     string `json:"iface_id"`
	HostDevName string `json:"host_dev_name"`
	// GuestMAC fixes the guest's MAC; empty lets Firecracker pick one.
	GuestMAC string `json:"guest_mac,omitempty"`
}

// Entropy carries no fields; its presence enables virtio-rng.
type Entropy struct{}

// Drive ids (stable; guest-init keys overlay assembly off them).
//
// DriveBase and DriveLayer are the legacy single-workload drive
// ids. DriveLayerMain + DriveSidecarPrefix are the PR-B additions
// (issue #463 / ADR-069). DriveLayer remains as an alias of
// DriveLayerMain so the legacy single-workload path keeps
// working — guest-init keys off DriveLayerMain for new builds and
// the overlayfs lowerdir stack is ordered base → main →
// sidecar-1 → … → sidecar-N.
const (
	DriveBase          = "base"
	DriveLayer         = "layer"      // legacy alias for DriveLayerMain
	DriveLayerMain     = "layer-main" // PR-B canonical main workload drive id
	DriveSidecarPrefix = "layer-sidecar-"
	// DriveAgentInput is an agent run's read-only input drive (ADR-20261027090010
	// §3). It follows the base and the agent layer, so the guest sees it as
	// drive 2.
	DriveAgentInput = "agent-input"
	// DriveContextSrc and DriveContextDeps are an agent run's read-only
	// context images (ADR-20261027090019 §3). They follow the input drive,
	// so the guest sees them as drives agentrunproto.ContextSourceDrive and
	// ContextDepsDrive.
	DriveContextSrc  = "context-src"
	DriveContextDeps = "context-deps"
	// DriveContextPkg is a context's read-only package image
	// (ADR-20261218233807 §2), after the other context drives.
	DriveContextPkg = "context-pkg"
	// DriveAgentSetup is an agent run's read-only setup image
	// (ADR-20261231150500 §5).
	DriveAgentSetup = "agent-setup"
	// DriveBuildKitSeed is a builder's writable BuildKit seed copy
	// (ADR-20261030122204). It follows the base and the scratch layer, so the
	// guest sees it as drive 2.
	DriveBuildKitSeed = "buildkit-seed"
	// WorkloadNameMain is the reserved name on WorkloadSpec.Name / .Type
	// for the main workload. Sidecar names must not collide with it
	// (buildWorkloadsForColdBoot rejects "main" with a host-side
	// defence-in-depth; the apid gate is the user-facing surface).
	WorkloadNameMain = "main"
)

// Job-task vsock surface (issue #1184 Workstream A / ADR-099).
//
// VsockJobExitPort is the AF_VSOCK port the guest-init job
// supervisor (guest/init/job_supervisor_linux.go, M8) uses for the
// terminal exit STREAM. The port number matches the characterization
// channel, but job and app VMs run mutually exclusive guest-init modes;
// the framed message type is an additional cross-protocol guard.
//
// VsockJobExitMsgType is the vsock message type byte the host
// expects in every job-exit frame. Any other value is rejected.
const (
	VsockJobExitPort    = 1026
	VsockJobExitMsgType = 4
)

// coldBootArgs is the kernel command line for a cold boot. Firecracker captures
// the serial stream in the per-instance console log, so keep the guest console
// enabled: guest-init reports early mount/pivot failures there before vmmd can
// observe a readiness failure. The identical inner
// world (ADR-009) is configured by the kernel's ip= autoconfig so guest-init
// carries no networking code: guest 10.0.0.2, gateway 10.0.0.1, /30 mask. Every
// VM boots with the same line — uniqueness lives entirely on the host side.
//
// quiet drops the kernel's routine boot log from the console. Each byte on the
// emulated 8250 is a VM exit, and on nested-virtualization compute nodes the
// ~30k exits of a verbose boot cost ~0.6 s per cold boot. guest-init writes to
// /dev/console directly and kernel errors are still printed, so the early
// failure reports above are unaffected.
//
// i8042.nokbd i8042.noaux skip probing a PS/2 keyboard and aux port that
// Firecracker does not emulate: the probe timed out for ~775 ms before init
// could start. Firecracker's i8042 exists only to observe the guest's reset,
// and reboot=k writes that reset to port 0x64 from arch code, not through
// this driver.
const guestBootConsoleArgs = "console=ttyS0,115200n8 quiet i8042.nokbd i8042.noaux "

// guestTimerArgs pins the guest timekeeping that survives a snapshot restore
// (ADR-642). The default x86 choice, the tsc clocksource with the
// lapic-deadline clockevent, loses timer interrupts after a Firecracker 1.7
// restore: KVM restores MSR_IA32_TSC_DEADLINE relative to a TSC that is
// written later (firecracker#4099, fixed in 1.8 by #4666/#4618), and vCPUs can
// come back with different TSC offsets (firecracker#6200). On production-us a
// restored Node app ran its 1 s setInterval every 5 s and a setTimeout for
// over 30 s, until liveness killed the VM (hunt #5, H5-25). kvm-clock is the
// paravirtual clock KVM keeps consistent across a restore, and the one-shot
// LAPIC timer is programmed in timer ticks rather than TSC deadlines.
const guestTimerArgs = "clocksource=kvm-clock lapic=notscdeadline "

// guestStallWarningArgs suppresses RCU CPU-stall warnings. A guest restored
// from a snapshot taken minutes or days earlier sees its RCU grace-period
// timers expire at once and prints "rcu_preempt self-detected stall on CPU
// ... kthread starved for 334901 jiffies ... OOM is now expected behavior"
// into the customer's log stream after every wake (production-us hunt #8).
// The clock jump is the restore, not a stalled CPU; nmi_watchdog and the
// hung-task detector are disabled for the same reason, and so is the workqueue
// watchdog, which printed "BUG: workqueue lockup - pool cpus=0 ... stuck for
// Ns" after snapshot wakes (prod CLI e2e 2026-11-14). Boot arguments are not
// part of the snapshot backing identity, so existing snapshots stay valid and
// new captures inherit the setting.
const guestStallWarningArgs = "rcupdate.rcu_cpu_stall_suppress=1 workqueue.watchdog_thresh=0 "

// guestHungTaskArgs turns off the hung-task detector, whose 120 s timer
// fires after a snapshot restore's clock jump. hung_task_timeout_secs is a
// sysctl with no boot parameter: the bare form was ignored by the kernel and
// handed to init as an environment variable, which leaked into every job
// process (prod 2026-11-15). The sysctl. prefix (Linux 5.8+) applies it.
const guestHungTaskArgs = "sysctl.kernel.hung_task_timeout_secs=0 "

// guestPortArgs lets the app's unprivileged user bind ports below 1024, as
// Docker does by default in every container (ip_unprivileged_port_start=0).
// Source builds run as the platform app user (ADR-1239 §2), so a Dockerfile
// app without USER that listens on :80, as the official nginx and many
// Express examples do, failed with EACCES (prod 2026-11-15). The guest is
// the isolation boundary; the port is reachable only through the gateway.
const guestPortArgs = "sysctl.net.ipv4.ip_unprivileged_port_start=0 "

// guestNoIPv6Args turns IPv6 off on eth0. The identical inner world is IPv4
// only (ADR-009), and the tap guard drops every IPv6 frame as a spoof
// (ADR-20261027090013 §10). With IPv6 on, the guest kernel sent MLD reports
// and a duplicate-address probe for its link-local address on its own, and
// the guard counted them as spoofing: the sandbox spoof test saw 2 drops of
// ordinary traffic on every run (Linux 6.18, 2026-12-03). eth0 exists by the
// time boot sysctls apply. Loopback keeps ::1, so an app bound to localhost
// or [::] still works, and the gateway reaches it over IPv4.
const guestNoIPv6Args = "sysctl.net.ipv6.conf.eth0.disable_ipv6=1 "

// guestIPv6Args replace guestNoIPv6Args for a guest with IPv6 egress
// (ADR-20261213134629 §2): no router advertisements, no autoconfiguration
// and no duplicate detection on the fixed inner link. guest-init adds the
// address and route when it sees api.TenantIPv6BootArg.
const guestIPv6Args = "sysctl.net.ipv6.conf.eth0.accept_ra=0 sysctl.net.ipv6.conf.eth0.autoconf=0 sysctl.net.ipv6.conf.eth0.accept_dad=0 "

// withGuestIPv6 turns a cold-boot command line's IPv6-off argument into
// the IPv6 guest's arguments and marks the boot for guest-init.
func withGuestIPv6(bootArgs string) string {
	return strings.TrimSpace(strings.Replace(bootArgs, guestNoIPv6Args, guestIPv6Args, 1)) + " " + api.TenantIPv6BootArg
}

// guestBootCPUArgs switches off guest kernel work that the Firecracker 1.17
// guest config builds in and Gregale does not use (ADR-983): boot-time crypto
// self-tests over ~65 built-in algorithms, SELinux and audit. The guest kernel
// built from the v1.7 config had none of them. On the n2 test node they added
// ~250 ms of CPU to every cold boot, which turned into wall time whenever the
// host was busy. FIPS mode is never enabled, so skipping the self-tests is
// allowed.
const guestBootCPUArgs = "cryptomgr.notests selinux=0 audit=0 "

// guestPageReportingArgs lowers the free page reporting order (ADR-907
// amendment 2026-11-12) from the 2 MiB pageblock to 128 KiB (order 5): the
// guest also reports free blocks of 128 KiB to 1 MiB, which a guest that has
// served traffic holds in quantity. On the metal bench (1 GiB Node guest,
// Firecracker 1.17, guest 6.18) a churned VM held 314 MiB of host memory
// instead of 408 MiB and its capture shrank 24%; restore and request times
// did not move. It only matters with the balloon attached, and boot arguments
// are not part of the snapshot backing identity.
const guestPageReportingArgs = "page_reporting.page_reporting_order=5 "

// guestTimerProfile is guestTimerArgs unless a diagnostic test overrides it;
// it is recorded in every capture's backing identity.
var guestTimerProfile = guestTimerArgs

const coldBootArgs = guestBootConsoleArgs + "reboot=k panic=1 pci=off " +
	"nmi_watchdog=0 " + guestHungTaskArgs + guestPortArgs + guestNoIPv6Args + guestStallWarningArgs + guestBootCPUArgs + guestPageReportingArgs +
	// BuildKit generates a per-VM proxy CA during worker startup. The
	// Firecracker guest has no boot-time user input, so explicitly allow the
	// kernel CPU RNG and give virtio-rng maximum credit; otherwise getrandom(2)
	// can remain blocked indefinitely while BuildKit generates its RSA key.
	"random.trust_cpu=on rng_core.default_quality=1000 " +
	"root=/dev/vda ro " +
	"ip=10.0.0.2::10.0.0.1:255.255.255.252::eth0:off init=/sbin/init"

// executionBootArgs intentionally omits kernel ip= autoconfiguration. The
// dedicated execution VM has no Firecracker network interface, so even the
// guest kernel receives no tenant route or DNS/gateway hint.
const executionBootArgs = guestBootConsoleArgs + "reboot=k panic=1 pci=off " +
	"nmi_watchdog=0 " + guestHungTaskArgs + guestStallWarningArgs + guestBootCPUArgs + guestPageReportingArgs +
	"random.trust_cpu=on rng_core.default_quality=1000 " +
	"root=/dev/vda ro init=/sbin/init"

// DatabaseBootArgs is the kernel command line of a database VM (ADR-1027):
// the networkless execution line, which configures no guest network, plus
// guest-init's database-mode arguments for the given PostgreSQL major.
func DatabaseBootArgs(major int) (string, error) {
	mode, err := dbguest.BootArgs(major)
	if err != nil {
		return "", err
	}
	return withGuestTimer(executionBootArgs) + " " + mode, nil
}

// withGuestTimer inserts the timer profile after the console arguments.
func withGuestTimer(args string) string {
	return guestBootConsoleArgs + guestTimerProfile + strings.TrimPrefix(args, guestBootConsoleArgs)
}

// ColdBootSpec is everything needed to build a cold-boot VM config. RAM and vCPU
// come from the app's plan (via pkg/api limits) — never inline them here.
//
// Issue #96 / ADR-025 axis 2 (PR #116): KernelKey / BaseKey / LayerKey are
// the StorageBackend keys (e.g. "kernel/<fcVersion>",
// "base/runtime-node22.ext4", "apps/<slug>/<depID>.ext4") that vmmd resolves
// through Storage.Get before staging into the jail chroot. The local
// backend's Get maps keys to /srv/fc/.../...ext4 the same way the legacy
// *Path fields did, so single-box behaviour is preserved; the OCI backend
// fetches over HTTP, which is what unblocks multi-node cold-boot (issue
// #98). Field names changed from *Path → *Key to make the type-system
// match the new semantics; the field type is still string so existing
// call sites only need a name update.
type ColdBootSpec struct {
	KernelKey  string // StorageBackend key (e.g. "kernel/1.10.0")
	BaseKey    string // StorageBackend key for drive0 shared ro base rootfs
	LayerKey   string // StorageBackend key for drive1 per-app app layer (legacy single-workload path)
	VcpuCount  int    // 2, or 4 for Scale
	MemSizeMiB int    // guest RAM: main plus explicitly allocated companions
	Tap        string // netns-side tap device (always "tap0")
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
	// vmmd default, preserving direct callers from before M-3.
	StartupDeadlineS int
	// ExecutionMode constrains the host-derived characterization class. Empty
	// preserves the legacy inference contract for older vmmd callers.
	ExecutionMode string
	// ProvenWorker boots a declared worker whose deployment already passed
	// the full characterization window on this node with api.ProvenWorkerBootArg,
	// so guest-init reports it after api.ProvenWorkerCharacterizationWindow
	// (ADR-20261018101500).
	ProvenWorker bool
	// FunctionRunner boots a function's runner (WakeRequest.Runtime is set
	// only for functions) with api.FunctionRunnerBootArg so guest-init skips
	// characterization's L7 probes, which would run the customer's handler.
	FunctionRunner bool
	// RawTCPListener boots a guest whose routed port is a raw TCP server
	// (WakeRequest.RoutedPortRawTCP) with api.RawTCPListenerBootArg so
	// guest-init does not send its HTTP and gRPC probes to it.
	RawTCPListener bool
	// IPv6 boots the guest with IPv6 on eth0 and api.TenantIPv6BootArg, so
	// guest-init configures the fixed inner IPv6 link (ADR-20261213134629
	// §2). Without it eth0 boots with IPv6 off.
	IPv6 bool
	// WorkerPushDelivery lets a worker-mode app with a push queue binding
	// bind its private delivery port at startup (WakeRequest field).
	WorkerPushDelivery bool
	// SkipReady suppresses readiness probing for builder VMs. Builder guests
	// run a finite build and power off instead of binding port 8080.
	// Networkless execution guests use the vsock execution protocol instead of
	// binding port 8080.
	SkipReady bool
	// ExecutionGuest marks a disposable execution or sandbox session guest
	// (WakeRequest.ExecutionOnly). Its drive1 is the node-cached execution
	// or sandbox layer, shared by every session on the node, so it always
	// gets a private copy, networked or not.
	ExecutionGuest bool `json:"-"`
	// Workloads (issue #463 / ADR-069 / PR-B) is the per-workload
	// drive set. Non-empty → BootColdBoot emits one FC Drive per
	// entry (in addition to the base drive); the manager threads
	// Workloads[0] as the main workload's drive1 and
	// Workloads[1..N] as sidecar drives. Empty = legacy
	// single-workload path (LayerKey above), pre-PR-B callers.
	// The base drive is always the first DriveID; Workloads do
	// NOT replace it. Additive per ADR-016.
	Workloads []WorkloadSpec
	// SecretsEnvJSON and APIEnvJSON are prepared by Manager.Wake and staged
	// into drive1 before Firecracker receives its config. Keeping the payload
	// on the boot spec closes the race where guest-init starts the workload
	// before a late host-side loopback write.
	SecretsEnvJSON []byte
	APIEnvJSON     []byte
	// ServiceDiscoveryIP is the compute node's tenant-bridge address. When
	// set, vmmd stages /etc/resolv.conf to point at the node-local DNS
	// resolver for <slug>.svc.gregale names. Empty preserves legacy guests.
	ServiceDiscoveryIP string
	// Networkless omits the Firecracker network interface entirely. It is set
	// only by the dedicated disposable-execution path; ordinary app and job
	// boots retain the identical inner network contract.
	Networkless bool
	// GuestMAC fixes the guest's MAC, which the netns guard enforces
	// (netns.Config.GuestMAC). Empty lets Firecracker pick one.
	GuestMAC string
	// AppTask stages the platform-owned marker that makes guest-init wait for
	// one command on the app-task vsock channel instead of starting the app.
	// Unlike Networkless, it retains the deployment's normal network policy.
	AppTask bool
	// AgentInput attaches an agent run's read-only input drive (ADR-20261027090010
	// §3), always agentrunproto.InputDriveBytes long. InputKey is the
	// StorageBackend key of the image it holds; empty: zeros.
	AgentInput bool
	InputKey   string
	// ContextSrcKey and ContextDepsKey attach an agent run's context images
	// (ADR-20261027090019 §3) read-only after the input drive: StorageBackend
	// keys, shared by every run of the version on the node and never copied.
	// Empty: none. The dependency image needs the source image.
	ContextSrcKey  string
	ContextDepsKey string
	// ContextPkgKey attaches the context's package image the same way
	// (ADR-20261218233807 §2). It needs the source image.
	ContextPkgKey string
	// SetupKey attaches an agent run's setup image the same way, right after
	// the input drive (ADR-20261231150500 §5). It excludes the context images.
	SetupKey string
	// BuildKitSeedDrive attaches a builder's BuildKit seed copy as a writable
	// drive2 after its scratch layer (ADR-20261030122204); the guest mounts it
	// as BuildKit's root. Empty: no drive2. Only builder VMs take one.
	BuildKitSeedDrive string
	// SandboxVolume attaches a persistent sandbox session's workspace volume
	// (ADR-20261122132055 §4), a host path, as a writable drive2 after its
	// sandbox layer; guest-init mounts it at /workspace. The file is bound
	// into the jail, never copied.
	SandboxVolume string
	// SandboxNamedVolumes attaches a sandbox session's named volumes
	// (ADR-20261209094558 §2.4) after its other drives, and lists them in
	// the gregale.volumes boot argument.
	SandboxNamedVolumes []SandboxNamedVolumeDrive
	// SandboxLayerBytes sparse-extends an ephemeral sandbox session's drive1
	// to its plan's workspace size (SandboxWorkspaceMaxMB), or an agent run's
	// to its disk (AgentRunDiskMB); 0 keeps the layer's own size.
	SandboxLayerBytes int64
	// Backing is the ADR-510 backing check that ran before this boot, when a
	// restore was attempted first; it rides wake.cold_boot_breakdown.
	Backing BackingCheckTimings
}

// JobColdBootSpec (issue #1184 Workstream A / ADR-099) is the
// per-job-task cold-boot payload. Mirrors ColdBootSpec for the
// run-to-completion workload class; the key differences are:
//
//   - ImageRef is the canonical materialized StorageBackend key
//     (the immutable jobs artifact key), not the customer-facing OCI source ref.
//     imaged resolves and publishes that artifact before schedd can
//     claim a task; vmmd only stages the immutable ext4 key.
//   - Command is the argv (exec form, no shell). guest/init/
//     job_supervisor_linux.go (M8) supervises it as a child of PID 1.
//   - Env is merged into the guest's process env: systemEnv ⊕
//     job.env_overrides ⊕ run.env_overrides (run overrides win).
//   - TaskTimeoutSec is the per-task wall-clock cap that the
//     guest supervisor enforces (via SIGTERM → 30s grace →
//     SIGKILL) and that schedd uses to compute lease_expires_at.
//   - LeaseToken is the idempotency key for the post-exit envelope
//     (HandleJobExit rejects tokens that don't match the row).
//   - VsockJobExitPort / VsockJobExitMsgType are hard-coded; the
//     guest-init supervisor reads them via /etc/faas/app.json
//     (mirrors the characterize-port load path).
//   - No HealthcheckPath / SkipReady: jobs run a single command
//     to completion, not a long-lived listener. The supervisor
//     exits as soon as the command exits; HandleJobExit consumes
//     the acknowledged terminal frame.
//
// EffectiveDestroyWait is min(task_timeout_s + 90s,
// JobDestroyWaitDefault) so a long-running job's cleanup phase
// (SIGTERM → 30s grace → SIGKILL → poweroff) fits inside the
// firecracker destroy budget. The ceiling covers every host-accepted
// task timeout. See pkg/fcvm/job_vmm.go::JobDestroyWaitDefault.
type JobColdBootSpec struct {
	KernelKey string
	BaseKey   string
	ImageRef  string
	Command   []string
	Env       map[string]string
	// SecretsEnvJSON is the vmmd-only plaintext projection of selected sealed
	// runtime secrets. Manager creates it after opening ciphertext; it is staged
	// to the task's private drive1 before Firecracker starts and is never copied
	// into JobManifest or persisted in job state.
	SecretsEnvJSON []byte
	// ServiceDiscoveryIP stages /etc/resolv.conf at the node resolver, as
	// for an app guest. A job's egress is DNS-gated like an app's, so
	// without a resolver it could open no outbound connection (prod hunt
	// r87). Empty for qualification runs, which use pinned DNS.
	ServiceDiscoveryIP string
	VcpuCount          int
	MemSizeMiB         int
	Tap                string
	// TaskTimeoutSec is the per-task wall-clock cap (already
	// validated against api.JobTaskTimeoutSec[plan]).
	TaskTimeoutSec int
	// StartHeld prevents the guest command from executing until the scheduler
	// has published runtime identity and released the guest's vsock start gate.
	StartHeld bool
	// LeaseToken is the (run_id|"\x00"|task_index) lease from
	// Engine.WakeJob. The guest supervisor embeds it in the
	// job_exit payload so HandleJobExit can verify ownership.
	LeaseToken string
	// AccountID + RunID + TaskIndex are stamped into
	// /etc/faas/app.json for guest-init introspection (mirrors
	// the app manifest shape).
	AccountID string
	RunID     string
	TaskIndex int
	// Interactive holds the command until one client attaches (ADR-1330).
	Interactive *JobInteractive
	// ImageProcess runs the command with the image's ENV, USER and WORKDIR;
	// ProcessUser and ProcessWorkdir override USER and WORKDIR (ADR-1790).
	ImageProcess   bool
	ProcessUser    string
	ProcessWorkdir string
	// Volumes are the job's named volumes, files on this node
	// (ADR-20261228093500 §4).
	Volumes []SandboxNamedVolumeDrive
}

// BuildColdBootConfig assembles the Firecracker config for a cold boot. MMDS is
// off (spec §4.4); virtio-rng is always attached (spec §11). The VMM adds the
// free-page-reporting balloon when enabled (ADR-907).
//
// slot is the per-instance slot from Lease.Slot; it must be in range [0, MaxSlots).
// It derives GuestVsockCID so the in-guest resume listener is reachable at a
// globally unique vsock address (ADR-022). The Manager passes 0 when the slot
// is not yet known (test seams); production always passes the real slot.
//
// Drive layout (issue #463 / ADR-069 / PR-B):
//
//   - DriveBase (drive0, RO, root): shared read-only base.
//   - DriveLayerMain (drive1, RW): the main workload's drive1.
//   - DriveSidecarPrefix + index (drive2..N, RO): sidecar drive1s.
//
// PR-B additive: when ColdBootSpec.Workloads is empty, the
// legacy single-workload shape (DriveBase + DriveLayer) is
// emitted unchanged. When Workloads is non-empty, the manager
// pre-resolved the StorageBackend keys via materializeFromStorage
// so PathOnHost already points at the staged tmp files (the
// caller fills PathOnHost from BootColdBoot's resolution loop).
//
// Sidecar drives are read-only because each sidecar's per-workload
// upper is the shared rw overlay (ADR-069 §"no shared writable
// layer between workloads" — there is one upper for the whole
// guest, and per-workload writes from main + sidecars coalesce
// there; the load-bearing property is that no sidecar gets a
// second writable layer it could use to escape quota accounting).
// The main drive stays RW so the customer's container can
// write to /tmp, install pip packages, etc.
func BuildColdBootConfig(s ColdBootSpec, slot int) VMConfig {
	drives := []Drive{
		{DriveID: DriveBase, PathOnHost: s.BaseKey, IsRootDevice: true, IsReadOnly: true},
	}
	if len(s.Workloads) == 0 {
		// Legacy single-workload path. DriveLayer is the
		// alias for DriveLayerMain (see const block).
		drives = append(drives, Drive{DriveID: DriveLayer, PathOnHost: s.LayerKey, IsRootDevice: false, IsReadOnly: false, GrowToBytes: s.SandboxLayerBytes})
	} else {
		// PR-B: one drive per workload, in spec order.
		// Workloads[0] is always the main workload
		// (DriveLayerMain, RW); Workloads[1..N] are
		// sidecars (DriveSidecarPrefix+idx, RO).
		//
		// BootColdBoot pre-resolves each StorageBackend key
		// via materializeFromStorage and overwrites the
		// StorageKey field with the staged tmp path before
		// calling BuildColdBootConfig. Tests that bypass
		// BootColdBoot (Boot with an already-resolved
		// VMConfig) keep the StorageKey semantics intact
		// — BuildColdBootConfig doesn't touch Storage.Get.
		for i, w := range s.Workloads {
			driveID := w.DriveID
			if driveID == "" {
				if i == 0 {
					driveID = DriveLayerMain
				} else {
					driveID = fmt.Sprintf("%s%d", DriveSidecarPrefix, i-1)
				}
			}
			drives = append(drives, Drive{
				DriveID:      driveID,
				PathOnHost:   w.StorageKey,
				IsRootDevice: false,
				IsReadOnly:   i != 0, // main RW; sidecars RO
			})
		}
	}
	if s.BuildKitSeedDrive != "" {
		drives = append(drives, Drive{DriveID: DriveBuildKitSeed, PathOnHost: s.BuildKitSeedDrive})
	}
	if s.SandboxVolume != "" {
		drives = append(drives, Drive{DriveID: DriveSandboxVolume, PathOnHost: s.SandboxVolume})
	}
	if s.AgentInput {
		drives = append(drives, Drive{DriveID: DriveAgentInput, PathOnHost: s.InputKey, IsReadOnly: true})
	}
	if s.SetupKey != "" {
		drives = append(drives, Drive{DriveID: DriveAgentSetup, PathOnHost: s.SetupKey, IsReadOnly: true})
	}
	if s.ContextSrcKey != "" {
		drives = append(drives, Drive{DriveID: DriveContextSrc, PathOnHost: s.ContextSrcKey, IsReadOnly: true})
		if s.ContextDepsKey != "" {
			drives = append(drives, Drive{DriveID: DriveContextDeps, PathOnHost: s.ContextDepsKey, IsReadOnly: true})
		}
		if s.ContextPkgKey != "" {
			drives = append(drives, Drive{DriveID: DriveContextPkg, PathOnHost: s.ContextPkgKey, IsReadOnly: true})
		}
	}
	var namedDrives []int
	for i, v := range s.SandboxNamedVolumes {
		namedDrives = append(namedDrives, len(drives))
		drives = append(drives, Drive{DriveID: namedVolumeDriveID(i), PathOnHost: v.Path, IsReadOnly: v.ReadOnly})
	}
	network := []NetIface{{IfaceID: "eth0", HostDevName: s.Tap, GuestMAC: s.GuestMAC}}
	if s.Networkless {
		// An empty list, not nil: Firecracker's --config-file parser rejects
		// "network-interfaces": null ("expected a sequence").
		network = []NetIface{}
	}
	bootArgs := withGuestTimer(coldBootArgs)
	if s.Networkless {
		bootArgs = withGuestTimer(executionBootArgs)
	}
	if s.ProvenWorker && s.ExecutionMode == api.ExecutionModeWorker {
		bootArgs = strings.TrimSpace(bootArgs) + " " + api.ProvenWorkerBootArg
	}
	if s.FunctionRunner && !s.Networkless {
		bootArgs = strings.TrimSpace(bootArgs) + " " + api.FunctionRunnerBootArg
	}
	if s.RawTCPListener && !s.Networkless {
		bootArgs = strings.TrimSpace(bootArgs) + " " + api.RawTCPListenerBootArg
	}
	if s.IPv6 && !s.Networkless {
		bootArgs = withGuestIPv6(bootArgs)
	}
	if len(s.SandboxNamedVolumes) > 0 {
		bootArgs = strings.TrimSpace(bootArgs) + " " + namedVolumesBootArg(namedDrives, s.SandboxNamedVolumes)
	}
	return VMConfig{
		BootSource:        BootSource{KernelImagePath: s.KernelKey, BootArgs: bootArgs},
		Drives:            drives,
		MachineConfig:     Machine{VcpuCount: s.VcpuCount, MemSizeMib: s.MemSizeMiB, Smt: false},
		NetworkInterfaces: network,
		Entropy:           &Entropy{},
		VsockDevice:       NewVsockDevice(slot),
		// SkipReady is also used by execution guests (sandbox sessions among
		// them, networked or not) and app tasks. Their layers are node-cached
		// and shared: an execution or sandbox layer serves every session on
		// the node, and an app task boots the deployment's signed layer. All
		// must get a private copy. A hard link would let one session write
		// into the layer the next session boots, and the next prime refuse an
		// app layer as tampered. Only builder scratch images may use the
		// hard-link optimization.
		EphemeralWritable: s.SkipReady && !s.Networkless && !s.AppTask && !s.ExecutionGuest,
	}
}

// NewVsockDevice builds a VsockDevice for the given slot. The UDS socket path
// is the chroot-relative name (jailer creates it automatically); the host-side
// path is chrootRoot(instance) + VsockUDSSocketName (see pkg/fcvm/vmm.go).
func NewVsockDevice(slot int) *VsockDevice {
	return &VsockDevice{
		ID:        VsockDeviceID,
		GuestCID:  GuestVsockCID(slot),
		UDSSocket: VsockUDSSocketName,
	}
}

// Validate rejects a cold-boot spec that would produce a non-bootable VM.
//
// Issue #463 / ADR-069 / PR-B: LayerKey is optional when Workloads
// is non-empty — the main workload's StorageBackend key lives on
// Workloads[0].StorageKey instead. The legacy single-workload
// path (no Workloads) still requires LayerKey; a mixed shape
// (LayerKey + Workloads) is rejected because callers must not
// specify the main workload twice.
func (s ColdBootSpec) Validate() error {
	switch {
	case s.KernelKey == "":
		return fmt.Errorf("fcvm: cold boot: empty kernel key")
	case s.BaseKey == "":
		return fmt.Errorf("fcvm: cold boot: empty base rootfs key")
	case len(s.Workloads) == 0 && s.LayerKey == "":
		return fmt.Errorf("fcvm: cold boot: empty app-layer key")
	case len(s.Workloads) > 0 && s.LayerKey != "":
		return fmt.Errorf("fcvm: cold boot: LayerKey must be empty when Workloads is set")
	case s.VcpuCount < 1:
		return fmt.Errorf("fcvm: cold boot: vcpu_count %d < 1", s.VcpuCount)
	case s.MemSizeMiB < 1:
		return fmt.Errorf("fcvm: cold boot: mem_size_mib %d < 1", s.MemSizeMiB)
	case validNamedVolumeDrives(s.SandboxNamedVolumes) != nil:
		return validNamedVolumeDrives(s.SandboxNamedVolumes)
	case s.Tap == "" && !s.Networkless:
		return fmt.Errorf("fcvm: cold boot: empty tap device")
	case s.AppTask && s.Networkless:
		return fmt.Errorf("fcvm: cold boot: app task cannot be networkless")
	case s.AppTask && !s.SkipReady:
		return fmt.Errorf("fcvm: cold boot: app task must skip app readiness")
	case s.StartupDeadlineS < 0:
		return fmt.Errorf("fcvm: cold boot: startup_deadline_s %d < 0", s.StartupDeadlineS)
	case !validCharacterizationExecutionMode(s.ExecutionMode):
		return fmt.Errorf("fcvm: cold boot: invalid execution_mode %q", s.ExecutionMode)
	case s.InputKey != "" && !s.AgentInput:
		return fmt.Errorf("fcvm: cold boot: an input image needs the agent input drive")
	case s.AgentInput && (!s.Networkless && !s.ExecutionGuest || len(s.Workloads) > 0):
		return fmt.Errorf("fcvm: cold boot: an input drive needs a single-layer disposable guest")
	case s.SetupKey != "" && (!s.AgentInput || s.ContextSrcKey != ""):
		return fmt.Errorf("fcvm: cold boot: a setup image needs an agent run guest without context drives")
	case s.ContextSrcKey != "" && !s.AgentInput:
		return fmt.Errorf("fcvm: cold boot: context drives need an agent run guest")
	case (s.ContextDepsKey != "" || s.ContextPkgKey != "") && s.ContextSrcKey == "":
		return fmt.Errorf("fcvm: cold boot: a context dependency or package image needs its source image")
	case s.BuildKitSeedDrive != "" && (!s.SkipReady || s.AgentInput || s.AppTask || s.Networkless || len(s.Workloads) > 0):
		return fmt.Errorf("fcvm: cold boot: a buildkit seed drive needs a single-layer builder guest")
	case s.SandboxVolume != "" && (s.AgentInput || s.BuildKitSeedDrive != "" || s.AppTask || len(s.Workloads) > 0):
		return fmt.Errorf("fcvm: cold boot: a sandbox volume needs a single-layer sandbox guest")
	}
	return nil
}

func validCharacterizationExecutionMode(mode string) bool {
	switch mode {
	case "", api.ExecutionModeRequest, api.ExecutionModeService, api.ExecutionModeWorker, api.ExecutionModeJob:
		return true
	default:
		return false
	}
}

func executionModeRequiresCharacterization(mode string) bool {
	return mode == api.ExecutionModeWorker || mode == api.ExecutionModeJob
}

// Jailer paths (spec §8, Appendix B).
const (
	JailChrootBase = "/srv/fc/jail"
	// ParentCgroupRoot is the logical systemd slice name used by the
	// legacy helpers and documentation. The cgroup-v2 filesystem path
	// includes the enclosing faas.slice; CgroupMountRoot carries that
	// fully-qualified path for production jailer/cgroup operations.
	// Issue #301 / ADR-044: prior to this PR, every VM landed directly
	// at faas-tenant.slice/<instance> with a single neutral cpu.weight=256;
	// the new design nests under the per-plan sub-slice so the kernel
	// can enforce cpu.weight + cpu.max per plan tier.
	ParentCgroupRoot = "faas-tenant.slice"
	CgroupMountRoot  = "faas.slice/faas-tenant.slice"
	// BuilderCgroupParent is the systemd-owned build slice nested under
	// faas-cp.slice. Keeping builders below vmmd's delegated service slice
	// lets the privileged supervisor apply the per-build fence after jailer
	// creates the instance scope.
	BuilderCgroupParent = "faas.slice/faas-cp.slice/faas-cp-build.slice"
	// BorrowedBuilderCgroupParent holds builder VMs on borrowed builder
	// slots (ADR-20261118154632). It sits beside faas-cp.slice, so a
	// borrowed build is outside the control-plane fence and uses memory the
	// tenant slice is not using; builderd and vmmd take it back for tenants.
	BorrowedBuilderCgroupParent = builderslots.BorrowedSlice
	// defaultParentCgroup is the legacy 2-level hierarchy (free / hobby /
	// pro / scale unaware) — kept as a non-empty fallback for callers
	// that don't pass a plan through (e.g. unit tests that mock the
	// Manager without schedd). Production always passes a real plan;
	// the fallback emits a warning and lands the instance directly
	// under ParentCgroupRoot so the test still runs. Use
	// ParentCgroupFor(plan) for the production path.
	//
	// Historical name: this constant USED to be called "ParentCgroup".
	// The rename to ParentCgroupRoot + ParentCgroupFor(plan) split is
	// what introduced the per-plan sub-slice hierarchy (issue #301 /
	// ADR-044). Direct callers that previously read the const must be
	// updated — a code-review tripwire would be nice but we don't have
	// one; rely on the package-wide grep for "ParentCgroup(".
	defaultParentCgroup = CgroupMountRoot
	FirecrackerBin      = "firecracker"
	APISockName         = "api.sock"
	VMConfigName        = "vmconfig.json"
	// VsockUDSSocketName is the chroot-relative path Firecracker creates the
	// vsock UDS on when a vsock device is attached. Jailer owns it under
	// the per-instance chroot; the host side dials through chrootRoot.
	VsockUDSSocketName = "vsock.sock"
	// VsockDeviceID is the Firecracker device id used in /vsock PUT bodies
	// and referenced from the config-file.
	VsockDeviceID = "vsock-0"
)

// ParentCgroupFor returns the full parent-cgroup path the jailer
// should attach a VM to. The 3-level hierarchy (issue #301, ADR-044)
//
//	/sys/fs/cgroup/faas-tenant.slice/<api.Plan.SliceName>/<instance>
//
// puts each instance under the per-plan sub-slice systemd drops at
// boot (deploy/ansible/roles/systemd_slices), so the kernel can
// enforce cpu.weight (the sub-slice's CPUWeight= directive) and
// cpu.max (the per-instance direct write in writePlanCgroup) per
// plan tier.
//
// Empty plan falls back to the legacy 2-level path so unit tests
// that don't thread a plan through (and pre-issue-301 callers) keep
// working. Production never passes an empty plan — the Manager.Wake
// validation rejects a missing plan (see WakeRequest.Plan doc).
func ParentCgroupFor(plan api.Plan) string {
	slice := plan.SliceName()
	if slice == "" {
		return defaultParentCgroup
	}
	return CgroupMountRoot + "/faas-" + slice + ".slice"
}

// LegacyParentCgroupFor returns the accidentally double-prefixed per-plan
// path used before the usage telemetry fix. It is read-only compatibility for
// rolling upgrades: new jailers must use ParentCgroupFor, while samplers keep
// discovering VMs created by an older vmmd until those VMs are recycled.
func LegacyParentCgroupFor(plan api.Plan) string {
	slice := plan.SliceName()
	if slice == "" {
		return defaultParentCgroup
	}
	return CgroupMountRoot + "/faas-tenant-" + slice + ".slice"
}

// Vsock CID allocation (ADR-022). The Linux kernel reserves CID 0 (wildcard),
// 1 (host-hypervisor), and 2 (guest-hypervisor); Firecracker documents
// guest_cid uniqueness across simultaneously-running VMs. We use a fixed host
// CID of 3 and derive the guest CID from Lease.Slot + a base offset large
// enough to skip both the reserved range AND the common per-slot value space
// (Slot values go up to MaxSlots-1 = 9999).
//
// VsockCIDBase+slot is therefore globally unique per live instance — slot is
// already the unique-while-live root for UID/GID/HostIP (alloc.go:113).
const (
	HostVsockCID uint32 = 3
	VsockCIDBase uint32 = 0x100
)

// GuestVsockCID maps a Lease.Slot to a Firecracker guest_cid value.
func GuestVsockCID(slot int) uint32 { return VsockCIDBase + uint32(slot) }

// JailerSpec is the input to the jailer invocation for one instance.
type JailerSpec struct {
	Instance string // jailer --id and chroot leaf
	UID      int    // from the Lease
	GID      int    // from the Lease
	Netns    string // netns name, e.g. fc-<instance>
	ExecFile string // path to the firecracker binary jailer copies into the chroot
	// Plan is the apps row's owning plan tier (issue #301, ADR-044).
	// Drives the parent-cgroup path (ParentCgroupFor) and the
	// --cgroup cpu.weight=N argv so the kernel enforces the per-plan
	// share. Required by JailerCommand — an empty plan falls back to
	// the neutral cpu.weight=256 default (legacy 2-level path) so
	// pre-issue-301 callers don't break, but production always sets
	// it from WakeRequest.Plan.
	Plan api.Plan
	// IsBuilder routes the jailer to faas-cp-build.slice and uses a neutral
	// cgroup weight instead of a tenant plan weight.
	IsBuilder bool
	// CPUWeight, when positive, replaces the plan's cpu.weight for an app VM
	// (ADR-20261109172421).
	CPUWeight int
	// MemoryMaxBytes is passed as a cgroup creation parameter. Zero preserves
	// the legacy/test command shape; production Manager.Wake supplies the
	// billable VM ceiling before jailer drops privileges.
	MemoryMaxBytes int64
	// MemoryHighBytes, when set, is the cgroup's memory.high: above it the
	// kernel throttles and reclaims instead of killing. Database VMs set it
	// below MemoryMaxBytes (ADR-1027); app VMs leave it unset.
	MemoryHighBytes int64
	// Networkless omits jailer's --netns argument for disposable execution
	// guests. Ordinary app and job VMs always retain their tenant namespace.
	Networkless bool
	// ChrootBase overrides JailChrootBase. Database VMs use their own base
	// so the app-VM orphan sweep never touches them (ADR-1027).
	ChrootBase string
	// ParentCgroup overrides the plan-derived parent cgroup (relative to
	// the cgroup v2 mount). Database VMs live under their own slice.
	ParentCgroup string
}

// PerInstanceScope returns the cgroup scope name the jailer will create
// at <parent_cgroup>/<scope>. The name MUST be a strict subset of
// jailer v1.7's --id character whitelist (alnum + `-` + `_`); the
// doc-comment on JailerCommand names those chars and how we choose a
// safe value. The vmm wrapper looks up memory.max and on-Kill removes
// exactly this path; matching the jailer's choice keeps the two in
// step.
//
// Kept as a free function so pkg/fcvm/cgroup.go and vmm.go can both
// reach it without dragging the rest of JailerSpec into scope.
func PerInstanceScope(instance string) string { return instance }

// MaxCPUWeight is the largest cgroup v2 cpu.weight.
const MaxCPUWeight = 10000

// vmCPUWeight is the cpu.weight jailer sets for a VM without its own weight:
// a builder's neutral 256 in its own slice, else the cgroup v2 default 100
// (a database VM; the kernel accepts [1, 10000]). No weight depends on the
// plan (ADR-20261109172421).
func vmCPUWeight(isBuilder bool) int {
	if isBuilder {
		return 256
	}
	return 100
}

// jailerCPUWeight is the cpu.weight a VM scope gets: its own weight (its
// memory's, ADR-20261109172421), else vmCPUWeight.
func jailerCPUWeight(isBuilder bool, weight int) int {
	if weight > 0 && !isBuilder {
		return min(weight, MaxCPUWeight)
	}
	return vmCPUWeight(isBuilder)
}

// leaseCPUWeight is jailerCPUWeight for a lease; the cgroup fence repairs
// to it.
func leaseCPUWeight(l Lease) int { return jailerCPUWeight(l.IsBuilder, l.CPUWeight) }

// JailerCommand builds the jailer argv (Appendix B). vmmd execs this as root; the
// jailer drops privileges to UID/GID, chroots, applies seccomp, and joins the
// cgroup scope before executing firecracker.
//
// jailer requires --exec-file (the firecracker binary it copies into the chroot,
// whose basename also names the chroot dir — see JailChrootBase/FirecrackerBin).
// Everything after `--` is firecracker's OWN argv (no binary name — jailer runs
// the exec-file): only --api-sock here, so the control socket always exists; the
// caller appends --config-file for a cold boot (Restore drives the API instead).
//
// --id is set to PerInstanceScope(s.Instance) — currently just the
// instance name, because jailer v1.7 rejects '.' and other special
// characters in --id (panic: "Invalid char (.) at position N"). The
// vmm wrapper writes memory.max into
// `<cgroupRoot>/faas-tenant.slice/<plan-slice>/<instance>` after
// bringUp; the scope must exist by then or writeMemoryMax returns
// IsNotExist. Note this means the cgroup scope, chroot leaf, and
// AF_VSOCK jailer's --id are all the same string — keep them in
// lockstep.
//
// --cgroup cpu.weight=N is mandatory on the v2 path: without at
// least one --cgroup-param, jailer (FC v1.7+) only attaches the
// jailer PID to the parent slice and never creates a per-instance
// child scope. The value is plan-driven (issue #301, ADR-044):
// Free=2 / Hobby=4 / Pro=8 / Scale=16. An empty plan falls back
// to the legacy cpu.weight=256 neutral default so pre-issue-301
// callers keep working. The cpu.max quota is written by the vmm
// wrapper in writePlanCgroup because jailer v1.7 has no
// --cgroup cpu.max= arg — cpu.weight and memory.max are exposed through
// --cgroup; the CPU quota is applied by the vmmd wrapper after boot.
func JailerCommand(s JailerSpec) []string {
	execFile := s.ExecFile
	if execFile == "" {
		execFile = FirecrackerBin
	}
	parentCgroup := ParentCgroupFor(s.Plan)
	if s.IsBuilder {
		parentCgroup = BuilderCgroupParent
	}
	if s.ParentCgroup != "" {
		parentCgroup = s.ParentCgroup
	}
	chrootBase := JailChrootBase
	if s.ChrootBase != "" {
		chrootBase = s.ChrootBase
	}
	cpuWeight := jailerCPUWeight(s.IsBuilder, s.CPUWeight)
	args := []string{
		"jailer",
		"--id", PerInstanceScope(s.Instance),
		"--uid", fmt.Sprintf("%d", s.UID),
		"--gid", fmt.Sprintf("%d", s.GID),
		"--exec-file", execFile,
		"--chroot-base-dir", chrootBase,
	}
	if !s.Networkless {
		// Ordinary app/job VMs join their private tenant namespace. Execution
		// guests intentionally have no namespace at all.
		args = append(args, "--netns", "/run/netns/"+s.Netns)
	}
	args = append(args,
		"--cgroup-version", "2",
		"--parent-cgroup", parentCgroup,
		"--cgroup", fmt.Sprintf("cpu.weight=%d", cpuWeight),
	)
	if s.MemoryMaxBytes > 0 {
		args = append(args, "--cgroup", fmt.Sprintf("memory.max=%d", s.MemoryMaxBytes))
	}
	if s.MemoryHighBytes > 0 {
		args = append(args, "--cgroup", fmt.Sprintf("memory.high=%d", s.MemoryHighBytes))
	}
	args = append(args,
		"--",
		"--api-sock", APISockName,
	)
	return args
}

// WorkloadSpec (issue #463 / ADR-069 / PR-B; issue #463 / PR-C §6
// adds cmd/entrypoint) is one workload's per-drive shape. The main
// workload is Workloads[0]; sidecars are Workloads[1..N]. Each
// entry carries the StorageBackend key for the drive's ext4 + the
// FC Drive.DriveID vmmd mounts inside the jail chroot + the
// workload's cgroup RAM and CPU ceilings.
//
// Name is the customer-chosen sidecar name (lowercase alpha-num
// plus dash, max 63 chars) — main is the literal "main".
// Type is "init", "sidecar", or "main" (the closed enum from
// api.SidecarType). The effective sidecar command and image-default
// environment are baked into /etc/faas/workloads/<name>/workload.json;
// sealed env overrides are carried separately and staged into the
// main workload's writable layer at wake. Cmd and Entrypoint below
// are only a compatibility fallback for older sidecar layers. Port
// remains on the wire because it is deployment scheduling metadata.
//
// RamMB is the per-workload cgroup memory.max. 0 = "absent /
// inherit the plan RAM" (the common case for the main workload).
// CPUMillicores is the per-workload cgroup cpu.max allowance. 0
// inherits the parent app quota; non-zero values are one of 250,
// 500, or 1000 millicores.
// ScratchMB is the sidecar's writable /tmp tmpfs ceiling. 0 derives the
// guest platform default from the workload RAM profile.
// DiskIOProfile selects the guest cgroup v2 io.weight policy. Empty inherits
// the guest default.
//
// Cmd and Entrypoint (PR-C §6) are the customer-image override
// surface. Empty (the default) means "use the baked image
// entrypoint": /usr/local/bin/start.sh for sidecars, the main
// workload's baked entrypoint for the main workload. When non-empty,
// guest-init exec's Entrypoint[0] with Entrypoint[1:] as argv[0:]
// and Cmd as the append argv. Pattern mirrors the OCI image-spec
// shape so a deploy that ships a Dockerfile (or imaged) has a
// single canonical way to override the entrypoint without stamping
// a new base layer.
type WorkloadSpec struct {
	Name           string            // "main" for the main workload; sidecar name for the rest
	Type           string            // "main", "init", "sidecar"
	Image          string            // digest-pinned sidecar image, retained for wire/audit parity
	StorageKey     string            // StorageBackend key (apps/<slug>/<depID>[-<name>].ext4)
	DriveID        string            // FC Drive.DriveID (DriveLayerMain / DriveSidecarPrefix+idx)
	RamMB          int               // 0 = inherit plan RAM
	CPUMillicores  int               // 0 = inherit app CPU quota
	ScratchMB      int               // 0 = platform default; sidecars only
	DiskIOProfile  string            // "low", "standard", "high"; sidecars only
	Port           int               // 0 = inherit main port (8080)
	Essential      bool              // type=="init" + essential=true → fail deploy on non-zero exit
	StartupProbe   *api.SidecarProbe // startup gate; nil falls back to image OCI healthcheck
	LivenessProbe  *api.SidecarProbe // optional steady-state probe for long-running sidecars
	ReadinessProbe *api.SidecarProbe // optional reversible ingress gate for primary-ingress sidecars
	Cmd            []string
	Entrypoint     []string
	// DependsOn is the guest-init startup gate list. Conditions are
	// started, healthy, or completed_successfully; an empty condition
	// defaults to started.
	DependsOn []api.WorkloadDependency
	// SealedEnv carries per-sidecar ciphertext from the deployment record. It is
	// unsealed by Manager.Wake and never written into the shared sidecar image.
	SealedEnv []SealedEnvEntry
	// SealedSecrets carries the explicitly referenced app-secret ciphertext
	// rows. It is unsealed into this sidecar's instance-scoped env file only.
	SealedSecrets []SealedEnvEntry
	// GrantedEnvNames carries only the names of app secrets explicitly granted to
	// this sidecar. Values never enter the workload roster.
	GrantedEnvNames []string
	// preparedEnvJSON is the per-instance plaintext env file produced by
	// Manager.Wake. It is intentionally internal so plaintext cannot cross the
	// scheduler/vmmd wire or be accidentally serialized as part of WorkloadSpec.
	preparedEnvJSON []byte
}
