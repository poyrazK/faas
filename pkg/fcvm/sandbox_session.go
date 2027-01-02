package fcvm

// Sandbox session calls (ADR-20261027090013 §4): vmmd dials a session VM's
// sandbox port for each operation. Only a live VM booted for that very
// session qualifies, so a sandbox ID never reaches an app, run or other
// session's VM.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// ErrSandboxNotFound is an instance that is not a live VM of the sandbox.
var ErrSandboxNotFound = errors.New("fcvm: no live VM of that sandbox session")

// SandboxDialer is the VMM capability behind sandbox calls.
type SandboxDialer interface {
	DialSandbox(ctx context.Context, instance string) (net.Conn, error)
}

// DialSandbox connects to a running guest's sandbox port. The connection
// carries one sandboxproto operation; the VM outlives it.
func (v *JailerVMM) DialSandbox(ctx context.Context, instance string) (net.Conn, error) {
	return v.dialSandboxWithin(ctx, instance, appTaskDialTimeout)
}

// dialSandboxWithin is DialSandbox with the time the guest has to accept.
func (v *JailerVMM) dialSandboxWithin(ctx context.Context, instance string, within time.Duration) (net.Conn, error) {
	if v == nil || instance == "" {
		return nil, errors.New("fcvm: dial sandbox: no vmm or instance")
	}
	sock := v.vsockUDSSock(instance)
	dialCtx, cancel := context.WithTimeout(ctx, appTaskDialWindow)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "unix", sock)
	if err != nil {
		return nil, fmt.Errorf("fcvm: dial sandbox vsock uds %s: %w", sock, err)
	}
	// The handshake heeds ctx's deadline but not its cancellation.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	err = completeVsockConnectWithin(ctx, conn, sandboxproto.VsockPort, within)
	if !stop() && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("fcvm: sandbox connect: %w", err)
	}
	return conn, nil
}

// DialSandboxSession connects to instance's sandbox port when instance is a
// live VM booted for sandboxID.
func (m *Manager) DialSandboxSession(ctx context.Context, instance, sandboxID string) (net.Conn, error) {
	if m == nil || sandboxID == "" {
		return nil, ErrSandboxNotFound
	}
	m.mu.Lock()
	inst, ok := m.live[instance]
	ours := ok && inst != nil && inst.SandboxID == sandboxID
	m.mu.Unlock()
	if !ours {
		return nil, ErrSandboxNotFound
	}
	dialer, ok := m.vmm.(SandboxDialer)
	if !ok {
		return nil, errors.New("fcvm: the vmm cannot dial sandbox sessions")
	}
	return dialer.DialSandbox(ctx, instance)
}

// A patient dial gives the guest longer to accept than an ordinary one
// (appTaskDialTimeout, which an overloaded guest misses): a little more than
// the 2 s after which Firecracker drops a connection the guest did not
// accept. A dropped one is tried again.
const (
	sandboxPatientAccept = 2500 * time.Millisecond
	sandboxPatientStep   = 200 * time.Millisecond
)

// dialSandboxSessionWithin is one try of DialSandboxSession with the time
// the guest has to accept.
func (m *Manager) dialSandboxSessionWithin(ctx context.Context, instance, sandboxID string, within time.Duration) (net.Conn, error) {
	if m == nil || sandboxID == "" {
		return nil, ErrSandboxNotFound
	}
	dialer, ok := m.vmm.(interface {
		dialSandboxWithin(ctx context.Context, instance string, within time.Duration) (net.Conn, error)
	})
	if !ok {
		return m.DialSandboxSession(ctx, instance, sandboxID)
	}
	m.mu.Lock()
	inst := m.live[instance]
	m.mu.Unlock()
	if inst == nil || inst.SandboxID != sandboxID {
		return nil, ErrSandboxNotFound
	}
	return dialer.dialSandboxWithin(ctx, instance, within)
}

// connectBudgetKey is the context key of a *atomic.Int64: the nanoseconds
// left of an action's connect time.
type connectBudgetKey struct{}

// WithSandboxConnectBudget makes the patient dials under the returned
// context share one api.SandboxCallConnectSec. An action connects several
// times (its commands, its screenshot), and whoever waits for it allows for
// one such delay, not one per connection. Once spent, a dial has one short
// try, as DialSandboxSession does.
func WithSandboxConnectBudget(ctx context.Context) context.Context {
	return WithSandboxConnectWithin(ctx, api.SandboxCallConnectSec*time.Second)
}

// WithSandboxConnectWithin gives the patient dials under the returned
// context within of their own: a command the action can do without then
// leaves the action's connect time to the ones it needs.
func WithSandboxConnectWithin(ctx context.Context, within time.Duration) context.Context {
	left := new(atomic.Int64)
	left.Store(int64(within))
	return context.WithValue(ctx, connectBudgetKey{}, left)
}

// DialSandboxSessionPatiently is DialSandboxSession for a customer's call: a
// guest too busy to accept is tried again for api.SandboxCallConnectSec. A
// try that fails has sent the guest no request. It gives up at once when the
// session's VM is gone or no Firecracker listens for it. The VM must not be
// frozen: the dial would wait on it.
func (m *Manager) DialSandboxSessionPatiently(ctx context.Context, instance, sandboxID string) (net.Conn, error) {
	limit := api.SandboxCallConnectSec * time.Second
	if left, ok := ctx.Value(connectBudgetKey{}).(*atomic.Int64); ok {
		limit = max(min(limit, time.Duration(left.Load())), appTaskDialTimeout)
		begun := time.Now()
		defer func() { left.Add(-int64(time.Since(begun))) }()
	}
	dialCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var last error
	for {
		conn, err := m.dialSandboxSessionWithin(dialCtx, instance, sandboxID, sandboxPatientAccept)
		if err == nil {
			return conn, nil
		}
		if errors.Is(err, ErrSandboxNotFound) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if last == nil || dialCtx.Err() == nil {
			last = err // Not the one dialCtx cut short.
		}
		select {
		case <-dialCtx.Done():
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("fcvm: sandbox guest did not accept: %w", last)
		case <-time.After(sandboxPatientStep):
		}
	}
}

// SandboxWakeRequest is the machine for one sandbox session: the agent-base
// drive0, the platform sandbox layer (drive1) that holds
// /etc/faas/sandbox.json, and the size admission chose. No tenant data is in
// the image; every operation arrives later over SandboxCall.
type SandboxWakeRequest struct {
	// agentRun marks the credentials of an agent run, not of a session.
	agentRun      bool
	Instance      string
	SandboxID     string
	AccountID     string
	Plan          api.Plan
	BaseKey       string
	LayerKey      string
	VcpuCount     int
	MemSizeMiB    int
	CPUMillicores int
	// QuietPauseAfter pauses the VM between calls (ADR-20261027090013 §5);
	// zero keeps it running.
	QuietPauseAfter time.Duration
	// Network is the session's network mode (§6): api.SandboxNetworkNone
	// boots it without a network, api.SandboxNetworkRegistries with
	// DNS-gated egress to package registries and git hosts on TCP 443, and
	// api.SandboxNetworkWeb with DNS-gated egress to public names on TCP 80
	// and 443 through the tenant egress gateway (ADR-20261112121456).
	Network string
	// ImageKey boots a seller image (a materialized job image, full rootfs)
	// as drive1 in place of LayerKey; vmmd stages /etc/faas/sandbox.json
	// on the VM's private copy, so the customer image is never changed.
	ImageKey string
	// StartCmd, ReadyCmd and ReadyTimeout are a template's commands, staged
	// in sandbox.json with ImageKey: guest-init listens only once the ready
	// command passes, so the wait for the port grows by ReadyTimeout.
	StartCmd     string
	ReadyCmd     string
	ReadyTimeout time.Duration
	// Browser starts the sandbox browser as the session's start and ready
	// commands, after a cold boot or a restore (ADR-20261116182615 §1). Its
	// commands are vmmd's; a session with commands of its own or an image
	// drive cannot have it.
	Browser bool
	// EgressAllow and EgressDeny are a web-mode session's domain policy
	// (ADR-20261117091026 §3): the resolver's grant refuses a name the
	// policy does not allow. vmmd validated them.
	EgressAllow []string
	EgressDeny  []string
	// TrafficLog starts a web-mode session's traffic log with its VM
	// (ADR-20261228185458 §2, §3), before its commands run.
	TrafficLog bool
	// Snapshot restores the session from a warm snapshot CaptureSandboxSnapshot
	// took of the same drives and machine (ADR-20261027090013 §12), and
	// falls back to a cold boot (ADR-005). It was captured before the
	// template's commands, so a restored session gets them by
	// template_start. A registries or web session restores only a
	// networked snapshot, a none session only a networkless one.
	Snapshot *Snapshot
	// SessionCapture marks Snapshot as the session's own pause capture
	// (ADR-20261122132055 §2), taken after its commands and browser started:
	// a restore runs none of them again. A cold-boot fallback (ADR-005) runs
	// them as for a new session.
	SessionCapture bool
	// DiskOnly boots a session capture's drive1 cold, without its memory
	// (ADR-20261218142233 §5, and the resume of a filesystem pause,
	// ADR-20261224185300): what was installed survives, no process or memory
	// of the captured VM does.
	DiskOnly bool
	// ForkedFrom is the source session of a fork restored from its fork
	// capture (ADR-20261122132055 §3). Once the guest answers, it is told,
	// so commands see GREGALE_FORKED_FROM and those that asked reseed.
	ForkedFrom string
	// warmCapture marks CaptureSandboxSnapshot's boot: a warm snapshot keeps
	// the layer's own size, so every plan restoring it grows drive1 to its
	// own workspace.
	warmCapture bool
	// Volume is a persistent session's workspace volume, a host path from
	// SandboxVolumes.Ensure (ADR-20261122132055 §4). guest-init mounts it at
	// /workspace. A warm snapshot has no such drive, so a session with a
	// volume cold-boots unless it restores its own capture.
	Volume string
	// NamedVolumes are the session's named volumes (ADR-20261209094558
	// §2.4), host files vmmd prepared, attached after its other drives. No
	// snapshot has their drives, so the session cold-boots.
	NamedVolumes []SandboxNamedVolumeDrive
	// EgressProxy is a web session's customer egress proxy
	// (ADR-20261202083459 §1): its URL sealed to the fleet recipient by
	// apid, bound to EgressProxyID. vmmd opens it and hands it to the agent
	// egress gateway's proxy with the VM's registration; it never enters
	// the guest. A node without the agent gateway refuses the session.
	EgressProxyID     string
	EgressProxySealed []byte
	// CredentialsSealed are the session's brokered credentials and CA,
	// sealed by apid to the fleet recipient bound to CredentialsSet
	// (ADR-20261208174206 §6). vmmd opens them, registers them with the
	// agent egress gateway's proxy and installs the CA and placeholders in
	// the guest; a node or guest that cannot refuses the session.
	CredentialsSealed []byte
	CredentialsSet    string
	// DedicatedEgress is the account's dedicated egress address the session
	// leaves from (ADR-20261220090000 §5), checked by vmmd against this
	// node's inventory. A node without its own agent gateway refuses it.
	DedicatedEgress netip.Addr
	// Locale is a browser session's locale, timezone and location, which
	// gregale-browser's start command carries (ADR-20261204171327 §3).
	Locale api.SandboxLocaleSettings
	// Device is a browser session's viewport and user agent, which
	// gregale-browser's start command carries (ADR-20261205144118 §3).
	Device api.SandboxDeviceSettings
	// CaptureBodies keeps bodies in the browser's network capture
	// (ADR-20261206083500 §3).
	CaptureBodies bool
	// PaymentFrames lets the browser's agents type into payment providers'
	// frames (ADR-20261128180713 §4); its start command carries it.
	PaymentFrames bool
	// SignedRequests has the browser sign its requests (ADR-20261226130000); its
	// start command carries it.
	SignedRequests bool
	// Dialogs is how the browser answers its pages' JavaScript dialogs
	// (ADR-20261206152828 §2): accept, dismiss or leave; "" is auto.
	Dialogs string
	// RequestRules is the browser's effective request rule list as JSON
	// (ADR-20261214102716 §3), checked by vmmdgrpc; nil for none.
	RequestRules []byte
	// Docker starts the session's Docker Engine (docker_start) after the
	// boot or restore, before it is ready (ADR-20261207161113 §3).
	Docker bool
	// PrivateDomains are the private names the guest resolves, set with
	// private_start before any command (ADR-20261223130000 §2).
	PrivateDomains []string
	// BucketMounts are the bucket folders the guest shows, made with
	// buckets_mount before any command (ADR-20261231182920 §4).
	BucketMounts []sandboxproto.BucketMount
}

// sandboxColdLayerKey is the drive a session capture restore cold boots on
// when its capture cannot restore (ADR-20261209094558 §1.4): the capture's
// drive1, the session's root filesystem as it was captured, so what was
// installed survives without the memory. A session with a workspace volume
// whose capture's memory cannot restore keeps its disk on the volume and
// cold boots its layer; a disk-only start boots the captured drive1 beside
// the volume (ADR-20261224185300). Any other wake cold boots its layer.
func sandboxColdLayerKey(req SandboxWakeRequest) string {
	if !req.SessionCapture || req.Snapshot == nil || (req.Volume != "" && !req.DiskOnly) {
		return ""
	}
	return state.SnapshotDriveKey(state.Snapshot{StorageKey: req.Snapshot.StorageKey})
}

// WakeSandbox cold-boots one sandbox session VM on the execution-only path
// (a fresh jail, cgroup and lease; a network only in registries or web mode) and
// returns once
// guest-init's sandbox server answers, so the first call never races the
// boot. The VM lives until Destroy.
func (m *Manager) WakeSandbox(ctx context.Context, req SandboxWakeRequest) (*Instance, error) {
	if m == nil || m.vmm == nil {
		return nil, errors.New("fcvm: sandbox sessions are not configured")
	}
	if req.Instance == "" || req.SandboxID == "" || req.AccountID == "" || !req.Plan.Valid() || req.BaseKey == "" ||
		req.LayerKey == "" || req.VcpuCount <= 0 || req.MemSizeMiB <= 0 || req.CPUMillicores <= 0 || req.QuietPauseAfter < 0 {
		return nil, errors.New("fcvm: incomplete sandbox wake request")
	}
	var network string
	switch req.Network {
	case api.SandboxNetworkNone:
	case api.SandboxNetworkRegistries, api.SandboxNetworkWeb:
		network = req.Network
	default:
		return nil, fmt.Errorf("fcvm: sandbox network mode %q is not supported", req.Network)
	}
	networked := network != ""
	if req.SessionCapture && req.Snapshot == nil {
		return nil, errors.New("fcvm: a session capture restore needs its snapshot")
	}
	// A disk-only start (ADR-20261218142233 §5) boots the capture's disk
	// cold: its drive1, with the workspace volume restored beside it. The
	// memory is never restored, so no process or memory of the source
	// reaches the new session.
	coldLayer := sandboxColdLayerKey(req)
	if req.DiskOnly {
		if !req.SessionCapture {
			return nil, errors.New("fcvm: a disk-only start needs a session capture")
		}
		req.Snapshot = nil
	}
	if req.Volume != "" && !req.SessionCapture {
		req.Snapshot = nil
	}
	if len(req.NamedVolumes) > 0 {
		if err := validNamedVolumeDrives(req.NamedVolumes); err != nil {
			return nil, err
		}
		// A fork or checkpoint restores its source's capture with the same
		// read-only versions (ADR-20261209094558 §2.5), and a fork with its
		// own copies of the volumes its source writes, cloned with the
		// capture (ADR-20261227150000 §4). A resume restores its own pause
		// capture with its writer's volume as the pause left it. Any other
		// session with named volumes cold boots.
		if !req.SessionCapture {
			req.Snapshot = nil
		}
	}
	if req.Snapshot != nil && req.Snapshot.Networkless == networked {
		return nil, fmt.Errorf("fcvm: a %s sandbox cannot restore this snapshot's network", req.Network)
	}
	dialer, ok := m.vmm.(SandboxDialer)
	if !ok {
		return nil, errors.New("fcvm: the vmm cannot dial sandbox sessions")
	}
	layer := req.LayerKey
	// The desktop base's commands have no manifest: the platform sandbox
	// layer is its drive1 (ADR-20261124075005 amendment 2).
	desktopBase := req.ImageKey == "" && storagekey.IsSandboxDesktopBase(req.BaseKey)
	var manifest, dockerBoot string
	// A session in network mode none is offline: vmmd offers it no Docker
	// Hub cache, whose fetches leave from the host (ADR-20261207161113 §1,
	// §6). It runs images it loads or its template already holds.
	mirror := m.sandboxDockerMirror && req.Network != api.SandboxNetworkNone
	if req.ImageKey != "" {
		layer = req.ImageKey
		encoded, err := sandboxManifest(req.StartCmd, req.ReadyCmd, req.ReadyTimeout)
		if err != nil {
			return nil, fmt.Errorf("fcvm: sandbox manifest: %w", err)
		}
		manifest = string(encoded)
		dockerBoot, err = sandboxDockerBoot(req.Docker, req.StartCmd != "" || req.ReadyCmd != "", mirror)
		if err != nil {
			return nil, fmt.Errorf("fcvm: sandbox docker boot: %w", err)
		}
	} else if (req.StartCmd != "" || req.ReadyCmd != "") && !desktopBase {
		return nil, errors.New("fcvm: sandbox commands need an image drive or the desktop base")
	}
	if req.Browser && (req.ImageKey != "" || req.StartCmd != "" || req.ReadyCmd != "") {
		return nil, errors.New("fcvm: the sandbox browser goes with a preset session, without commands of its own")
	}
	upstream, err := m.sandboxEgressProxy(req)
	if err != nil {
		return nil, err
	}
	creds, err := m.openSandboxCredentials(req)
	if err != nil {
		return nil, err
	}
	var broker *agentproxy.BrokerSpec
	if creds != nil {
		broker = creds.broker
	}
	// A cold boot runs an image's template commands before egress_trust
	// below: guest-init installs the trust from this file first.
	trustBoot, err := sandboxEgressTrustBoot(creds, manifest != "" && (req.StartCmd != "" || req.ReadyCmd != ""))
	if err != nil {
		return nil, fmt.Errorf("fcvm: sandbox egress trust boot: %w", err)
	}
	privateBoot, err := sandboxPrivateBoot(req.PrivateDomains, manifest != "" && (req.StartCmd != "" || req.ReadyCmd != ""))
	if err != nil {
		return nil, fmt.Errorf("fcvm: sandbox private boot: %w", err)
	}
	bucketsBoot, err := sandboxBucketsBoot(req.BucketMounts, manifest != "" && (req.StartCmd != "" || req.ReadyCmd != ""))
	if err != nil {
		return nil, fmt.Errorf("fcvm: sandbox bucket folders: %w", err)
	}
	// Every session restored from a snapshot tracks dirty pages
	// (ADR-20261124075005 amendment 6), ephemeral ones too: any running
	// session can be forked, and a persistent session (it has a volume) never
	// restores a warm snapshot, so tracking only persistent sessions would
	// track no warm-started one. Tracking's cost was within run-to-run noise
	// (ADR-20261122132055).
	var layerBytes int64
	if !req.warmCapture {
		layerBytes = sandboxLayerBytes(req.Plan, req.Volume)
	}
	wakeCtx := ctx
	if req.SessionCapture && req.Snapshot != nil {
		wakeCtx = withSessionResumeHookBudget(ctx)
	}
	inst, err := m.Wake(wakeCtx, WakeRequest{
		Instance: req.Instance, ExecutionOnly: true, sandboxID: req.SandboxID, sandboxNetwork: network,
		sandboxWarmCapture: req.warmCapture,
		sandboxEgressAllow: req.EgressAllow, sandboxEgressDeny: req.EgressDeny, sandboxTrafficLog: req.TrafficLog,
		sandboxManifest: manifest, sandboxDockerBoot: dockerBoot, sandboxEgressTrustBoot: trustBoot, sandboxPrivateBoot: privateBoot, sandboxBucketsBoot: bucketsBoot, AccountID: req.AccountID, Plan: req.Plan,
		BaseKey: req.BaseKey, LayerKey: layer, VcpuCount: req.VcpuCount, MemSizeMiB: req.MemSizeMiB,
		CPUMillicores: req.CPUMillicores, QuietPauseAfter: req.QuietPauseAfter, Snapshot: req.Snapshot,
		sandboxVolume: req.Volume, sandboxNamedVolumes: req.NamedVolumes, sandboxLayerBytes: layerBytes,
		sandboxColdLayerKey: coldLayer,
		sandboxTrackDirty:   req.Snapshot != nil, sandboxEgressProxy: upstream, sandboxBroker: broker,
		sandboxDedicatedEgress: req.DedicatedEgress,
		sandboxDocker:          req.Docker && req.Network != api.SandboxNetworkNone,
	})
	if err != nil {
		return nil, err
	}
	destroy := func(cause error) (*Instance, error) {
		destroyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentRunDestroyTimeout)
		defer cancel()
		return nil, errors.Join(cause, m.Destroy(destroyCtx, req.Instance))
	}
	if inst == nil || !inst.ExecutionOnly || inst.SandboxID != req.SandboxID || inst.Lease.Networkless == networked ||
		networked && !inst.Net.DNSGated || inst.Net.SandboxRegistries != (network == api.SandboxNetworkRegistries) ||
		inst.Net.SandboxWeb != (network == api.SandboxNetworkWeb) {
		return destroy(fmt.Errorf("fcvm: sandbox wake did not produce a %s sandbox VM", req.Network))
	}
	listenWait := agentRunDialWindow + req.ReadyTimeout
	if dockerBoot != "" {
		// A cold boot starts Docker before the commands.
		listenWait += sandboxDockerStartBudget()
	}
	if err := awaitSandboxListener(ctx, dialer, req.Instance, listenWait); err != nil {
		return destroy(err)
	}
	if layerBytes > 0 {
		m.growSandboxWorkspace(ctx, dialer, req.Instance, inst.Method == WakeRestore, layerBytes)
	}
	// Before any browser, desktop or template command vmmd starts, on every
	// boot and restore: the guest trusts the CA and holds the placeholders,
	// or the session ends (ADR-20261208174206 §5). A cold boot's manifest
	// commands ran after guest-init installed them from trustBoot; this
	// finds them installed.
	if creds != nil {
		if err := installSandboxEgressTrust(ctx, dialer, req.Instance, creds); err != nil {
			return destroy(err)
		}
	}
	// Before Docker, whose containers take the session's resolver, and before
	// any command. A restored pause capture still runs its relay, and takes
	// the names again.
	if len(req.PrivateDomains) > 0 {
		if err := startSandboxPrivate(ctx, dialer, req.Instance, req.PrivateDomains); err != nil {
			return destroy(err)
		}
	}
	// Before Docker, whose containers may bind them, and before any command. A
	// restored pause capture still shows them, and forgets their old names.
	if len(req.BucketMounts) > 0 {
		if err := mountSandboxBuckets(ctx, dialer, req.Instance, req.BucketMounts); err != nil {
			return destroy(err)
		}
	}
	// Docker starts on the grown drive and before a template's commands,
	// which may use it (ADR-20261207161113 §3). A restored pause capture
	// already runs it. A cold boot with commands started it from
	// sandbox-docker.json before them; docker_start then reads that start's
	// outcome.
	if req.Docker && (!req.SessionCapture || inst.Method != WakeRestore) {
		version, err := startSandboxDocker(ctx, dialer, req.Instance, mirror)
		if err != nil {
			return destroy(err)
		}
		m.log.Info("fcvm: sandbox docker started", "instance", req.Instance, "version", version)
	}
	// A cold boot ran the commands from its manifest; a warm snapshot was
	// captured before them. The browser's and the desktop base's commands
	// have no manifest, so they run here after either. A restored pause
	// capture already runs them.
	switch {
	case req.SessionCapture && inst.Method == WakeRestore:
	case desktopBase && (req.StartCmd != "" || req.ReadyCmd != ""):
		if err := startSandboxTemplate(ctx, dialer, req); err != nil {
			return destroy(err)
		}
	case req.Browser:
		if err := startSandboxTemplate(ctx, dialer, sandboxBrowserCommands(req)); err != nil {
			return destroy(err)
		}
	case inst.Method == WakeRestore && (req.StartCmd != "" || req.ReadyCmd != ""):
		if err := startSandboxTemplate(ctx, dialer, req); err != nil {
			return destroy(err)
		}
	}
	if req.ForkedFrom != "" && !req.DiskOnly {
		// A disk-only start booted fresh: nothing of the source runs in it
		// to be told it was forked.
		m.markSandboxForked(ctx, dialer, req)
	}
	return inst, nil
}

// markSandboxForked tells a fork's guest its source, again until
// sandboxForkMarkTimeout when the guest does not take it: an unmarked fork
// would bring its source's keep_awake commands along. A guest-init from
// before the marker refuses the op; the fork runs on without it.
func (m *Manager) markSandboxForked(ctx context.Context, dialer SandboxDialer, req SandboxWakeRequest) {
	markCtx, cancel := context.WithTimeout(ctx, sandboxForkMarkTimeout)
	defer cancel()
	for {
		res, err := askSandboxForked(markCtx, dialer, req)
		if err == nil {
			m.log.Info("fcvm: sandbox fork marked", "instance", req.Instance, "forked_from", req.ForkedFrom, "signaled", res.Signaled)
			return
		}
		var refused *sandboxproto.GuestError
		if !errors.As(err, &refused) || !refused.UnknownOp() {
			select {
			case <-markCtx.Done():
			case <-time.After(sandboxForkMarkRetry):
				continue
			}
		}
		m.log.Warn("fcvm: sandbox fork not marked", "instance", req.Instance, "forked_from", req.ForkedFrom, "err", err)
		return
	}
}

func askSandboxForked(ctx context.Context, dialer SandboxDialer, req SandboxWakeRequest) (sandboxproto.ForkedResult, error) {
	var res sandboxproto.ForkedResult
	conn, err := dialer.DialSandbox(ctx, req.Instance)
	if err != nil {
		return res, err
	}
	defer func() { _ = conn.Close() }()
	err = sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpForked, ForkedFrom: req.ForkedFrom},
		func(uint32, []byte) error { return nil }, &res)
	return res, err
}

// SandboxSessionEnvCount asks a session's guest how many session
// environment variables are set, before vmmd captures it as a
// checkpoint (ADR-20261209094558 §1.2). A guest-init from before session_state
// answers with a *sandboxproto.GuestError.
func (m *Manager) SandboxSessionEnvCount(ctx context.Context, instance, sandboxID string) (int, error) {
	conn, err := m.DialSandboxSession(ctx, instance, sandboxID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	var res sandboxproto.SessionStateResult
	if err := sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpSessionState},
		func(uint32, []byte) error { return nil }, &res); err != nil {
		return 0, fmt.Errorf("sandbox session state: %w", err)
	}
	return res.EnvCount, nil
}

// sandboxForkMarkTimeout bounds telling a fork's guest it is one.
const sandboxForkMarkTimeout = 5 * time.Second

const sandboxForkMarkRetry = 100 * time.Millisecond

// The sandbox browser's commands (ADR-20261116182615 §1): gregale-browser
// in agent-base starts Chromium and its CDP relay; its --wait polls the
// relay. vmmd owns them; no caller supplies them.
const (
	sandboxBrowserStartCmd     = "gregale-browser"
	sandboxBrowserReadyCmd     = "gregale-browser --wait 2"
	sandboxBrowserReadyTimeout = 45 * time.Second
	// sandboxBrowserPrewarmTimeout bounds the capture's prewarm.
	sandboxBrowserPrewarmTimeout = 90 * time.Second
	// sandboxBrowserPrewarmOutputBytes bounds the prewarm's output, which
	// nobody reads.
	sandboxBrowserPrewarmOutputBytes = 64 << 10
)

// sandboxBrowserCommands is req with the browser's commands.
// The start command names the plan's live view limits (ADR-20261128180713
// §1), where a plan without a live view starts no live server, and its
// download cap (ADR-20261201180101 §2). The cap goes in the environment,
// which guest-init's /bin/sh -c reads: a guest from before downloads
// ignores it, where it would refuse an unknown flag.
func sandboxBrowserCommands(req SandboxWakeRequest) SandboxWakeRequest {
	req.StartCmd = sandboxCaptureEnv(req.Plan, req.CaptureBodies) + sandboxPaymentFramesEnv(req.PaymentFrames) + sandboxSignedRequestsEnv(req.SignedRequests) + sandboxDialogsEnv(req.Dialogs) + sandboxRequestRulesEnv(req.RequestRules) +
		sandboxBrowserStartCommand(req.Plan, req.Locale, req.Device)
	req.ReadyCmd, req.ReadyTimeout = sandboxBrowserReadyCmd, sandboxBrowserReadyTimeout
	return req
}

// sandboxPaymentFramesEnv is the environment that lets the browser's agents
// type into payment providers' frames (ADR-20261128180713 §4), or "" when
// the session does not allow it. Its act processes ask start for it; a
// guest from before frames ignores it.
func sandboxPaymentFramesEnv(allow bool) string {
	if !allow {
		return ""
	}
	return "GREGALE_BROWSER_PAYMENT_FRAMES=1 "
}

// sandboxSignedRequestsEnv is the environment that has the browser sign its
// requests (ADR-20261226130000), or "". A guest from before signing ignores it.
func sandboxSignedRequestsEnv(signed bool) string {
	if !signed {
		return ""
	}
	return "GREGALE_BROWSER_SIGNED_REQUESTS=1 "
}

// sandboxCaptureEnv is the environment that keeps bodies in the browser's
// network capture, up to the plan's budget (ADR-20261206083500 §3), or ""
// when the session does not ask. A guest from before capture ignores it.
func sandboxCaptureEnv(plan api.Plan, bodies bool) string {
	budget := api.SandboxBrowserCaptureBodiesMaxBytes[plan.PlanIndex()] >> 20
	if !bodies || budget < 1 {
		return ""
	}
	return fmt.Sprintf("GREGALE_BROWSER_CAPTURE_BODIES=1 GREGALE_BROWSER_CAPTURE_BODIES_MB=%d ", budget)
}

// sandboxDialogsEnv is the environment that sets how the browser answers
// its pages' JavaScript dialogs (ADR-20261206152828 §2), or "" for auto or
// a policy that is not one. A guest from before dialogs ignores it.
func sandboxDialogsEnv(policy string) string {
	if policy == "" || !api.ValidSandboxBrowserDialogs(policy) {
		return ""
	}
	return "GREGALE_BROWSER_DIALOGS=" + policy + " "
}

// sandboxRequestRulesEnv is the environment that gives the browser its
// request rules and their revision ({revision, rules}) from its first page
// (ADR-20261214102716 §3), base64 so the
// shell reads it as one word, or "" for none. A guest from before request
// rules ignores it.
func sandboxRequestRulesEnv(rules []byte) string {
	if len(rules) == 0 {
		return ""
	}
	return "GREGALE_BROWSER_REQUEST_RULES_B64=" + base64.StdEncoding.EncodeToString(rules) + " "
}

// sandboxBrowserStartCommand is the browser's start command on plan, with
// the session's locale settings (ADR-20261204171327 §3) and device
// (ADR-20261205144118 §3) when they are valid; vmmd refused invalid ones
// before.
func sandboxBrowserStartCommand(plan api.Plan, locale api.SandboxLocaleSettings, device api.SandboxDeviceSettings) string {
	i := plan.PlanIndex()
	env := fmt.Sprintf("GREGALE_BROWSER_DOWNLOAD_MAX_MB=%d ", api.SandboxBrowserDownloadMaxMB[i])
	if locale.Problem() == "" {
		env += locale.BrowserEnv()
	}
	if device.Problem() == "" {
		env += device.BrowserEnv()
	}
	if api.SandboxLiveViewersMax[i] < 1 {
		// Explicit: the guest's own default starts a live server.
		return env + sandboxBrowserStartCmd + " --live-viewers 0"
	}
	return env + fmt.Sprintf("%s --live-viewers %d --live-fps %d", sandboxBrowserStartCmd, api.SandboxLiveViewersMax[i], api.SandboxLiveViewFPS[i])
}

// prewarmSandboxBrowser runs gregale-browser --prewarm in a capture's VM:
// it starts Chromium, waits for it, stops it and deletes its profile, so
// Chromium's files are in the snapshot's page cache and nothing that runs is
// (ADR-20261116182615 §2).
func prewarmSandboxBrowser(ctx context.Context, dialer SandboxDialer, instance string) error {
	return prewarmSandbox(ctx, dialer, instance, "browser", []string{sandboxBrowserStartCmd, "--prewarm"}, sandboxBrowserPrewarmTimeout)
}

// sandboxDockerPrewarm reads the binaries a Docker Engine start runs, so they
// are in the snapshot's page cache. It starts none of them: a running dockerd
// would share its state with every session restored from the snapshot.
const (
	sandboxDockerPrewarm        = `for b in dockerd containerd containerd-shim-runc-v2 runc docker; do p=$(command -v "$b") && cat "$p" >/dev/null || exit 1; done`
	sandboxDockerPrewarmTimeout = 60 * time.Second
)

// prewarmSandboxDocker reads the Docker Engine into a capture VM's page cache
// (ADR-20261207161113 §13).
func prewarmSandboxDocker(ctx context.Context, dialer SandboxDialer, instance string) error {
	return prewarmSandbox(ctx, dialer, instance, "Docker", []string{"/bin/sh", "-c", sandboxDockerPrewarm}, sandboxDockerPrewarmTimeout)
}

// The desktop's prewarm (ADR-20261124075005 §3b): gregale-desktop in the
// platform desktop image starts the desktop, waits for it, opens and closes
// Chromium, then stops everything and removes the X server's socket and
// lock, so a restored desktop starts fresh from a warm page cache.
const (
	sandboxDesktopCmd            = "/usr/local/bin/gregale-desktop"
	sandboxDesktopPrewarmTimeout = 120 * time.Second
)

// prewarmSandboxDesktop runs gregale-desktop prewarm in a capture's VM as
// the session's user.
func prewarmSandboxDesktop(ctx context.Context, dialer SandboxDialer, instance string) error {
	if err := prewarmSandbox(ctx, dialer, instance, "desktop", []string{sandboxDesktopCmd, "prewarm"}, sandboxDesktopPrewarmTimeout); err != nil {
		return err
	}
	if !desktopPrewarmDropCaches {
		return nil
	}
	return dropSandboxCaches(ctx, dialer, instance)
}

// desktopPrewarmDropCaches drops the guest's page cache after the desktop's
// prewarm (ADR-20261124075005 amendment 5): the restored desktop then reads
// its files from the shared base drive, which every desktop on the node
// keeps in the host's page cache, instead of faulting the prewarm's cached
// copies in from the snapshot's memory file. A variable only so the warm
// restore benchmark can compare both captures.
var desktopPrewarmDropCaches = true

// SyncSandbox flushes a running session guest's filesystems to its drives
// as root, so a host-side backup of a drive holds what the guest wrote
// (ADR-20261209094558 §2.3).
func (m *Manager) SyncSandbox(ctx context.Context, instance string) error {
	dialer, ok := m.vmm.(SandboxDialer)
	if !ok {
		return errors.New("fcvm: the vmm cannot dial sandbox sessions")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := dialer.DialSandbox(ctx, instance)
	if err != nil {
		return fmt.Errorf("fcvm: sandbox %s sync: %w", instance, err)
	}
	defer func() { _ = conn.Close() }()
	var synced sandboxproto.SyncResult
	if err := sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpSync},
		func(uint32, []byte) error { return nil }, &synced); err == nil && synced.Synced {
		return nil
	}
	// A guest-init from before OpSync: sync through the image's shell, on a
	// fresh connection.
	_ = conn.Close()
	if conn, err = dialer.DialSandbox(ctx, instance); err != nil {
		return fmt.Errorf("fcvm: sandbox %s sync: %w", instance, err)
	}
	var res sandboxproto.ExecResult
	op := sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"/bin/sh", "-c", "sync"}, RunAs: sandboxproto.RunAsRoot,
		TimeoutMillis: 25_000, MaxOutputBytes: 4096}
	if err := sandboxproto.Do(ctx, conn, op, func(uint32, []byte) error { return nil }, &res); err != nil {
		return fmt.Errorf("fcvm: sandbox %s sync: %w", instance, err)
	}
	if res.ExitCode != 0 || res.TimedOut {
		return fmt.Errorf("fcvm: sandbox %s sync exited %d (timed out %v)", instance, res.ExitCode, res.TimedOut)
	}
	return nil
}

// dropSandboxCaches syncs and drops the guest's clean page cache as root.
func dropSandboxCaches(ctx context.Context, dialer SandboxDialer, instance string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, err := dialer.DialSandbox(ctx, instance)
	if err != nil {
		return fmt.Errorf("fcvm: sandbox %s drop caches: %w", instance, err)
	}
	defer func() { _ = conn.Close() }()
	var res sandboxproto.ExecResult
	op := sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"/bin/sh", "-c", "sync && echo 1 > /proc/sys/vm/drop_caches"},
		RunAs: sandboxproto.RunAsRoot, TimeoutMillis: 20_000, MaxOutputBytes: 4096}
	if err := sandboxproto.Do(ctx, conn, op, func(uint32, []byte) error { return nil }, &res); err != nil {
		return fmt.Errorf("fcvm: sandbox %s drop caches: %w", instance, err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("fcvm: sandbox %s drop caches exited %d", instance, res.ExitCode)
	}
	return nil
}

// sandboxPrewarmErrorBytes is how much of a failed prewarm's output its error
// keeps.
const sandboxPrewarmErrorBytes = 512

// prewarmSandbox runs one prewarm command in a capture's VM with a plain
// exec and needs it to exit 0 within timeout.
func prewarmSandbox(ctx context.Context, dialer SandboxDialer, instance, what string, argv []string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout+sandboxTemplateStartSlack)
	defer cancel()
	conn, err := dialer.DialSandbox(ctx, instance)
	if err != nil {
		return fmt.Errorf("fcvm: sandbox %s %s prewarm: %w", instance, what, err)
	}
	defer func() { _ = conn.Close() }()
	var res sandboxproto.ExecResult
	op := sandboxproto.Request{Op: sandboxproto.OpExec, Argv: argv,
		TimeoutMillis: timeout.Milliseconds(), MaxOutputBytes: sandboxBrowserPrewarmOutputBytes}
	// Only Gregale's own images are prewarmed, before any session, so the
	// output holds no customer data. Its end, where a failed command says why,
	// goes in the error.
	var output []byte
	if err := sandboxproto.Do(ctx, conn, op, func(_ uint32, b []byte) error {
		output = append(output, b...)
		output = output[max(0, len(output)-sandboxPrewarmErrorBytes):]
		return nil
	}, &res); err != nil {
		return fmt.Errorf("fcvm: sandbox %s %s prewarm: %w", instance, what, err)
	}
	if res.ExitCode != 0 || res.TimedOut || res.Signal != 0 {
		return fmt.Errorf("fcvm: sandbox %s %s prewarm exited %d (signal %d, timed out %v): %q", instance, what, res.ExitCode, res.Signal, res.TimedOut, output)
	}
	return nil
}

// sandboxTemplateStartSlack is the time template_start may take beyond the
// ready timeout: the start command's launch and the answer.
const sandboxTemplateStartSlack = 10 * time.Second

// startSandboxTemplate runs a restored session's template commands and
// returns once the ready command passed.
func startSandboxTemplate(ctx context.Context, dialer SandboxDialer, req SandboxWakeRequest) error {
	startCtx, cancel := context.WithTimeout(ctx, req.ReadyTimeout+sandboxTemplateStartSlack)
	defer cancel()
	conn, err := dialer.DialSandbox(startCtx, req.Instance)
	if err != nil {
		return fmt.Errorf("fcvm: sandbox %s template start: %w", req.Instance, err)
	}
	defer func() { _ = conn.Close() }()
	op := sandboxproto.Request{Op: sandboxproto.OpTemplateStart, StartCmd: req.StartCmd, ReadyCmd: req.ReadyCmd,
		TimeoutMillis: req.ReadyTimeout.Milliseconds()}
	if err := sandboxproto.Do(startCtx, conn, op, func(uint32, []byte) error { return nil }, nil); err != nil {
		return fmt.Errorf("fcvm: sandbox %s template start: %w", req.Instance, err)
	}
	return nil
}

// awaitSandboxListener dials the guest's sandbox port until it answers. Wake
// returns once Firecracker is up, before guest-init listens. The probe
// connection carries no request; the guest drops it.
func awaitSandboxListener(ctx context.Context, dialer SandboxDialer, instance string, window time.Duration) error {
	waitCtx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	for {
		conn, err := dialer.DialSandbox(waitCtx, instance)
		if err == nil {
			return conn.Close()
		}
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("fcvm: sandbox %s never listened: %w", instance, err)
		case <-time.After(executionDialStep):
		}
	}
}

// networkless reports whether a wake boots without a tenant network: every
// execution-only VM except a sandbox session in registries or web mode and a
// Run with an allowlist.
func (r WakeRequest) networkless() bool { return r.ExecutionOnly && r.sandboxNetwork == "" }

// applySandboxRegistriesEgress is a registries-mode sandbox's egress
// (ADR-20261027090013 §6, under ADR-361 and ADR-373): DNS pinned to the
// registries-only resolver, new TCP only to addresses it answered and only on
// 443, and the plan's connection rates. No bridge service, database or
// extra port is reachable.
func applySandboxRegistriesEgress(nc *netns.Config, plan api.Plan) {
	nc.SandboxRegistries = true
	// The tenant is root in the guest (§10): the netns accepts only the
	// fixed MAC and GuestIP from the tap.
	nc.GuestMAC = netns.SandboxGuestMAC
	nc.DNSGated = true
	nc.EgressPorts = []uint16{443}
	if lim, ok := api.LimitsFor(plan); ok {
		nc.EgressConnRate, nc.EgressConnBurst = lim.EgressNewConnPerSecond, lim.EgressNewConnBurst
		nc.EgressDestConnRate, nc.EgressDestConnBurst = lim.EgressNewConnPerDestPerSecond, lim.EgressNewConnPerDestBurst
	}
}

// sandboxWebEgressPorts are the ports a web-mode session reaches
// (ADR-20261112121456 §2). QUIC stays dropped (ADR-361), so browsers fall
// back to TCP.
var sandboxWebEgressPorts = []uint16{80, 443}

// applySandboxWebEgress is a web-mode sandbox's egress (ADR-20261112121456
// §2, under ADR-361 and ADR-373): DNS pinned to the public-names resolver,
// new TCP only to addresses it answered and only on 80 and 443, and the
// plan's connection rates. Like registries mode, no bridge service, database
// or private service address is reachable.
func applySandboxWebEgress(nc *netns.Config, plan api.Plan) {
	nc.SandboxWeb = true
	// The tenant is root in the guest (ADR-20261027090013 §10).
	nc.GuestMAC = netns.SandboxGuestMAC
	nc.DNSGated = true
	nc.EgressPorts = slices.Clone(sandboxWebEgressPorts)
	if lim, ok := api.LimitsFor(plan); ok {
		nc.EgressConnRate, nc.EgressConnBurst = lim.EgressNewConnPerSecond, lim.EgressNewConnBurst
		nc.EgressDestConnRate, nc.EgressDestConnBurst = lim.EgressNewConnPerDestPerSecond, lim.EgressNewConnPerDestBurst
	}
}

// errSandboxWebNeedsGateway refuses a web-mode session on a node whose
// tenant egress leaves from its own address (ADR-20261112121456 §3).
var errSandboxWebNeedsGateway = errors.New("sandbox web egress needs the tenant egress gateway (FAAS_TENANT_EGRESS_IFACE), which this node does not route through")

// sandboxWebEgressRefusal reports why this node cannot boot a web-mode
// session, or nil. It fails closed: without DNS gating, or without the
// agent tunnel or the ADR-372 gateway unless the operator allowed node
// egress for a test fleet.
func (m *Manager) sandboxWebEgressRefusal() error {
	if m.dnsGatingOff {
		return errors.New("sandbox web egress needs DNS-gated egress, which this vmmd has switched off")
	}
	if m.sandboxWebNodeEgress || m.agentEgressOn() {
		// The agent tunnel carries the session (ADR-20261117185346), and
		// prepareAgentEgressWake refuses the boot when it cannot.
		return nil
	}
	if p := netns.ActiveHostPolicyForRender(); p == nil || strings.TrimSpace(p.TenantEgressIface) == "" {
		return errSandboxWebNeedsGateway
	}
	return nil
}

// SandboxTaskResult is a sandbox task command's end (ADR-20261116182615 §3):
// its exit code and standard output, capped at the task's limit, and the
// start of its standard error.
type SandboxTaskResult struct {
	ExitCode  int
	Output    []byte
	TimedOut  bool
	Truncated bool
	// Stderr is the last api.SandboxTaskStderrMaxBytes of standard error,
	// starting on a UTF-8 boundary, which a failed session action answers
	// when it printed nothing else: gregale-browser and gregale-desktop
	// print why last, after any noise from the programs they run.
	// StderrCut is whether earlier standard error was dropped.
	Stderr    []byte
	StderrCut bool
}

// keepStderrTail appends data to the standard error kept so far and keeps
// its last api.SandboxTaskStderrMaxBytes, from a rune's first byte.
func keepStderrTail(kept, data []byte, cut bool) ([]byte, bool) {
	kept = append(kept, data...)
	over := len(kept) - api.SandboxTaskStderrMaxBytes
	if over <= 0 {
		return kept, cut
	}
	for over < len(kept) && !utf8.RuneStart(kept[over]) {
		over++
	}
	return append([]byte(nil), kept[over:]...), true
}

// runSandboxExec runs op, writing input to its standard input first when
// there is any, and decodes its result into res.
func runSandboxExec(ctx context.Context, conn net.Conn, op sandboxproto.Request, input []byte, collect func(uint32, []byte) error,
	res *sandboxproto.ExecResult) error {
	if input == nil {
		return sandboxproto.Do(ctx, conn, op, collect, res)
	}
	c, err := sandboxproto.Start(ctx, conn, op)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if err := c.Send(ctx, sandboxproto.FrameStdin, input); err != nil {
		return fmt.Errorf("send input: %w", err)
	}
	if err := c.Send(ctx, sandboxproto.FrameStdinEOF, nil); err != nil {
		return fmt.Errorf("end input: %w", err)
	}
	raw, err := c.Wait(ctx, collect)
	if err != nil {
		return err
	}
	return sandboxproto.DecodeStrict(raw, res)
}

// RunSandboxTask runs argv in sandboxID's VM as the session's user, bounded
// by timeout, and returns its exit code, at most maxOutput bytes of its
// standard output and the start of its standard error.
func (m *Manager) RunSandboxTask(ctx context.Context, instance, sandboxID string, argv []string, timeout time.Duration, maxOutput int64) (SandboxTaskResult, error) {
	return m.RunSandboxTaskInput(ctx, instance, sandboxID, argv, nil, timeout, maxOutput)
}

// RunSandboxTaskInput is RunSandboxTask with input written to the
// command's standard input, which then ends (ADR-20261124075005 amendment
// 27: a typed secret travels this way, never in argv). nil input sends
// nothing and leaves standard input as RunSandboxTask does.
func (m *Manager) RunSandboxTaskInput(ctx context.Context, instance, sandboxID string, argv []string, input []byte, timeout time.Duration,
	maxOutput int64) (SandboxTaskResult, error) {
	if len(argv) == 0 || timeout <= 0 || maxOutput <= 0 {
		return SandboxTaskResult{}, errors.New("fcvm: incomplete sandbox task")
	}
	// timeout covers the connect too: callers pass what is left of an
	// action's time.
	deadline := time.Now().Add(timeout)
	ctx, cancel := context.WithTimeout(ctx, timeout+sandboxTemplateStartSlack)
	defer cancel()
	dialCtx, dialed := context.WithDeadline(ctx, deadline)
	conn, err := m.DialSandboxSessionPatiently(dialCtx, instance, sandboxID)
	dialed()
	if err != nil {
		return SandboxTaskResult{}, fmt.Errorf("fcvm: sandbox %s task: %w", instance, err)
	}
	defer func() { _ = conn.Close() }()
	timeout = max(time.Until(deadline), time.Millisecond)
	var out SandboxTaskResult
	collect := func(stream uint32, data []byte) error {
		if stream == sandboxproto.FrameStderr {
			out.Stderr, out.StderrCut = keepStderrTail(out.Stderr, data, out.StderrCut)
			return nil
		}
		if stream != sandboxproto.FrameStdout {
			return nil
		}
		room := maxOutput - int64(len(out.Output))
		if int64(len(data)) > room {
			data, out.Truncated = data[:max(room, 0)], true
		}
		out.Output = append(out.Output, data...)
		return nil
	}
	var res sandboxproto.ExecResult
	op := sandboxproto.Request{Op: sandboxproto.OpExec, Argv: argv, TimeoutMillis: timeout.Milliseconds(), MaxOutputBytes: maxOutput}
	if err := runSandboxExec(ctx, conn, op, input, collect, &res); err != nil {
		return SandboxTaskResult{}, fmt.Errorf("fcvm: sandbox %s task: %w", instance, err)
	}
	out.ExitCode, out.TimedOut = res.ExitCode, res.TimedOut
	out.Truncated = out.Truncated || res.OutputTruncated
	return out, nil
}
