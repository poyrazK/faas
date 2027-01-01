package vmmdgrpc

// The v2 stream bridge is a long-lived HTTP/2 server. Keeping one bridge and
// one unix-socket transport per live instance removes a process fork, socket
// bind, readiness poll, and transport handshake from every invocation.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/bridgeregistry"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/instancebridge"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/sdunit"
	"golang.org/x/net/http2"
)

const (
	streamBridgeIdleTimeout     = 2 * time.Minute
	streamBridgeReapInterval    = 30 * time.Second
	streamBridgePersistentEnv   = "FAAS_STREAM_BRIDGE_PERSISTENT"
	streamBridgePersistentValue = "1"
)

type streamBridgeSpawnFunc func(context.Context, string, string, bridgeIdentity, string, string, uint32, string, []string) (*exec.Cmd, *bytes.Buffer, error)

type streamBridgeEntry struct {
	key      string
	target   *netns.PublicForwardTarget
	instance string
	netns    string
	port     uint32
	protocol string
	identity bridgeIdentity
	socket   string
	cmd      *exec.Cmd
	stderr   *bytes.Buffer
	// unit is set instead of cmd when the bridge runs as a systemd unit
	// (bridge_unit.go).
	unit *bridgeUnit
	// expires is when the bridge starts to fail every request: set on an
	// adopted unit whose vmmd passed it a point in time instead of a
	// duration (bridgeUnitDeadline). Zero means never.
	expires time.Time
	// draining is set on an expired bridge that still carries leases, such as
	// open sessions, when a new bridge takes the instance's new work
	// (drainLocked). Guarded by the manager's mu.
	draining bool
	// control is the bridge unit's control connection (bridge_control.go);
	// nil without FAAS_INSTANCE_BRIDGE_CONTROL. Guarded by the manager's mu.
	control *instancebridge.ControlClient
	// gate reports that the bridge has a gate (bridge_gate.go, P1d slice
	// 2), and watch is its running resume watcher. Guarded by the
	// manager's mu. frozen reports that vmmd froze its gate (slice 3): a
	// freeze then keeps the bridge instead of closing it, and noFreeze that
	// the bridge predates FREEZE and CLOSE.
	gate     bool
	watch    *resumeWatch
	frozen   bool
	noFreeze bool
	// reports is set once the bridge took its HTTP cap: it reports
	// forwardd's exchanges (bridge_events.go) and answers INFLIGHT.
	// Guarded by the manager's mu.
	reports bool
	// reportedSeen is the bridge's reported-exchange count at vmmd's last
	// read (bridge_control.go). Guarded by the manager's mu.
	reportedSeen uint64
	// httpCap is the HTTP cap vmmd last set on the bridge, and capSet that
	// it was the instance's known cap (bridge_events.go). Guarded by the
	// manager's mu.
	httpCap int
	capSet  bool
	// open is the reported exchanges the bridge says are in flight (its
	// OPEN events) and openKnown that it said. Guarded by the manager's mu.
	open      int
	openKnown bool
	client    *http.Client
	transport *http2.Transport
	waitDone  chan struct{}
	waitMu    sync.Mutex
	waitErr   error

	// guestErrors counts consecutive responses the bridge answered itself
	// because its guest connection failed (bridgecompletion.GuestErrorHeader).
	guestErrors int

	ready    chan struct{}
	starting bool
	startErr error
	closed   bool
	active   int
	lastUsed time.Time
}

func (e *streamBridgeEntry) mapKey() string {
	if e.key != "" {
		return e.key
	}
	return e.instance
}

// streamBridgeStart is what prewarm needs to start an instance's bridge.
type streamBridgeStart struct {
	target      *netns.PublicForwardTarget
	identity    bridgeIdentity
	instance    string
	netns       string
	port        uint32
	appProtocol string
}

// rememberLocked records the start of an entry. The caller holds m.mu.
func (m *streamBridgeManager) rememberLocked(entry *streamBridgeEntry, appProtocol string) {
	if m.started == nil {
		m.started = make(map[string]streamBridgeStart)
	}
	m.started[entry.mapKey()] = streamBridgeStart{target: entry.target, identity: entry.identity, instance: entry.instance, netns: entry.netns,
		port: entry.port, appProtocol: appProtocol}
}

type streamBridgeLease struct {
	manager *streamBridgeManager
	entry   *streamBridgeEntry
	once    sync.Once
}

func (l *streamBridgeLease) release() {
	if l == nil || l.manager == nil || l.entry == nil {
		return
	}
	l.once.Do(func() { l.manager.release(l.entry) })
}

type streamBridgeManager struct {
	mu      sync.Mutex
	entries map[string]*streamBridgeEntry
	// started holds, by entry key, what started each live instance's bridge.
	// It outlives the entry (idle reaping, a freeze) so a thaw can start the
	// bridge again beside the resume; forget drops it with the instance.
	started map[string]streamBridgeStart
	// instanceGuestErrors counts consecutive guest-connection failures per
	// instance across its bridges (noteGuestTransport); forget drops it.
	instanceGuestErrors map[string]int
	log                 *slog.Logger
	// Bridge gates (bridge_gate.go). quietGate reads vmmd's quiet pause
	// state; resumeHeld, when set, resumes an instance whose bridge holds work.
	// Guarded by mu.
	quietGate  quietGateReader
	resumeHeld func(instance string)
	// onEvent acts on bridges' reported-exchange events and httpCap is the
	// HTTP cap each bridge gets (bridge_events.go); nil keeps WATCH.
	// Guarded by mu.
	onEvent bridgeEventHandler
	httpCap func(instance string) (int, bool)
	// activityHolds are the instances vmmd's activity tracker holds active
	// because only their bridges report work (bridge_control.go). Guarded
	// by mu.
	activityHolds map[string]bool
	// registry publishes unit bridges for forwardd (bridge_registry.go);
	// nil unless FAAS_INSTANCE_BRIDGE_REGISTRY=1. Guarded by mu.
	registry *bridgeregistry.Writer
	// regMu serializes registry writes, so a pass cannot publish a bridge
	// that a close unpublished meanwhile.
	regMu sync.Mutex
	// reportedOpen sums, per instance, its bridges' open counts
	// (bridge_events.go). Guarded by mu.
	reportedOpen map[string]int
	// activityReadFailures counts the consecutive failed reads of a held
	// instance's bridges (bridge_control.go). Guarded by mu.
	activityReadFailures map[string]int

	idleTimeout  time.Duration
	reapInterval time.Duration
	now          func() time.Time
	spawn        streamBridgeSpawnFunc
	socketPath   func(string, bridgeIdentity) string
	waitSocket   func(string, time.Duration) error
	newTransport func(string, bridgeIdentity) *http2.Transport
	stop         func(context.Context, *exec.Cmd, *bytes.Buffer) error

	// Bridge units (bridge_unit.go). unitsOn defaults to
	// InstanceBridgeUnitsEnabled; units is the systemd connection, opened
	// on first use by connectUnits.
	unitsOn         func() bool
	unitMu          sync.Mutex
	units           sdunit.Manager
	connectUnits    func(context.Context) (sdunit.Manager, error)
	openUnitProcess unitProcessOpener
	probeSocket     func(string, bridgeIdentity) error
	unitDeadline    func(pid int) (time.Time, error)
	// journal records unit runs for adoption (bridge_unit_adopt.go);
	// keepUnits leaves units running at shutdown for a successor.
	journal   instanceBridgeJournal
	keepUnits bool

	reaperOnce sync.Once
	reaperCtx  context.Context
	cancel     context.CancelFunc
	closed     bool
	starts     sync.WaitGroup

	// headroom is vmmd's bridge_stream_headroom switch
	// (ADR-20261026120000): a saturated bridge connection opens another
	// instead of queueing requests, and the bridge sizes its guest pool to
	// its stream cap with a short guest dial timeout.
	headroom atomic.Bool

	// gomaxprocs and gogc are vmmd's stream_bridge_gomaxprocs and
	// stream_bridge_gogc, passed to each bridge it starts; 0 keeps Go's
	// default.
	gomaxprocs, gogc atomic.Int64
}

func (m *streamBridgeManager) setGoRuntime(gomaxprocs, gogc int) {
	m.gomaxprocs.Store(int64(gomaxprocs))
	m.gogc.Store(int64(gogc))
}

// bridgeGuestHeadroomEnv tells a bridge to size its guest pool to its stream
// cap and to dial the guest with a short timeout (cmd/vmmd-stream-bridge).
const bridgeGuestHeadroomEnv = "FAAS_BRIDGE_GUEST_HEADROOM"

func newStreamBridgeManager(log *slog.Logger) *streamBridgeManager {
	if log == nil {
		log = slog.Default()
	}
	return &streamBridgeManager{
		entries:      make(map[string]*streamBridgeEntry),
		started:      make(map[string]streamBridgeStart),
		log:          log,
		idleTimeout:  streamBridgeIdleTimeout,
		reapInterval: streamBridgeReapInterval,
		now:          time.Now,
		spawn:        streamBridgeSpawn,
		// Each bridge entry gets its own socket, so a replaced bridge never
		// unlinks a live one's listener.
		socketPath:   streamBridgeSockPathForRequest,
		waitSocket:   waitForUnixSock,
		newTransport: newStreamBridgeH2CTransport,
		stop:         stopStreamBridge,

		unitsOn:         InstanceBridgeUnitsEnabled,
		connectUnits:    connectSystemd,
		openUnitProcess: openUnitProcessReal,
		probeSocket:     probeBridgeSocket,
		unitDeadline:    bridgeUnitDeadline,
	}
}

func (m *streamBridgeManager) unitsEnabled() bool {
	return m.unitsOn != nil && m.unitsOn()
}

// drainLocked makes room for a new bridge beside entry, an expired one whose
// leases are still open: the deadline ends HTTP requests, never sessions, so
// stopping the bridge would cut connections that still work. entry stays in
// m.entries under a key of its own, so activity reads, gates and the
// instance's teardown still reach it, and reapIdle stops it once its last
// lease is released. The caller holds m.mu.
func (m *streamBridgeManager) drainLocked(entry *streamBridgeEntry) {
	delete(m.entries, entry.mapKey())
	entry.draining = true
	entry.key = entry.instance + "#draining " + entry.socket
	m.entries[entry.key] = entry
}

// alive reports whether the entry's bridge still runs.
func (e *streamBridgeEntry) alive() bool {
	if e.unit != nil {
		return e.unit.proc.alive()
	}
	return streamBridgeProcessAlive(e.cmd)
}

// expired reports whether the entry's bridge has passed its fixed deadline.
// The process still runs and answers its socket, so alive cannot tell.
func (e *streamBridgeEntry) expired(now time.Time) bool {
	return !e.expires.IsZero() && !now.Before(e.expires)
}

func (m *streamBridgeManager) acquire(ctx context.Context, req *vmmdpb.ForwardHTTPRequestInit, netnsName string, id bridgeIdentity) (*streamBridgeLease, error) {
	if m == nil {
		return nil, errors.New("stream bridge manager is nil")
	}
	// The reaper belongs to the VMMD server, not to this request. It is
	// canceled by Server.Close, so it intentionally outlives ctx.
	m.startReaper(ctx)
	m.mu.Lock()
	// A persistent bridge is owned by this manager, not by the request that
	// happened to start it. Passing ctx here would make exec.CommandContext
	// kill the bridge as soon as that request's gRPC stream closes, leaving a
	// stale entry and socket for the next request. The reaper context is
	// canceled only by manager shutdown and therefore matches the child
	// lifetime exactly.
	bridgeCtx := m.reaperCtx
	m.mu.Unlock()
	key := streamBridgeEntryKey(req.GetInstance(), publicTarget(ctx))
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, errors.New("stream bridge manager is closed")
		}
		entry := m.entries[key]
		if entry == nil {
			port := req.GetPort()
			if port == 0 {
				port = netns.AppPort
			}
			entry = &streamBridgeEntry{
				key:      key,
				target:   publicTarget(ctx),
				instance: req.GetInstance(),
				netns:    netnsName,
				port:     port,
				protocol: streamBridgeProtocol(req),
				identity: id,
				socket:   m.socketPath(key, id),
				ready:    make(chan struct{}),
				starting: true,
				lastUsed: m.now(),
			}
			m.entries[entry.mapKey()] = entry
			m.rememberLocked(entry, req.GetAppProtocol())
			m.starts.Add(1)
			m.mu.Unlock()

			err := m.startEntry(bridgeCtx, entry, req) //nolint:contextcheck // persistent bridge follows manager lifetime, not RPC lifetime
			m.starts.Done()
			if err != nil {
				return nil, err
			}
			continue
		}
		if entry.starting {
			ready := entry.ready
			m.mu.Unlock()
			select {
			case <-ready:
				if entry.startErr != nil {
					return nil, entry.startErr
				}
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if entry.closed {
			m.mu.Unlock()
			continue
		}
		port := req.GetPort()
		if port == 0 {
			port = netns.AppPort
		}
		if entry.netns != netnsName || entry.port != port || entry.protocol != streamBridgeProtocol(req) || entry.identity != id || !samePublicTarget(entry.target, publicTarget(ctx)) {
			// An instance ID can be reused after park/destroy and wake. Never
			// send a new request through a bridge that is attached to the old
			// network namespace or runs as the old lease's bridge uid, even if
			// its child has not exited yet.
			delete(m.entries, entry.mapKey())
			entry.closed = true
			m.mu.Unlock()
			m.closeEntry(context.WithoutCancel(ctx), entry)
			continue
		}
		expired := entry.expired(m.now())
		if expired && entry.active != 0 && entry.alive() {
			m.drainLocked(entry)
			m.mu.Unlock()
			m.unpublish(entry)
			m.log.Info("vmmd: instance bridge passed its deadline; a new one takes new work while its open streams end",
				"instance", entry.instance)
			continue
		}
		if expired || !entry.alive() {
			delete(m.entries, entry.mapKey())
			entry.closed = true
			m.mu.Unlock()
			m.closeEntry(context.WithoutCancel(ctx), entry)
			continue
		}
		entry.active++
		entry.lastUsed = m.now()
		record := m.needsRecordLocked(entry)
		m.mu.Unlock()
		if record {
			m.recordUnit(entry)
		}
		return &streamBridgeLease{manager: m, entry: entry}, nil
	}
}

// acquireSession leases the instance's bridge for a raw, TCP or UDP
// session. A session names its own port, so any live bridge of the
// instance in the same namespace, identity and target serves it. With
// none, it starts the bridge as the instance's HTTP traffic would (what its
// prewarm recorded), so a later HTTP request does not replace it, or, for
// an instance with no HTTP bridge, on the session's port.
func (m *streamBridgeManager) acquireSession(ctx context.Context, instance, netnsName string, id bridgeIdentity, port uint32) (*streamBridgeLease, error) {
	if m == nil {
		return nil, errors.New("stream bridge manager is nil")
	}
	target := publicTarget(ctx)
	key := streamBridgeEntryKey(instance, target)
	m.mu.Lock()
	if entry := m.entries[key]; entry != nil && !entry.starting && !entry.closed && entry.netns == netnsName && entry.identity == id &&
		samePublicTarget(entry.target, target) && entry.alive() && !entry.expired(m.now()) {
		entry.active++
		entry.lastUsed = m.now()
		record := m.needsRecordLocked(entry)
		m.mu.Unlock()
		if record {
			m.recordUnit(entry)
		}
		return &streamBridgeLease{manager: m, entry: entry}, nil
	}
	req := &vmmdpb.ForwardHTTPRequestInit{Instance: instance, Port: port}
	if start, ok := m.started[key]; ok && start.netns == netnsName && start.identity == id && samePublicTarget(start.target, target) {
		req.Port, req.AppProtocol = start.port, start.appProtocol
	}
	m.mu.Unlock()
	return m.acquire(ctx, req, netnsName, id)
}

// prewarm publishes a starting entry before returning, then performs the
// process/socket startup in the background. A first request racing the startup
// joins the same ready channel in acquire instead of spawning a second bridge.
//
//nolint:contextcheck // Startup uses the stored manager context derived by startReaper; it outlives RPC cancellation and manager.close cancels it.
func (m *streamBridgeManager) prewarm(ctx context.Context, req *vmmdpb.ForwardHTTPRequestInit, netnsName string, id bridgeIdentity) {
	if m == nil || req == nil || req.GetInstance() == "" || netnsName == "" {
		return
	}
	m.startReaper(ctx)
	port := req.GetPort()
	if port == 0 {
		port = netns.AppPort
	}
	protocol := streamBridgeProtocol(req)
	key := streamBridgeEntryKey(req.GetInstance(), publicTarget(ctx))
	req = &vmmdpb.ForwardHTTPRequestInit{
		Instance:    req.GetInstance(),
		Port:        port,
		AppProtocol: req.GetAppProtocol(),
	}
	m.mu.Lock()
	if m.closed || m.entries[key] != nil {
		m.mu.Unlock()
		return
	}
	entry := &streamBridgeEntry{
		key:      key,
		target:   publicTarget(ctx),
		instance: req.GetInstance(),
		netns:    netnsName,
		port:     port,
		protocol: protocol,
		identity: id,
		socket:   m.socketPath(key, id),
		ready:    make(chan struct{}),
		starting: true,
		lastUsed: m.now(),
	}
	m.entries[entry.mapKey()] = entry
	m.rememberLocked(entry, req.GetAppProtocol())
	bridgeCtx := m.reaperCtx
	m.starts.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.starts.Done()
		if err := m.startEntry(bridgeCtx, entry, req); err != nil {
			m.log.Warn("vmmd: stream bridge prewarm failed", "instance", entry.instance, "netns", entry.netns, "err", err)
		}
	}()
}

// forget removes an instance bridge after park/destroy or a failed wake. It is
// safe while prewarm is still starting: startEntry observes entry.closed and
// tears down any child it managed to create.
func (m *streamBridgeManager) forget(ctx context.Context, instance string) {
	m.closeInstance(ctx, instance, true)
}

// suspend closes an instance's bridges while its guest is frozen (ADR-1151)
// and keeps what started them, so resume can start them again at the thaw.
// A bridge whose gate vmmd froze stays: it refuses new work with
// instance_frozen until the thaw reopens it (bridge_gate.go, P1d slice 3).
func (m *streamBridgeManager) suspend(ctx context.Context, instance string) {
	m.closeInstanceExcept(ctx, instance, false, func(e *streamBridgeEntry) bool { return e.frozen })
}

// resume starts again, in the background, every bridge the instance had
// before suspend or idle reaping closed it. The first request after a thaw
// then joins a bridge that started beside the resume instead of spawning one
// on its own path.
func (m *streamBridgeManager) resume(ctx context.Context, instance string) int {
	if m == nil || instance == "" {
		return 0
	}
	m.mu.Lock()
	var starts []streamBridgeStart
	for _, start := range m.started {
		if start.instance == instance {
			starts = append(starts, start)
		}
	}
	m.mu.Unlock()
	for _, start := range starts {
		m.prewarm(withPublicTarget(ctx, start.target), &vmmdpb.ForwardHTTPRequestInit{
			Instance: start.instance, Port: start.port, AppProtocol: start.appProtocol,
		}, start.netns, start.identity)
	}
	return len(starts)
}

func (m *streamBridgeManager) closeInstance(ctx context.Context, instance string, dropStarts bool) {
	m.closeInstanceExcept(ctx, instance, dropStarts, nil)
}

// closeInstanceExcept closes instance's bridges but those keep reports. A
// teardown (dropStarts) first retires the gates of the bridges it closes,
// so their sessions end cleanly (bridge_gate.go).
func (m *streamBridgeManager) closeInstanceExcept(ctx context.Context, instance string, dropStarts bool, keep func(*streamBridgeEntry) bool) {
	if m == nil || instance == "" {
		return
	}
	m.mu.Lock()
	if dropStarts {
		delete(m.instanceGuestErrors, instance)
		for key, start := range m.started {
			if start.instance == instance {
				delete(m.started, key)
			}
		}
	}
	var stopped []*streamBridgeEntry
	for key, entry := range m.entries {
		if entry.instance != instance || keep != nil && keep(entry) {
			continue
		}
		delete(m.entries, key)
		entry.closed = true
		if !entry.starting {
			stopped = append(stopped, entry)
		}
	}
	m.mu.Unlock()
	if dropStarts {
		// Unpublish first: forwardd must not resolve a bridge being stopped.
		m.forgetRegistry(instance)
		m.retireGates(ctx, stopped)
	}
	// Starting entries own cleanup after publishing their startup result.
	for _, entry := range stopped {
		m.closeEntry(ctx, entry)
	}
}

func (m *streamBridgeManager) startEntry(ctx context.Context, entry *streamBridgeEntry, req *vmmdpb.ForwardHTTPRequestInit) error {
	err := m.startEntryProcess(ctx, entry, req)
	m.mu.Lock()
	entry.startErr = err
	entry.starting = false
	if err != nil || m.closed {
		delete(m.entries, entry.mapKey())
		entry.closed = true
	}
	shouldClose := err != nil || entry.closed
	close(entry.ready)
	m.mu.Unlock()
	if shouldClose {
		m.closeEntry(context.WithoutCancel(ctx), entry)
	}
	return err
}

func (m *streamBridgeManager) startEntryProcess(ctx context.Context, entry *streamBridgeEntry, req *vmmdpb.ForwardHTTPRequestInit) error {
	bridgePath, err := resolveStreamBridgePath()
	if err != nil {
		return fmt.Errorf("stream bridge path: %w", err)
	}
	if _, err := os.Stat(bridgePath); err != nil {
		return fmt.Errorf("stream bridge binary missing at %s: %w", bridgePath, err)
	}
	port := req.GetPort()
	if port == 0 {
		port = netns.AppPort
	}
	limit := streamBridgeSessionDeadline.String()
	spawnNetns, guestIP := streamBridgeTarget(withPublicTarget(ctx, entry.target), entry.netns)
	env := m.bridgeEnv(req, entry.target)
	if m.useUnit(entry) {
		err := m.startUnitBridge(ctx, entry, bridgePath, spawnNetns, guestIP, port, limit, env, req.GetAppProtocol())
		if err == nil || !m.fallBackFromUnit(ctx, entry, err) {
			return err
		}
	}
	if entry.identity.unprivileged() {
		if err := entry.identity.prepareSocketDir(entry.socket); err != nil {
			return fmt.Errorf("stream bridge socket: %w", err)
		}
	} else if err := os.Remove(entry.socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale stream bridge socket: %w", err)
	}
	cmd, stderr, err := m.spawn(ctx, bridgePath, spawnNetns, entry.identity, entry.socket, guestIP, port, limit, env)
	if err != nil {
		return fmt.Errorf("stream bridge start: %w", err)
	}
	entry.cmd = cmd
	entry.stderr = stderr
	entry.waitDone = make(chan struct{})
	go m.watchEntry(entry, cmd)
	if err := m.waitSocket(entry.socket, streamBridgeSocketReadyTimeout); err != nil {
		return fmt.Errorf("stream bridge socket not ready: %w", err)
	}
	select {
	case <-entry.waitDone:
		return fmt.Errorf("stream bridge exited before becoming ready: %w", entry.waitError())
	default:
	}
	return m.connectEntry(entry)
}

// bridgeEnv is the environment a persistent bridge starts with.
func (m *streamBridgeManager) bridgeEnv(req *vmmdpb.ForwardHTTPRequestInit, target *netns.PublicForwardTarget) []string {
	env := netns.PublicForwardEnv(streamBridgeStaticEnv(req), target)
	if m.headroom.Load() {
		env = append(env, bridgeGuestHeadroomEnv+"=1")
	}
	if n := m.gomaxprocs.Load(); n > 0 {
		env = append(env, "GOMAXPROCS="+strconv.FormatInt(n, 10))
	}
	if n := m.gogc.Load(); n > 0 {
		env = append(env, "GOGC="+strconv.FormatInt(n, 10))
	}
	return env
}

// connectEntry gives a started bridge its H2C transport.
func (m *streamBridgeManager) connectEntry(entry *streamBridgeEntry) error {
	transport := m.newTransport(entry.socket, entry.identity)
	if m.headroom.Load() {
		// The bridge still caps each connection at 100 streams; vmmd opens
		// another connection instead of queueing requests behind a full one.
		transport.StrictMaxConcurrentStreams = false
	}
	m.mu.Lock()
	if entry.closed {
		m.mu.Unlock()
		transport.CloseIdleConnections()
		return errors.New("stream bridge closed before becoming ready")
	}
	entry.transport = transport
	entry.client = newGuestHTTPClient(transport)
	m.mu.Unlock()
	return nil
}

// watchEntry reaps a persistent bridge even when it exits without a manager
// shutdown. Without a waiter, a terminated child can remain a zombie and
// still pass kill(0), causing the manager to reuse a dead entry and socket.
func (m *streamBridgeManager) watchEntry(entry *streamBridgeEntry, cmd *exec.Cmd) {
	err := cmd.Wait()
	entry.waitMu.Lock()
	entry.waitErr = err
	close(entry.waitDone)
	entry.waitMu.Unlock()

	m.mu.Lock()
	current := m.entries[entry.mapKey()] == entry && !entry.closed
	unexpected := current && !m.closed
	if current {
		delete(m.entries, entry.mapKey())
		entry.closed = true
	}
	transport := entry.transport
	socket := entry.socket
	m.mu.Unlock()
	if !current {
		return
	}
	if transport != nil {
		transport.CloseIdleConnections()
	}
	entry.identity.removeSocket(socket)
	if unexpected && err != nil {
		m.log.Warn("vmmd: persistent stream bridge exited", "instance", entry.instance, "err", err)
	}
}

func (e *streamBridgeEntry) waitError() error {
	e.waitMu.Lock()
	defer e.waitMu.Unlock()
	return e.waitErr
}

func (m *streamBridgeManager) release(entry *streamBridgeEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.active > 0 {
		entry.active--
	}
	entry.lastUsed = m.now()
}

// streamBridgeGuestErrorFence is how many consecutive guest-connection
// failures retire a bridge. A bridge unit lives as long as its instance and is
// never idle-reaped, so a guest connection stuck in a failed state inside it
// otherwise fails every request until the instance goes away (2026-11-16: a
// restored gRPC instance answered 502 for nine hours). A fresh bridge starts
// with fresh guest connections; one failure alone (an app restarting its
// listener) does not cost the requests the bridge carries.
const streamBridgeGuestErrorFence = 3

// streamBridgeInstanceReport is the per-instance streak, across bridge
// replacements, at which the instance itself is reported unreachable and
// replaced: a fresh bridge that fails the same way points at the guest.
const streamBridgeInstanceReport = 2 * streamBridgeGuestErrorFence

// guestTransportVerdict is what one exchange's outcome asks the caller to do.
type guestTransportVerdict struct {
	streak         int  // consecutive failures on this bridge
	fenceBridge    bool // replace the bridge after relaying the response
	reportInstance bool // report the instance unreachable so it is replaced
}

// noteGuestTransport records whether the bridge answered this exchange itself
// because its guest connection failed. The bridge streak fences the bridge;
// the instance streak, which survives bridge replacement, reports the
// instance once. Any guest answer resets both.
func (m *streamBridgeManager) noteGuestTransport(lease *streamBridgeLease, failed bool) guestTransportVerdict {
	if m == nil || lease == nil || lease.entry == nil {
		return guestTransportVerdict{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	instance := lease.entry.instance
	if !failed {
		lease.entry.guestErrors = 0
		delete(m.instanceGuestErrors, instance)
		return guestTransportVerdict{}
	}
	if m.instanceGuestErrors == nil {
		m.instanceGuestErrors = map[string]int{}
	}
	lease.entry.guestErrors++
	m.instanceGuestErrors[instance]++
	return guestTransportVerdict{
		streak:         lease.entry.guestErrors,
		fenceBridge:    lease.entry.guestErrors == streamBridgeGuestErrorFence,
		reportInstance: m.instanceGuestErrors[instance] == streamBridgeInstanceReport,
	}
}

// livenessReporter is the fcvm.Manager surface that hands an instance to
// schedd for replacement (DestroyForLivenessFailure).
type livenessReporter interface {
	ReportLivenessFailed(ctx context.Context, instanceID, reason string)
}

// reportTrafficUnreachable hands an instance that a fresh bridge still cannot
// reach to schedd, which replaces it; the next request wakes a new one. The
// reason keeps the restart out of the app's eviction budget: a broken
// platform hop must not park a customer's app.
func (s *Server) reportTrafficUnreachable(ctx context.Context, instance string) {
	r, ok := s.vmm.(livenessReporter)
	if !ok || instance == "" {
		return
	}
	s.log.Warn("vmmd: instance unreachable through fresh bridges; asking schedd to replace it",
		"instance", instance, "failures", streamBridgeInstanceReport)
	go r.ReportLivenessFailed(context.WithoutCancel(ctx), instance, fcvm.LivenessReasonTrafficUnreachable)
}

func (m *streamBridgeManager) invalidate(ctx context.Context, lease *streamBridgeLease) {
	if m == nil || lease == nil || lease.entry == nil {
		return
	}
	entry := lease.entry
	m.mu.Lock()
	if entry.closed {
		// Whoever closed it (a request that found it dead, the instance's
		// stop, shutdown) also cleaned it up. A second cleanup closed the
		// unit's pidfd twice, and the second close took whatever file had
		// reused that number: on fsn-2 the resource journal's pending record
		// ("close …/.pending-…: bad file descriptor").
		m.mu.Unlock()
		return
	}
	if current := m.entries[entry.mapKey()]; current == entry {
		delete(m.entries, entry.mapKey())
	}
	entry.closed = true
	m.mu.Unlock()
	m.closeEntry(context.WithoutCancel(ctx), entry)
}

func (m *streamBridgeManager) closeEntry(ctx context.Context, entry *streamBridgeEntry) {
	if entry == nil {
		return
	}
	m.dropReportedOpen(entry)
	// forwardd must not resolve a bridge being stopped, whoever stops it.
	m.unpublish(entry)
	m.closeControl(entry)
	if entry.transport != nil {
		entry.transport.CloseIdleConnections()
	}
	if entry.unit != nil {
		m.stopEntryUnit(ctx, entry)
	} else if entry.cmd != nil {
		var err error
		if entry.waitDone == nil {
			err = m.stop(ctx, entry.cmd, entry.stderr)
		} else {
			err = m.stopWatchedEntry(ctx, entry)
		}
		if err != nil {
			m.log.Warn("vmmd: persistent stream bridge cleanup failed", "instance", entry.instance, "err", err)
		}
	}
	entry.identity.removeSocket(entry.socket)
}

func (m *streamBridgeManager) stopWatchedEntry(ctx context.Context, entry *streamBridgeEntry) error {
	select {
	case <-entry.waitDone:
		return nil
	default:
	}
	if entry.cmd.Process != nil {
		_ = entry.cmd.Process.Signal(syscall.SIGTERM)
	}
	timer := time.NewTimer(streamBridgeShutdownTimeout)
	defer timer.Stop()
	select {
	case <-entry.waitDone:
		return nil
	case <-ctx.Done():
		if entry.cmd.Process != nil {
			_ = entry.cmd.Process.Kill()
		}
		<-entry.waitDone
		return nil
	case <-timer.C:
		if entry.cmd.Process != nil {
			_ = entry.cmd.Process.Kill()
		}
		<-entry.waitDone
		return nil
	}
}

func (m *streamBridgeManager) startReaper(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.reaperOnce.Do(func() {
		reaperCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		m.reaperCtx, m.cancel = reaperCtx, cancel
		go m.reapLoop(reaperCtx)
	})
}

func (m *streamBridgeManager) reapLoop(ctx context.Context) {
	ticker := time.NewTicker(m.reapInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.reapIdle(ctx)
		case <-ctx.Done():
			return
		}
	}
}

func (m *streamBridgeManager) reapIdle(ctx context.Context) {
	now := m.now()
	var expired []*streamBridgeEntry
	m.mu.Lock()
	for instance, entry := range m.entries {
		// A unit bridge lives as long as its instance (bridge_unit.go),
		// unless it was adopted with a deadline that has passed.
		idle := entry.unit == nil && now.Sub(entry.lastUsed) >= m.idleTimeout
		if entry.starting || entry.active != 0 || !idle && !entry.expired(now) {
			continue
		}
		delete(m.entries, instance)
		entry.closed = true
		expired = append(expired, entry)
	}
	m.mu.Unlock()
	for _, entry := range expired {
		m.closeEntry(ctx, entry)
	}
}

func (m *streamBridgeManager) close(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	if m.cancel != nil {
		m.cancel()
	}
	m.mu.Unlock()
	// A start publishes cmd/transport fields outside the manager lock. Wait
	// for it before reading those fields so shutdown cannot race a first-use
	// startup or miss a child that was spawned during shutdown.
	m.starts.Wait()

	m.mu.Lock()
	entries := make([]*streamBridgeEntry, 0, len(m.entries))
	for instance, entry := range m.entries {
		delete(m.entries, instance)
		entry.closed = true
		entries = append(entries, entry)
	}
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, entry := range entries {
		entry := entry
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A successor adopts one bridge per instance, never a draining one.
			if m.keepUnits && entry.unit != nil && !entry.draining {
				m.releaseForHandoff(entry)
				return
			}
			m.closeEntry(ctx, entry)
		}()
	}
	wg.Wait()
	m.unitMu.Lock()
	if m.units != nil {
		_ = m.units.Close()
		m.units = nil
	}
	m.unitMu.Unlock()
	return nil
}

func streamBridgeProcessAlive(cmd *exec.Cmd) bool {
	if cmd == nil || cmd.Process == nil {
		return false
	}
	return cmd.Process.Signal(syscall.Signal(0)) == nil
}

// prewarmStreamBridge starts an instance's persistent bridge while it is
// still waking. The instance is not live yet, so its bridge identity comes
// from the lease's jail uid in the network-ready event. A failure only skips
// the prewarm: the first request starts the bridge instead.
func (s *Server) prewarmStreamBridge(ctx context.Context, req *vmmdpb.ForwardHTTPRequestInit, ready fcvm.WakeNetworkReady) {
	// A public-target bridge keeps the root identity (forwardBridgeIdentity).
	var id bridgeIdentity
	var err error
	if publicTarget(ctx) == nil {
		id, err = bridgeIdentityForJailUID(ready.JailUID)
	}
	if err != nil {
		s.log.Warn("vmmd: stream bridge prewarm skipped", "instance", ready.Instance, "err", err)
		return
	}
	s.streamBridges.prewarm(ctx, req, ready.Netns, id)
}
