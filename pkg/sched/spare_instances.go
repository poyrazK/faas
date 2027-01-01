package sched

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// spare_instances.go keeps scaling_policy.spare_instances ready instances
// above what an app's current requests need (ADR-20261225153000).
//
// Spare capacity is a floor that follows load. The one-second tick measures
// demand and admits what is missing; the reaper reads the same floor, so it
// does not park what the tick just admitted. The floor is zero while the app
// is quiet, so spare instances never keep an app from parking.

// AppLoadReader reports what an app's instances are serving. skip holds
// instances of other environments. requests is cumulative over the instances
// counted, so it falls when one of them leaves.
type AppLoadReader interface {
	AppLoad(appID string, skip map[string]struct{}, now time.Time) (inflight int64, requests uint64, ok bool)
}

// spareApp is one app that asked for spare instances, as of the last reaper
// tick.
type spareApp struct {
	id          string
	spare       int
	perInstance int
	max         int
	// skip holds the app's live instances outside production.
	skip map[string]struct{}
}

type spareSample struct {
	at       time.Time
	inflight int64
	served   uint64
}

// spareDemand is one app's load over the last api.SpareInstancesWindow.
type spareDemand struct {
	samples  []spareSample
	requests uint64
	seen     bool
	retryAt  time.Time
	failures int
}

func (d *spareDemand) observe(now time.Time, inflight int64, requests uint64, reported bool) {
	var served uint64
	// The first reading of a running app is a baseline, not load: after a
	// schedd restart it covers the instance's whole life. An app that had no
	// instances starts from zero, so its first requests count.
	if reported && d.seen && requests > d.requests {
		served = requests - d.requests
	}
	d.requests, d.seen = 0, true
	if reported {
		d.requests = requests
	}
	d.samples = append(d.samples, spareSample{at: now, inflight: inflight, served: served})
	first := 0
	for first < len(d.samples) && now.Sub(d.samples[first].at) > api.SpareInstancesWindow {
		first++
	}
	d.samples = d.samples[first:]
}

// needed is how many instances the busiest moment of the window needed at
// perInstance requests each, or 0 for a quiet app. One short request is not
// load: a platform health probe looks exactly like that, and a probe must not
// start instances the customer pays for.
func (d *spareDemand) needed(now time.Time, perInstance int) int {
	var peak int64
	var served uint64
	busy := 0
	for _, s := range d.samples {
		if now.Sub(s.at) > api.SpareInstancesWindow {
			continue
		}
		peak = max(peak, s.inflight)
		served += s.served
		if s.inflight > 0 {
			busy++
		}
	}
	if peak < 2 && served < 2 && busy < api.SpareInstancesBusySamples {
		return 0
	}
	per := int64(max(perInstance, 1))
	return int(max((peak+per-1)/per, 1))
}

type spareInstances struct {
	mu     sync.Mutex
	apps   map[string]spareApp
	demand map[string]*spareDemand
}

// replace installs the reaper's view of which apps want spare instances, marks
// the instances of other environments, and forgets the load of every other app.
func (s *spareInstances) replace(apps map[string]spareApp, snapshot []InstanceInfo) {
	for _, in := range snapshot {
		app, ok := apps[in.AppID]
		if !ok || reaperProductionScope(in.Scope) {
			continue
		}
		if app.skip == nil {
			app.skip = map[string]struct{}{}
		}
		app.skip[in.Instance] = struct{}{}
		apps[in.AppID] = app
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apps = apps
	for id := range s.demand {
		if _, ok := apps[id]; !ok {
			delete(s.demand, id)
		}
	}
}

func (s *spareInstances) list() []spareApp {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]spareApp, 0, len(s.apps))
	for _, app := range s.apps {
		out = append(out, app)
	}
	return out
}

func (s *spareInstances) observe(app spareApp, now time.Time, inflight int64, requests uint64, reported bool) (floor int, held bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.demand[app.id]
	if d == nil {
		d = &spareDemand{}
		if s.demand == nil {
			s.demand = map[string]*spareDemand{}
		}
		s.demand[app.id] = d
	}
	d.observe(now, inflight, requests, reported)
	return app.floor(d, now), now.Before(d.retryAt)
}

func (a spareApp) floor(d *spareDemand, now time.Time) int {
	if d == nil {
		return 0
	}
	needed := d.needed(now, a.perInstance)
	if needed == 0 {
		return 0
	}
	return min(needed+a.spare, a.max)
}

// floors is each app's current floor, for the reaper.
func (s *spareInstances) floors(now time.Time) map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int, len(s.apps))
	for id, app := range s.apps {
		if floor := app.floor(s.demand[id], now); floor > 0 {
			out[id] = floor
		}
	}
	return out
}

// settle records an admission's result. A refusal (no capacity, a scale-out
// cooldown, a spend cap) is retried with a doubling delay: spare instances are
// never worth a refused wake per second.
func (s *spareInstances) settle(appID string, now time.Time, reached bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.demand[appID]
	if d == nil {
		return
	}
	if reached {
		d.failures, d.retryAt = 0, time.Time{}
		return
	}
	delay := time.Second << min(d.failures, 6)
	d.failures++
	d.retryAt = now.Add(min(delay, api.MaxFloorBackoffSeconds*time.Second))
}

// spareAppFor resolves what app asked for against its current plan, so a
// value saved under a larger plan stops counting after a downgrade.
func spareAppFor(app state.App, plan api.Plan) (spareApp, bool) {
	if app.ScalingPolicy == nil || app.ScalingPolicy.SpareInstances <= 0 || !app.FloorServed() {
		return spareApp{}, false
	}
	if app.WorkloadClass == state.WorkloadClassWorker || app.WorkloadClass == state.WorkloadClassJob ||
		(app.Manifest.ExecutionMode != "" && app.Manifest.ExecutionMode != api.ExecutionModeRequest) {
		return spareApp{}, false
	}
	limits, ok := api.LimitsFor(plan)
	spare := min(app.ScalingPolicy.SpareInstances, limits.SpareInstancesMax)
	if !ok || spare <= 0 {
		return spareApp{}, false
	}
	maxInstances := effectiveMaxConcurrency(app, limits)
	if app.ScalingPolicy.MaxInstances > 0 {
		maxInstances = min(maxInstances, app.ScalingPolicy.MaxInstances)
	}
	// A concurrent_requests target is the load the customer wants on one
	// instance, which is what "needed" has to mean here too.
	perInstance := effectivePerInstanceConcurrency(app, limits)
	if target, ok := app.ScalingPolicy.TargetFor(api.ScalingMetricConcurrentRequests); ok && target >= 1 {
		perInstance = min(perInstance, int(target))
	}
	return spareApp{id: app.ID, spare: spare, max: maxInstances, perInstance: perInstance}, true
}

// runSpareInstances measures each app's load and hands the apps that are short
// of spare instances to workSpareAdmit. Boots never hold this pass, so one slow
// app delays neither the load readings nor another app's spare instances.
func (l *Loop) runSpareInstances(ctx context.Context) {
	reader, ok := l.instanceActivity.(AppLoadReader)
	if !ok {
		return
	}
	now := l.now()
	ledger := l.engine.Ledger()
	for _, app := range l.spare.list() {
		inflight, requests, reported := reader.AppLoad(app.id, app.skip, now)
		serving := ledger.servingEnvironmentConcurrency(app.id, "", true)
		// Requests still waiting at the gateway are load no instance reports.
		// Its count covers every environment of the app, so it is production's
		// only while nothing else of the app runs.
		if serving > 0 && serving == ledger.Concurrency(app.id) {
			if waiting, seen := l.recentLoad.RecentInflight(app.id, now); seen {
				inflight = max(inflight, waiting)
			}
		}
		floor, held := l.spare.observe(app, now, inflight, requests, reported)
		if held || floor <= serving {
			continue
		}
		l.submitWork(workSpareAdmit, app.id, func() { l.admitSpareInstances(ctx, app.id, floor) })
	}
}

func (l *Loop) admitSpareInstances(ctx context.Context, appID string, floor int) {
	reached, err := l.engine.admitSpare(ctx, appID, floor)
	if errors.Is(err, context.Canceled) {
		return
	}
	if err != nil {
		l.log.Info("spare instances: admission refused; will retry", "app", appID, "want", floor, "err", err)
	}
	l.spare.settle(appID, l.now(), err == nil && reached)
}

// admitSpare brings appID's production up to count instances and reports
// whether it got there. It names the deployment, as the gateway's own scale-out
// does: an unnamed admission is a request's wake, which stops at min_instances,
// spends the app's wake allowance and starts the scale-out cooldown that real
// traffic would then wait for. The plan, the app's maximum, RAM and spend caps
// still apply, and a release in an OOM backoff gets nothing.
func (e *Engine) admitSpare(ctx context.Context, appID string, count int) (bool, error) {
	selected, err := e.resolveWakeEnvironment(ctx, appID, nil)
	if err != nil {
		return false, err
	}
	if retryAfter, active := e.oomBackoff.active(selected.deployment.ID, time.Now()); active {
		return false, errWorkloadOOMBackoff(retryAfter)
	}
	missing := count - selected.concurrency(e.ledger)
	if missing <= 0 {
		return true, nil
	}
	ctx = withWakeEnvironment(ctx, selected)
	results := make([]WakeResult, min(missing, api.ScaleUpMaxBurstPerTick))
	errs := make([]error, len(results))
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			results[i], errs[i] = e.AdmitInstance(ctx, appID, selected.deployment.ID, ScopeFrom(ctx), TriggerSpare)
		})
	}
	wg.Wait()
	admitted := 0
	for _, r := range results {
		if !r.AtCapacity && r.InstanceID != "" {
			admitted++
		}
	}
	return admitted == len(results), errors.Join(errs...)
}
