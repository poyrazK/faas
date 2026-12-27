package sched

// Egress circuit breaking (ADR-201 §3).
//
// This is the half of the feature that decides; pkg/netns owns the half that
// enforces. The decision input is the ADR-098 probe: meterd already opens a
// TCP connection to every captured upstream every 30 s and classifies the
// result, so the health signal needs no new data plane, no L7 egress proxy,
// and no TLS interception into tenant traffic.
//
// What an open circuit buys the customer: without it, an app whose database
// is blackholed pays a full TCP connect timeout on every request. That burns
// the kind=budget deadline, then holds the wake slot for the duration, so one
// dependency outage becomes a per-app capacity outage. With the circuit open
// the connect fails immediately with ECONNREFUSED and the app's own error
// handling runs in microseconds.
//
// The half-open trial is deliberately driven by the PROBE, never by tenant
// traffic: the customer's request should not be the canary for their own
// dependency's recovery.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/circuit"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/wire"
)

// EgressUpstream identifies one breakable dependency of one app.
//
// Hash is the §11-safe identifier (data_upstreams.host_redacted_hash) used in
// every metric label, log line and API response. Host is the plaintext value
// needed to resolve an address for the nftables element; it is carried here
// because the breaker runs inside schedd against the row it already holds,
// and it MUST NOT reach a label, a log, or the wire.
type EgressUpstream struct {
	AppID            string
	Hash             string
	Host             string
	Port             int
	FailureThreshold *float64
	MinSamples       *int
	OpenSeconds      *int
}

// key is the breaker-group key. Built from the hash, never the host, so a
// panic dump or a breaker-state export cannot leak a customer's database
// hostname.
func (u EgressUpstream) key() string {
	return u.AppID + "\x00" + u.Hash + "\x00" + fmt.Sprint(u.Port)
}

// EgressCircuitApplier makes an app's open-circuit set exactly `targets` in
// the netns of every live instance. The production implementation is
// RoutedEgressCircuitApplier, which fans out through vmmd — the only
// component that touches a network namespace.
//
// Whole-set, not open/close deltas, because `nft delete element` errors when
// the element is absent: after a vmmd restart the netns is re-rendered with
// an empty set while the breaker still believes circuits are open, so a
// delete-based close would fail forever against a set that was already in the
// desired state. Pushing the full set converges from any prior state.
type EgressCircuitApplier interface {
	ApplyEgressCircuits(ctx context.Context, appID string, targets []netns.EgressCircuitTarget) error
}

// EgressResolver maps an upstream host to the address the guest would reach.
// Injected so the breaker is testable without DNS, and so a future
// per-node resolver can be swapped in.
type EgressResolver func(ctx context.Context, host string) ([]string, error)

type egressCircuitGroup struct {
	config circuit.Config
	group  *circuit.Group
}

// egressProbeInterval is how often meterd probes an upstream (ADR-098).
const egressProbeInterval = 30 * time.Second

func egressUpstreamConfig(up EgressUpstream) circuit.Config {
	cfg := circuit.EgressConfig()
	if up.FailureThreshold != nil {
		cfg.FailureThreshold = *up.FailureThreshold
	}
	if up.MinSamples != nil {
		cfg.MinRequests = *up.MinSamples
	}
	// The default window holds four probes. An upstream asking for more needs
	// a window that can hold them, or its circuit could never open. The extra
	// quarter tolerates a missed probe and the coarseness of the window's ten
	// buckets.
	cfg.Window = max(cfg.Window, time.Duration(cfg.MinRequests)*egressProbeInterval*5/4)
	if up.OpenSeconds != nil {
		cfg.OpenDuration = time.Duration(*up.OpenSeconds) * time.Second
	}
	if cfg.MaxOpenDuration < cfg.OpenDuration {
		cfg.MaxOpenDuration = cfg.OpenDuration
	}
	return cfg
}

// mergeEgressPolicy joins the policies of two rows naming the same host and
// port of one app, as the same database in two scopes does. The app has one
// circuit for both, so it takes the values slowest to open and quickest to
// retry.
func mergeEgressPolicy(a, b EgressUpstream) EgressUpstream {
	ca, cb := egressUpstreamConfig(a), egressUpstreamConfig(b)
	if ca == cb {
		return a
	}
	threshold := max(ca.FailureThreshold, cb.FailureThreshold)
	samples := max(ca.MinRequests, cb.MinRequests)
	seconds := int(min(ca.OpenDuration, cb.OpenDuration) / time.Second)
	a.FailureThreshold, a.MinSamples, a.OpenSeconds = &threshold, &samples, &seconds
	return a
}

func (b *EgressCircuitBreaker) groupFor(up EgressUpstream) *circuit.Group {
	cfg := egressUpstreamConfig(up)
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.groups[up.key()]
	if ok && entry.config == cfg {
		return entry.group
	}
	g := circuit.NewGroup(cfg, b.now).WithTransitionObserver(func(_ string, from, to circuit.State) {
		if b.onChange != nil {
			b.onChange(up.AppID, up.Hash, from, to)
		}
	})
	b.groups[up.key()] = egressCircuitGroup{config: cfg, group: g}
	return g
}

func (b *EgressCircuitBreaker) observeProbe(up EgressUpstream, ok bool, sampled time.Time) {
	b.groupFor(up).ObserveAt(up.key(), ok, sampled)
}

func (b *EgressCircuitBreaker) resolveTargets(ctx context.Context, up EgressUpstream) ([]netns.EgressCircuitTarget, error) {
	addrs, err := b.resolve(ctx, up.Host)
	if err != nil || len(addrs) == 0 {
		return nil, fmt.Errorf("egress circuit address resolution failed")
	}
	if len(addrs) > api.EgressCircuitMaxResolvedAddresses {
		return nil, fmt.Errorf("egress circuit address limit exceeded")
	}
	targets := make([]netns.EgressCircuitTarget, 0, len(addrs))
	for _, addr := range addrs {
		t, err := netns.ParseEgressCircuitTarget(addr, up.Port)
		if err != nil {
			return nil, fmt.Errorf("egress circuit address is invalid")
		}
		targets = append(targets, t)
	}
	return netns.CanonicalEgressCircuitTargets(targets)
}

// egressResolveTimeout bounds one upstream's address lookup, so a name server
// that never answers cannot hold up the other upstreams or apps of a pass.
const egressResolveTimeout = 2 * time.Second

// egressResolveConcurrency bounds the lookups in flight for one app.
const egressResolveConcurrency = 8

type egressResolution struct {
	state   circuit.State
	targets []netns.EgressCircuitTarget
	err     error
}

// resolveApp looks up every upstream of an app. It looks up none when no
// circuit is open, the ordinary case.
func (b *EgressCircuitBreaker) resolveApp(ctx context.Context, upstreams []EgressUpstream) []egressResolution {
	out := make([]egressResolution, len(upstreams))
	open := false
	for i, up := range upstreams {
		out[i].state = b.State(up)
		open = open || out[i].state != circuit.StateClosed
	}
	if !open {
		return out
	}
	var g errgroup.Group
	g.SetLimit(egressResolveConcurrency)
	for i, up := range upstreams {
		g.Go(func() error {
			lookup, cancel := context.WithTimeout(ctx, egressResolveTimeout)
			defer cancel()
			out[i].targets, out[i].err = b.resolveTargets(lookup, up)
			return nil
		})
	}
	_ = g.Wait()
	return out
}

// RefreshApp applies one complete desired set after folding all probe samples.
// It also repushes unchanged policy, refreshes DNS and removes retired/stale
// upstreams. Failures retain the last acknowledged view and retry next tick.
//
// An open upstream that does not resolve keeps its last known addresses and
// does not hold up the others: a dependency that recovered is released even
// while another one's name is gone. When nothing resolves the resolver itself
// is down, and the durable policy stays as it is. An address a healthy
// upstream of the app also uses is never rejected.
func (b *EgressCircuitBreaker) RefreshApp(ctx context.Context, appID string, upstreams []EgressUpstream) (returnErr error) {
	defer func() {
		if b.onReconcile != nil {
			b.onReconcile(appID, returnErr == nil)
		}
	}()
	if b.applier == nil || b.resolve == nil {
		return nil
	}
	b.mu.Lock()
	prior := b.open[appID]
	b.mu.Unlock()
	resolved := b.resolveApp(ctx, upstreams)
	healthy := make(map[netns.EgressCircuitTarget]bool)
	var failures []error
	anyResolved := false
	for _, r := range resolved {
		anyResolved = anyResolved || len(r.targets) > 0
		if r.state != circuit.StateClosed {
			if r.err != nil {
				failures = append(failures, r.err)
			}
			continue
		}
		for _, t := range r.targets {
			healthy[t] = true
		}
	}
	if len(failures) > 0 && !anyResolved {
		return errors.Join(failures...)
	}
	next := make(map[string][]netns.EgressCircuitTarget)
	for i, up := range upstreams {
		r := resolved[i]
		if r.state == circuit.StateClosed {
			continue
		}
		if r.err != nil {
			r.targets = prior[up.key()]
		}
		var targets []netns.EgressCircuitTarget
		for _, t := range r.targets {
			if !healthy[t] {
				targets = append(targets, t)
			}
		}
		if len(targets) > 0 {
			next[up.key()] = targets
		}
	}
	b.mu.Lock()
	b.open[appID] = next
	targets := b.appTargetsLocked(appID)
	b.mu.Unlock()
	if err := b.applier.ApplyEgressCircuits(ctx, appID, targets); err != nil {
		b.mu.Lock()
		b.open[appID] = prior
		b.mu.Unlock()
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

// EgressCircuitBreaker drives circuit state for declared upstreams from probe
// outcomes and applies the result to the data plane.
type EgressCircuitBreaker struct {
	groups      map[string]egressCircuitGroup
	now         func() time.Time
	applier     EgressCircuitApplier
	resolve     EgressResolver
	log         *slog.Logger
	onChange    func(appID, hash string, from, to circuit.State)
	onForget    func(appID, hash string)
	onReconcile func(appID string, success bool)

	mu sync.Mutex
	// open tracks the installed target per breaker key, grouped by app.
	// Grouped because the applier takes an app's WHOLE set: a transition on
	// one upstream has to re-push the union of that app's open circuits.
	// DNS answers are refreshed by the reconciliation loop without counting
	// another probe outcome.
	open map[string]map[string][]netns.EgressCircuitTarget
}

// NewEgressCircuitBreaker builds a breaker over circuit.EgressConfig. A nil
// logger uses slog.Default; a nil resolver disables enforcement (state is
// still tracked, which is the report-only posture an operator can run first).
func NewEgressCircuitBreaker(applier EgressCircuitApplier, resolve EgressResolver, log *slog.Logger) *EgressCircuitBreaker {
	if log == nil {
		log = slog.Default()
	}
	b := &EgressCircuitBreaker{
		applier: applier,
		resolve: resolve,
		log:     log,
		open:    make(map[string]map[string][]netns.EgressCircuitTarget),
	}
	b.groups = make(map[string]egressCircuitGroup)
	b.now = time.Now
	return b
}

// WithMetrics publishes circuit state to the shared OpsMetrics registry
// (ADR-201 §3).
//
// The gauge carries the REDACTED upstream hash, never the plaintext host —
// a customer's database hostname in a Prometheus label is exactly the §11
// leak the hash exists to prevent. Registering here rather than at each
// transition site means the metric cannot drift from the state machine.
func (b *EgressCircuitBreaker) WithMetrics(ops *wire.OpsMetrics) *EgressCircuitBreaker {
	if ops == nil {
		return b
	}
	prior := b.onChange
	b.onForget = ops.ClearEgressCircuitState
	b.onReconcile = ops.SetEgressCircuitReconcile
	b.onChange = func(appID, hash string, from, to circuit.State) {
		ops.SetEgressCircuitState(appID, hash, egressCircuitStateValue(to))
		if prior != nil {
			prior(appID, hash, from, to)
		}
	}
	return b
}

// egressCircuitStateValue maps the state to the gauge encoding documented on
// the metric: 0=closed, 1=half_open, 2=open. Ordered by severity so a
// dashboard can alert on `> 0` for "not healthy" and `== 2` for "actively
// rejecting".
func egressCircuitStateValue(s circuit.State) float64 {
	switch s {
	case circuit.StateOpen:
		return 2
	case circuit.StateHalfOpen:
		return 1
	default:
		return 0
	}
}

// WithChangeObserver registers a transition callback for the metric surface.
func (b *EgressCircuitBreaker) WithChangeObserver(fn func(appID, hash string, from, to circuit.State)) *EgressCircuitBreaker {
	b.onChange = fn
	return b
}

// WithClock rebuilds the breaker group on a caller-supplied clock. Tests use
// it to advance through the 30 s open interval without sleeping; production
// leaves it unset. Must be called before the first Observe — it discards any
// state the group already holds.
func (b *EgressCircuitBreaker) WithClock(now func() time.Time) *EgressCircuitBreaker {
	b.groups = make(map[string]egressCircuitGroup)
	b.now = now
	return b
}

// Observe reports one probe outcome for an upstream and reconciles the data
// plane if the state changed.
//
// ok maps directly from data_upstream_probes.ok: whether a TCP connection
// opened, which is the one thing an open circuit rejects.
func (b *EgressCircuitBreaker) Observe(ctx context.Context, up EgressUpstream, ok bool) error {
	b.observeProbe(up, ok, b.now())
	return b.reconcile(ctx, up, b.State(up))
}

// State reports the current circuit state for an upstream. Used by the API
// surface so a customer can see why their dependency calls are failing fast.
func (b *EgressCircuitBreaker) State(up EgressUpstream) circuit.State {
	return b.groupFor(up).State(up.key())
}

// reconcile brings the data plane in line with the breaker state.
//
// The rule is installed in open AND half_open, and removed only on close.
// That asymmetry is deliberate and is the point of driving this from the
// probe: meterd dials the upstream from the HOST, while the reject rule lives
// in the guest's netns, so the probe is entirely unaffected by it. The trial
// therefore costs the tenant nothing, and there is no reason to expose tenant
// traffic to the hang while the circuit is being re-tested. Removing the rule
// at half_open — the obvious reading of a textbook breaker, where the trial
// IS a real request — would reopen exactly the hang this feature removes, for
// every request that arrives during the trial window.
func (b *EgressCircuitBreaker) reconcile(ctx context.Context, up EgressUpstream, state circuit.State) error {
	if b.applier == nil || b.resolve == nil {
		return nil // report-only
	}
	key := up.key()

	b.mu.Lock()
	_, installed := b.open[up.AppID][key]
	b.mu.Unlock()

	switch state {
	case circuit.StateOpen, circuit.StateHalfOpen:
		if installed {
			return nil
		}
		return b.openCircuit(ctx, up, key)
	case circuit.StateClosed:
		if !installed {
			return nil
		}
		return b.closeCircuit(ctx, up, key)
	}
	return nil
}

// appTargetsLocked returns the union of an app's open circuits. Caller holds
// b.mu.
func (b *EgressCircuitBreaker) appTargetsLocked(appID string) []netns.EgressCircuitTarget {
	byKey := b.open[appID]
	out := make([]netns.EgressCircuitTarget, 0, len(byKey))
	for _, t := range byKey {
		out = append(out, t...)
	}
	sortEgressTargets(out)
	return out
}

func (b *EgressCircuitBreaker) openCircuit(ctx context.Context, up EgressUpstream, key string) error {
	targetsForUpstream, err := b.resolveTargets(ctx, up)
	if err != nil {
		// Preserve previous enforcement and retry resolution on the next tick.
		// DNS errors can contain the plaintext hostname; do not log the cause.
		b.log.Warn("sched: egress circuit address resolution failed", "app", up.AppID, "upstream", up.Hash)
		return nil //nolint:nilerr // Legacy Observe logs DNS failure; RefreshApp reports it. TestEgressBreakerDoesNotEnforceWhenResolveFails pins this contract.
	}

	// Record first, then push the union. On a push failure the entry is
	// rolled back so the breaker's view cannot drift ahead of the data plane
	// and silently believe a dependency is being blocked when it is not.
	b.mu.Lock()
	if b.open[up.AppID] == nil {
		b.open[up.AppID] = make(map[string][]netns.EgressCircuitTarget)
	}
	b.open[up.AppID][key] = targetsForUpstream
	targets := b.appTargetsLocked(up.AppID)
	b.mu.Unlock()

	if err := b.applier.ApplyEgressCircuits(ctx, up.AppID, targets); err != nil {
		b.mu.Lock()
		delete(b.open[up.AppID], key)
		if len(b.open[up.AppID]) == 0 {
			delete(b.open, up.AppID)
		}
		b.mu.Unlock()
		return fmt.Errorf("sched: egress circuit open %s: %w", up.Hash, err)
	}
	b.log.Warn("sched: egress circuit opened; connections will fail fast",
		"app", up.AppID, "upstream", up.Hash, "port", up.Port)
	return nil
}

func (b *EgressCircuitBreaker) closeCircuit(ctx context.Context, up EgressUpstream, key string) error {
	b.mu.Lock()
	prior, had := b.open[up.AppID][key]
	delete(b.open[up.AppID], key)
	if len(b.open[up.AppID]) == 0 {
		delete(b.open, up.AppID)
	}
	targets := b.appTargetsLocked(up.AppID)
	b.mu.Unlock()

	if err := b.applier.ApplyEgressCircuits(ctx, up.AppID, targets); err != nil {
		// Restore so the next probe retries the close. Leaving it removed
		// would mean the breaker believes the dependency is reachable while
		// the reject rule is still installed — the worst of both states.
		if had {
			b.mu.Lock()
			if b.open[up.AppID] == nil {
				b.open[up.AppID] = make(map[string][]netns.EgressCircuitTarget)
			}
			b.open[up.AppID][key] = prior
			b.mu.Unlock()
		}
		return fmt.Errorf("sched: egress circuit close %s: %w", up.Hash, err)
	}
	b.log.Info("sched: egress circuit closed",
		"app", up.AppID, "upstream", up.Hash, "port", up.Port)
	return nil
}

// Forget drops all state for an upstream. Called when the data_upstreams row
// is deleted so the breaker map cannot outlive its subject.
func (b *EgressCircuitBreaker) Forget(ctx context.Context, up EgressUpstream) error {
	if err := b.closeCircuit(ctx, up, up.key()); err != nil {
		return err
	}
	b.forgetProbeState(up)
	return nil
}

func (b *EgressCircuitBreaker) forgetProbeState(up EgressUpstream) {
	b.mu.Lock()
	delete(b.groups, up.key())
	b.mu.Unlock()
	if b.onForget != nil {
		b.onForget(up.AppID, up.Hash)
	}
}

// OpenCircuits returns the currently enforced circuits, sorted for stable
// output. Used by the operator surface and by the leak assertion that a
// parked app leaves no rules behind.
func (b *EgressCircuitBreaker) OpenCircuits() []netns.EgressCircuitTarget {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []netns.EgressCircuitTarget
	for _, byKey := range b.open {
		for _, t := range byKey {
			out = append(out, t...)
		}
	}
	sortEgressTargets(out)
	return out
}

// sortEgressTargets gives the pushed set a stable order, so an unchanged set
// renders byte-identical argv and an operator diffing two pushes sees only
// real changes.
func sortEgressTargets(in []netns.EgressCircuitTarget) {
	sort.Slice(in, func(i, j int) bool {
		if in[i].Addr != in[j].Addr {
			return in[i].Addr.String() < in[j].Addr.String()
		}
		return in[i].Port < in[j].Port
	})
}
