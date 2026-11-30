package gateway

// Opt-in service wake-ahead along measured edges (ADR-977, amending ADR-196).
//
// ADR-196 holds a cold internal call while its parked target restores, so a
// fully cold chain public-api → auth → billing pays its restores one after
// another. Wake-ahead starts a target's restore when its caller starts waking,
// but only for edges this gateway has measured: after a cold wake of a caller,
// a service call from it inside the follow window is a hit for that edge, and
// a hit only counts as a benefit when the target was parked (or warm only
// because a wake-ahead already restored it). Until a caller has enough wakes
// to judge, its declared dependencies stand in for the evidence (ADR-1137).
//
// The learner is node-local and in memory. A wake-ahead is an ordinary wake
// through the same WakeGate and scheduler admission as a request; it only
// differs by trigger, and it starts only below the fleet residency guard so a
// prediction never competes for the last of the RAM ceiling.

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Wake-ahead outcomes recorded in gateway_service_wake_ahead_total.
const (
	WakeAheadStarted          = "started"
	WakeAheadUsed             = "used"
	WakeAheadUnused           = "unused"
	WakeAheadSkippedResidency = "skipped_residency"
	WakeAheadFailed           = "failed"
)

// WakeAheadSink receives the learner's evidence (ADR-977, ADR-1152). *Metrics
// implements it; the series it publishes are what apid shows customers.
// Edge shares are published only for a caller's top ServiceWakeAheadMaxTargets
// edges once it has ServiceWakeAheadMinWakes wakes, so the series stay bounded.
type WakeAheadSink interface {
	WakeAheadOutcome(caller, target, outcome string)
	WakeAheadEdge(caller, target string, callShare, coldShare float64)
	WakeAheadEdgeGone(caller, target string)
	WakeAheadCallerWakes(caller string, wakes float64)
	WakeAheadCallerGone(caller string)
}

type noopWakeAheadSink struct{}

func (noopWakeAheadSink) WakeAheadOutcome(string, string, string)        {}
func (noopWakeAheadSink) WakeAheadEdge(string, string, float64, float64) {}
func (noopWakeAheadSink) WakeAheadEdgeGone(string, string)               {}
func (noopWakeAheadSink) WakeAheadCallerWakes(string, float64)           {}
func (noopWakeAheadSink) WakeAheadCallerGone(string)                     {}

// WakeAheadLearner measures caller → target service edges around caller wakes.
type WakeAheadLearner struct {
	mu          sync.Mutex
	now         func() time.Time
	sink        WakeAheadSink
	callers     map[string]*wakeAheadCaller
	speculative map[string]*wakeAheadSpeculation
	// changed is set whenever the learned statistics move, so the snapshot
	// writer (ADR-1132) skips unchanged intervals.
	changed bool
}

type wakeAheadCaller struct {
	windowStart time.Time
	open        bool
	called      map[string]bool // target → the call found it parked or pre-woken
	wakes       float64
	edges       map[string]*wakeAheadEdge
	published   map[string]bool // targets whose shares the sink currently holds
	wakesShown  bool
	// declaredMisses counts, per declared target, consecutive speculative
	// wakes that went unused or failed. While the caller is below
	// ServiceWakeAheadMinWakes the declared list is the prediction; without
	// this a caller that never reaches the minimum (TCP pools, restarts,
	// several gateways) woke every declared target on every cold wake
	// forever, each billed to its idle timeout (account usage audit
	// 2026-11-21).
	declaredMisses map[string]int
}

type wakeAheadEdge struct{ calls, cold float64 }

type wakeAheadSpeculation struct {
	caller string
	at     time.Time
	used   bool
}

// NewWakeAheadLearner returns an empty learner. sink receives its evidence
// and wake-ahead verdicts; it may be nil.
func NewWakeAheadLearner(now func() time.Time, sink WakeAheadSink) *WakeAheadLearner {
	if now == nil {
		now = time.Now
	}
	if sink == nil {
		sink = noopWakeAheadSink{}
	}
	return &WakeAheadLearner{now: now, sink: sink, callers: map[string]*wakeAheadCaller{}, speculative: map[string]*wakeAheadSpeculation{}}
}

// ObserveWake records that app is starting a wake. It reports false when the
// wake falls inside the app's open follow window: a burst of requests into one
// cold app is one wake.
func (l *WakeAheadLearner) ObserveWake(app string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweepLocked(now)
	c := l.callers[app]
	if c == nil {
		l.evictLocked()
		c = &wakeAheadCaller{called: map[string]bool{}, edges: map[string]*wakeAheadEdge{}, published: map[string]bool{}}
		l.callers[app] = c
	}
	if c.open && now.Sub(c.windowStart) <= api.ServiceWakeAheadFollowWindow {
		return false
	}
	if c.finishLocked() {
		l.publishLocked(app, c)
		l.changed = true
	}
	c.open, c.windowStart = true, now
	return true
}

// ObserveCall records one service call that reached the target's guest.
// woken is true when the call itself had to restore the target.
func (l *WakeAheadLearner) ObserveCall(caller, target string, woken bool) {
	if caller == "" || target == "" || caller == target {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	benefit := woken
	// Any observed call proves the caller uses the target.
	if c := l.callers[caller]; c != nil {
		delete(c.declaredMisses, target)
	}
	if s := l.speculative[target]; s != nil && !woken && now.Sub(s.at) <= api.ServiceWakeAheadFollowWindow {
		benefit = true
		if sc := l.callers[s.caller]; sc != nil {
			delete(sc.declaredMisses, target)
		}
		if !s.used {
			s.used = true
			l.sink.WakeAheadOutcome(s.caller, target, WakeAheadUsed)
		}
	}
	c := l.callers[caller]
	if c == nil || !c.open || now.Sub(c.windowStart) > api.ServiceWakeAheadFollowWindow {
		return
	}
	if _, seen := c.called[target]; !seen && len(c.called) >= api.ServiceWakeAheadMaxEdgesPerApp {
		return
	}
	c.called[target] = c.called[target] || benefit
}

// Predict returns the targets to wake ahead of app, best first.
func (l *WakeAheadLearner) Predict(app string) []string {
	return l.PredictWithDeclared(app, nil)
}

// PredictWithDeclared is Predict with the caller's declared dependencies
// (ADR-1137) standing in for evidence the learner does not have yet. Until
// app has ServiceWakeAheadMinWakes wakes, its declared targets are the
// prediction, in declaration order; from then on the measured rule alone
// decides, so a declared dependency app rarely calls after waking stops being
// woken.
func (l *WakeAheadLearner) PredictWithDeclared(app string, declared []string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.callers[app]
	if c != nil && c.open && l.now().Sub(c.windowStart) > api.ServiceWakeAheadFollowWindow && c.finishLocked() {
		l.publishLocked(app, c)
		l.changed = true
	}
	if c == nil || c.wakes < api.ServiceWakeAheadMinWakes {
		var targets []string
		for _, target := range declared {
			if target == "" || target == app || slices.Contains(targets, target) {
				continue
			}
			if c != nil && c.declaredMisses[target] >= api.ServiceWakeAheadDeclaredMaxMisses {
				continue
			}
			if targets = append(targets, target); len(targets) == api.ServiceWakeAheadMaxTargets {
				break
			}
		}
		return targets
	}
	var targets []string
	for target, e := range c.edges {
		if e.calls/c.wakes >= api.ServiceWakeAheadMinCallShare && e.calls > 0 && e.cold/e.calls >= api.ServiceWakeAheadMinColdShare {
			targets = append(targets, target)
		}
	}
	slices.SortFunc(targets, func(a, b string) int {
		if c.edges[a].calls != c.edges[b].calls {
			if c.edges[a].calls > c.edges[b].calls {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	if len(targets) > api.ServiceWakeAheadMaxTargets {
		targets = targets[:api.ServiceWakeAheadMaxTargets]
	}
	return targets
}

// ClaimSpeculation reserves one wake-ahead of target on behalf of caller. It
// fails while an earlier wake-ahead of the same target is still fresh.
func (l *WakeAheadLearner) ClaimSpeculation(caller, target string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweepLocked(now)
	if _, fresh := l.speculative[target]; fresh {
		return false
	}
	l.speculative[target] = &wakeAheadSpeculation{caller: caller, at: now}
	return true
}

// ReleaseSpeculation drops a claim whose wake did not happen.
func (l *WakeAheadLearner) ReleaseSpeculation(target string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// A released speculation is a failed wake-ahead: count it against the
	// declared target like an unused one.
	if s := l.speculative[target]; s != nil && !s.used {
		l.noteDeclaredMissLocked(s.caller, target)
	}
	delete(l.speculative, target)
}

// finishLocked folds an expired follow window into the edge statistics and
// reports whether it did.
func (c *wakeAheadCaller) finishLocked() bool {
	if !c.open {
		return false
	}
	c.open = false
	c.wakes++
	for target, benefit := range c.called {
		e := c.edges[target]
		if e == nil {
			if len(c.edges) >= api.ServiceWakeAheadMaxEdgesPerApp {
				c.dropWeakestEdge()
			}
			e = &wakeAheadEdge{}
			c.edges[target] = e
		}
		e.calls++
		if benefit {
			e.cold++
		}
	}
	clear(c.called)
	if c.wakes >= api.ServiceWakeAheadDecayWakes {
		c.wakes /= 2
		for _, e := range c.edges {
			e.calls /= 2
			e.cold /= 2
		}
	}
	return true
}

// publishLocked hands the sink the caller's wake count and its top edges
// once it has enough wakes, and withdraws edges that left the top.
func (l *WakeAheadLearner) publishLocked(app string, c *wakeAheadCaller) {
	if c.wakes < api.ServiceWakeAheadMinWakes {
		return
	}
	l.sink.WakeAheadCallerWakes(app, c.wakes)
	c.wakesShown = true
	top := make([]string, 0, len(c.edges))
	for target := range c.edges {
		top = append(top, target)
	}
	slices.SortFunc(top, func(a, b string) int {
		if c.edges[a].calls != c.edges[b].calls {
			if c.edges[a].calls > c.edges[b].calls {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	if len(top) > api.ServiceWakeAheadMaxTargets {
		top = top[:api.ServiceWakeAheadMaxTargets]
	}
	keep := map[string]bool{}
	for _, target := range top {
		e := c.edges[target]
		cold := 0.0
		if e.calls > 0 {
			cold = e.cold / e.calls
		}
		l.sink.WakeAheadEdge(app, target, e.calls/c.wakes, cold)
		keep[target] = true
	}
	for target := range c.published {
		if !keep[target] {
			l.sink.WakeAheadEdgeGone(app, target)
		}
	}
	c.published = keep
}

func (c *wakeAheadCaller) dropWeakestEdge() {
	weakest := ""
	for target, e := range c.edges {
		if weakest == "" || e.calls < c.edges[weakest].calls || e.calls == c.edges[weakest].calls && target > weakest {
			weakest = target
		}
	}
	delete(c.edges, weakest)
}

// sweepLocked retires stale wake-ahead claims, counting unused predictions.
func (l *WakeAheadLearner) sweepLocked(now time.Time) {
	for target, s := range l.speculative {
		if now.Sub(s.at) > api.ServiceWakeAheadFollowWindow {
			if !s.used {
				l.sink.WakeAheadOutcome(s.caller, target, WakeAheadUnused)
				l.noteDeclaredMissLocked(s.caller, target)
			}
			delete(l.speculative, target)
		}
	}
}

// noteDeclaredMissLocked counts one speculative wake of target that caller
// did not use.
func (l *WakeAheadLearner) noteDeclaredMissLocked(caller, target string) {
	c := l.callers[caller]
	if c == nil {
		return
	}
	if c.declaredMisses == nil {
		c.declaredMisses = map[string]int{}
	}
	c.declaredMisses[target]++
}

// evictLocked keeps the caller table bounded by dropping the caller whose
// last wake is oldest.
func (l *WakeAheadLearner) evictLocked() {
	if len(l.callers) < api.ServiceWakeAheadMaxApps {
		return
	}
	oldest := ""
	for app, c := range l.callers {
		if oldest == "" || c.windowStart.Before(l.callers[oldest].windowStart) {
			oldest = app
		}
	}
	for target := range l.callers[oldest].published {
		l.sink.WakeAheadEdgeGone(oldest, target)
	}
	if l.callers[oldest].wakesShown {
		l.sink.WakeAheadCallerGone(oldest)
	}
	delete(l.callers, oldest)
}

// WakeAheadConfig wires wake-ahead into a Handler. Every function must be set.
type WakeAheadConfig struct {
	Learner *WakeAheadLearner
	// Enabled reports whether the caller app opted in.
	Enabled func(ctx context.Context, appID string) (bool, error)
	// Residency reports fleet resident and ceiling RAM in MB.
	Residency func(ctx context.Context) (residentMB, ceilingMB int64, err error)
	// Wake restores one target; production ends in EnsureWakeAheadCapacity.
	Wake func(ctx context.Context, appID string) error
	// Declared lists the caller's declared dependencies as target app IDs
	// (ADR-1137), resolved and authorized as the caller's own calls would be.
	// It may be nil: wake-ahead then follows measured edges only.
	Declared func(ctx context.Context, appID string) ([]string, error)
}

type wakeAheadRunner struct {
	cfg       WakeAheadConfig
	now       func() time.Time
	mu        sync.Mutex
	enabled   map[string]wakeAheadCached
	declared  map[string]wakeAheadDeclared
	residency wakeAheadCached
}

type wakeAheadCached struct {
	ok      bool
	expires time.Time
}

type wakeAheadDeclared struct {
	targets []string
	expires time.Time
}

type wakeAheadDepthKey struct{}

// SetWakeAhead enables ADR-977 wake-ahead. Without it the handler only wakes
// what is called, exactly as ADR-196 specifies.
func (h *Handler) SetWakeAhead(cfg WakeAheadConfig) {
	if cfg.Learner == nil || cfg.Enabled == nil || cfg.Residency == nil || cfg.Wake == nil {
		h.wakeAhead = nil
		return
	}
	h.wakeAhead = &wakeAheadRunner{cfg: cfg, now: time.Now, enabled: map[string]wakeAheadCached{}, declared: map[string]wakeAheadDeclared{}}
}

// ObserveServiceCall feeds the learner with a forwarded service call.
func (h *Handler) ObserveServiceCall(callerAppID, targetAppID string, woken bool) {
	if h.wakeAhead != nil {
		h.wakeAhead.cfg.Learner.ObserveCall(callerAppID, targetAppID, woken)
	}
}

// EnsureWakeAheadCapacity restores a predicted target through the ordinary
// wake machinery with the wake-ahead trigger. A target that is already
// running is left alone.
func (h *Handler) EnsureWakeAheadCapacity(ctx context.Context, app App) error {
	return h.ensureServiceCapacity(ctx, app, triggerServiceWakeAhead)
}

// noteColdWake records the start of appID's wake and, below the depth limit,
// starts wake-ahead of its measured targets in the background. It never
// delays the wake it observes.
func (h *Handler) noteColdWake(ctx context.Context, appID string) {
	r := h.wakeAhead
	if r == nil || appID == "" || h.backend.HealthyCount(appID) > 0 {
		return
	}
	if !r.cfg.Learner.ObserveWake(appID) {
		return
	}
	depth, _ := ctx.Value(wakeAheadDepthKey{}).(int)
	if depth >= api.ServiceWakeAheadMaxDepth {
		return
	}
	// The wake-ahead outlives the request that started it, so it keeps the
	// request's values (trace) but not its cancellation.
	// It never reports into the request's execution record (another app's wake).
	go h.runWakeAhead(withoutRequestExecution(context.WithoutCancel(ctx)), appID, depth+1)
}

func (h *Handler) runWakeAhead(parent context.Context, appID string, depth int) {
	r := h.wakeAhead
	ctx, cancel := context.WithTimeout(parent, api.ServiceWakeAheadWakeTimeout)
	defer cancel()
	if !r.cached(ctx, appID) {
		return
	}
	targets := r.cfg.Learner.PredictWithDeclared(appID, r.declaredTargets(ctx, appID))
	if len(targets) == 0 {
		return
	}
	if !r.cached(ctx, "") {
		for _, target := range targets {
			h.metrics.WakeAheadOutcome(appID, target, WakeAheadSkippedResidency)
		}
		return
	}
	ctx = context.WithValue(ctx, wakeAheadDepthKey{}, depth)
	var wg sync.WaitGroup
	for _, target := range targets {
		if h.backend.HealthyCount(target) > 0 || !r.cfg.Learner.ClaimSpeculation(appID, target) {
			continue
		}
		h.metrics.WakeAheadOutcome(appID, target, WakeAheadStarted)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.cfg.Wake(ctx, target); err != nil {
				r.cfg.Learner.ReleaseSpeculation(target)
				h.metrics.WakeAheadOutcome(appID, target, WakeAheadFailed)
				if h.log != nil {
					h.log.Warn("gateway: service wake-ahead failed", "caller_app", appID, "target_app", target, "err", err)
				}
			}
		}()
	}
	wg.Wait()
}

// declaredTargets returns appID's declared dependencies from a short-lived
// cache. A failed read declares nothing, so wake-ahead falls back to measured
// edges.
func (r *wakeAheadRunner) declaredTargets(ctx context.Context, appID string) []string {
	if r.cfg.Declared == nil {
		return nil
	}
	now := r.now()
	r.mu.Lock()
	entry, ok := r.declared[appID]
	r.mu.Unlock()
	if ok && now.Before(entry.expires) {
		return entry.targets
	}
	targets, err := r.cfg.Declared(ctx, appID)
	if err != nil {
		targets = nil
	}
	r.mu.Lock()
	if len(r.declared) >= api.ServiceWakeAheadMaxApps {
		clear(r.declared)
	}
	r.declared[appID] = wakeAheadDeclared{targets: targets, expires: now.Add(api.ServiceWakeAheadCacheTTL)}
	r.mu.Unlock()
	return targets
}

// cached answers the opt-in question for appID, or the residency guard for
// an empty appID, from a short-lived cache. A failed read is a no.
func (r *wakeAheadRunner) cached(ctx context.Context, appID string) bool {
	now := r.now()
	r.mu.Lock()
	entry, ok := r.enabled[appID]
	if appID == "" {
		entry, ok = r.residency, !r.residency.expires.IsZero()
	}
	r.mu.Unlock()
	if ok && now.Before(entry.expires) {
		return entry.ok
	}
	var allowed bool
	if appID == "" {
		resident, ceiling, err := r.cfg.Residency(ctx)
		if ceiling <= 0 {
			ceiling = api.RAMAdmissionCeilingMB
		}
		allowed = err == nil && resident*100 < ceiling*api.ServiceWakeAheadMaxResidentPercent
	} else {
		enabled, err := r.cfg.Enabled(ctx, appID)
		allowed = err == nil && enabled
	}
	entry = wakeAheadCached{ok: allowed, expires: now.Add(api.ServiceWakeAheadCacheTTL)}
	r.mu.Lock()
	if appID == "" {
		r.residency = entry
	} else {
		if len(r.enabled) >= api.ServiceWakeAheadMaxApps {
			clear(r.enabled)
		}
		r.enabled[appID] = entry
	}
	r.mu.Unlock()
	return allowed
}
