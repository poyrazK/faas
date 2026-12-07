package gateway

import (
	"context"
	"net/http"
	"sort"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	cacheWakeRefillBudget           = 5 * time.Second
	cacheWakeRefillRouteBudget      = 1500 * time.Millisecond
	cacheWakeRefillIdleMargin       = 500 * time.Millisecond
	cacheWakeRefillConcurrent       = 8
	cacheWakeRefillPriorityBudget   = 150 * time.Millisecond
	cacheWakeRefillPriorityMinWakes = 3
	cacheWakeRefillUseConcurrent    = 32
)

type CacheWakeRefillStore interface {
	ClaimCacheWakeRefill(context.Context, state.CacheWakeRefillTarget) (api.CacheDeployPlan, []state.ResponseCachePublicationRoute, error)
	CacheWakeRefillCurrent(context.Context, state.CacheWakeRefillTarget, time.Time, state.ResponseCachePublicationRoute) (int64, bool, error)
	ListCacheWakeRefillDemand(context.Context, string, []string) (map[string]int64, error)
	RecordCacheWakeRefillUse(context.Context, string, string, string, time.Time) (bool, error)
	RecordCacheWakeRefillCompletion(context.Context, string, string, string, time.Time, time.Time) error
}

type cacheWakeRefills struct {
	ctx      context.Context
	store    CacheWakeRefillStore
	slots    chan struct{}
	useSlots chan struct{}
}

type cacheWakeRefillStart struct {
	target   state.CacheWakeRefillTarget
	deadline time.Time
}

type cacheWakeRefillRoute struct {
	target  state.CacheWakeRefillTarget
	version time.Time
	route   state.ResponseCachePublicationRoute
	stored  bool
}

func (h *Handler) WithCacheWakeRefill(ctx context.Context, store CacheWakeRefillStore) *Handler {
	h.cacheWakeRefills = &cacheWakeRefills{
		ctx: ctx, store: store, slots: make(chan struct{}, cacheWakeRefillConcurrent),
		useSlots: make(chan struct{}, cacheWakeRefillUseConcurrent),
	}
	return h
}

func (h *Handler) cacheWakeRefillStart(ctx context.Context, app App, selected, served Target, admittedWakeID string, completedAt time.Time) *cacheWakeRefillStart {
	if h.cacheWakeRefills == nil || h.responseCache == nil || served.InstanceID == "" ||
		served.InstanceID != selected.InstanceID || !preparedCacheProductionRequest(ctx, app, served.DeploymentID) {
		return nil
	}
	wakeID := admittedWakeID
	if wakeID == "" && selected.WakeID != "" && h.servedWakePage(app.ID, selected.WakeID) {
		wakeID = selected.WakeID
	}
	if wakeID == "" || selected.routingWakeID != "" && selected.routingWakeID != wakeID {
		return nil
	}
	idle := app.IdleTimeoutS
	if idle <= 0 {
		limits, ok := api.LimitsFor(app.Plan)
		if !ok {
			return nil
		}
		idle = limits.DefaultIdleTimeoutS(string(app.Type))
	}
	budget := min(cacheWakeRefillBudget, time.Duration(idle)*time.Second-cacheWakeRefillIdleMargin)
	if budget <= 0 {
		return nil
	}
	return &cacheWakeRefillStart{
		target:   state.CacheWakeRefillTarget{AppID: app.ID, DeploymentID: served.DeploymentID, InstanceID: served.InstanceID, WakeID: wakeID},
		deadline: completedAt.Add(budget),
	}
}

func (h *Handler) startCacheWakeRefill(start *cacheWakeRefillStart) {
	if start == nil || !time.Now().Before(start.deadline) {
		return
	}
	refills := h.cacheWakeRefills
	select {
	case refills.slots <- struct{}{}:
	default:
		return
	}
	go func() {
		defer func() { <-refills.slots }()
		ctx, cancel := context.WithDeadline(refills.ctx, start.deadline)
		defer cancel()
		plan, routes, err := refills.store.ClaimCacheWakeRefill(ctx, start.target)
		if err != nil || !plan.RefillAfterWake {
			return
		}
		version, err := time.Parse(time.RFC3339Nano, plan.Version)
		if err != nil {
			return
		}
		for _, route := range refills.prioritizeRoutes(ctx, start.target.AppID, routes) {
			work := &cacheWakeRefillRoute{target: start.target, version: version, route: route}
			if ctx.Err() == nil {
				h.runCacheWakeRefillRoute(ctx, plan.Host, work)
			}
			outcome := cacheActivityWakeRefillSkipped
			if work.stored {
				outcome = cacheActivityWakeRefilled
			}
			h.metrics.recordCacheActivity(start.target.AppID, route.RuleID, outcome, 1)
		}
	}()
}

func (refills *cacheWakeRefills) prioritizeRoutes(ctx context.Context, appID string, routes []state.ResponseCachePublicationRoute) []state.ResponseCachePublicationRoute {
	if len(routes) < 2 {
		return routes
	}
	ids := make([]string, 0, len(routes))
	for _, route := range routes {
		ids = append(ids, route.RuleID)
	}
	bounded, cancel := context.WithTimeout(ctx, cacheWakeRefillPriorityBudget)
	defer cancel()
	wakes, err := refills.store.ListCacheWakeRefillDemand(bounded, appID, ids)
	var total int64
	for _, id := range ids {
		total += wakes[id]
	}
	if err != nil || total < cacheWakeRefillPriorityMinWakes {
		return routes
	}
	ordered := append([]state.ResponseCachePublicationRoute(nil), routes...)
	sort.SliceStable(ordered, func(i, j int) bool { return wakes[ordered[i].RuleID] > wakes[ordered[j].RuleID] })
	return ordered
}

// The shared cache carries the wake identity. Each local copy schedules at
// most one claim at a time and Postgres deduplicates claims across gateways.
type cacheWakeRefillUse struct {
	wakeID  string
	claimed atomic.Bool
}

func (h *Handler) observeCacheWakeRefillUse(entry *cacheEntry) {
	refills := h.cacheWakeRefills
	use := entry.wakeRefillUse
	if refills == nil || use == nil || use.claimed.Load() {
		return
	}
	servedAt := h.responseCache.now()
	if !servedAt.Before(entry.freshUntil) {
		return
	}
	select {
	case refills.useSlots <- struct{}{}:
	default:
		return
	}
	if !use.claimed.CompareAndSwap(false, true) {
		<-refills.useSlots
		return
	}
	appID, ruleID := entry.key.AppID, entry.key.RuleID
	go func() {
		defer func() { <-refills.useSlots }()
		ctx, cancel := context.WithTimeout(refills.ctx, time.Second)
		defer cancel()
		freshUse, err := refills.store.RecordCacheWakeRefillUse(ctx, appID, ruleID, use.wakeID, servedAt)
		if err != nil {
			use.claimed.Store(false)
		} else if freshUse {
			h.metrics.recordCacheActivity(appID, ruleID, cacheActivityWakeRefillUsed, 1)
		}
	}()
}

func (h *Handler) runCacheWakeRefillRoute(ctx context.Context, host string, refill *cacheWakeRefillRoute) {
	ctx, cancel := context.WithTimeout(ctx, cacheWakeRefillRouteBudget)
	defer cancel()
	req := cachePublicationGET(ctx, host, refill.route.Path)
	if req == nil {
		return
	}
	work := &cachePublicationRequest{
		job: state.ResponseCachePublication{
			AppID: refill.target.AppID, Host: host, Path: refill.route.Path, RuleID: refill.route.RuleID,
			TargetDeploymentID: refill.target.DeploymentID,
		},
		refill: refill,
	}
	h.ServeHTTP(&cacheRefreshSink{header: make(http.Header)}, req.WithContext(context.WithValue(ctx, cachePublicationRequestKey{}, work)))
}

func (h *Handler) refillCacheRoute(r *http.Request, app App, rule *EdgeRuleCacheResolved, refill *cacheWakeRefillRoute) {
	ctx := r.Context()
	target := refill.target
	if !preparedCacheProductionRequest(ctx, app, target.DeploymentID) {
		return
	}
	key := responseCacheKeyForRequest(r, app.ID, target.DeploymentID, rule)
	host := hostname(r.Host)
	_, entry, _ := h.lookupCacheWithStage(ctx, key, host)
	refreshAhead := min(10*time.Second, time.Duration(rule.MaxAgeSeconds)*time.Second/4)
	if entry != nil && (entry.key.PublicationRevision != 0 || entry.productionHost != "" ||
		entry.freshUntil.After(time.Now().Add(refreshAhead))) {
		return
	}
	refreshKey := key.String()
	if _, inFlight := h.cacheRefreshing.LoadOrStore(refreshKey, struct{}{}); inFlight {
		return
	}
	defer h.cacheRefreshing.Delete(refreshKey)
	store := h.cacheWakeRefills.store
	revision, current, err := store.CacheWakeRefillCurrent(ctx, target, refill.version, refill.route)
	if err != nil || !current {
		return
	}
	pick := pickPublicDeployment(h.backend, app.ID, target.DeploymentID, target.InstanceID)
	if !pick.OK || pick.Target.InstanceID != target.InstanceID || pick.Target.DeploymentID != target.DeploymentID ||
		pick.Target.WakeID != target.WakeID || ctx.Err() != nil {
		return
	}
	h.metrics.recordCacheActivity(app.ID, rule.ID, cacheActivityWakeRefillOrigin, 1)
	if h.metrics.admitCacheCutoverSeries(app.ID, host, target.DeploymentID, rule.ID) {
		h.metrics.responseCacheCutover.WithLabelValues(app.ID, target.DeploymentID, host, rule.ID, cacheActivityWakeRefillOrigin).Inc()
	}
	pick.Target.WakeID = ""
	cw := h.captureCacheRefresh(ctx, r, app, rule, pick.Target, state.ResponseCachePublicationMaxBytes)
	if cw == nil || cw.fill == nil || cw.status != http.StatusOK || !cw.shouldStore() {
		return
	}
	storedAt := time.Now()
	if latest, current, err := store.CacheWakeRefillCurrent(ctx, target, refill.version, refill.route); err != nil || !current || latest != revision || ctx.Err() != nil {
		return
	}
	cw.fill.protectPublishedHost = host
	cw.fill.wakeRefillID = target.WakeID
	refill.stored = cw.finishCacheCapture(h.responseCache, key, storedAt)
	if refill.stored {
		freshUntil := storedAt.Add(time.Duration(rule.MaxAgeSeconds) * time.Second)
		_ = store.RecordCacheWakeRefillCompletion(ctx, app.ID, rule.ID, target.WakeID, storedAt, freshUntil)
	}
}
