package edgewaf

import (
	"context"
	"log/slog"
	"net/url"
	"runtime"
	"sync"
	"time"

	"github.com/corazawaf/coraza/v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// Observer receives inspection outcomes. *gateway.Metrics satisfies it.
type Observer interface {
	ObserveWAFInspection(appID, outcome string, seconds float64)
	ObserveWAFDetection(appID, category string)
	ObserveWAFRuleMatch(appID string, ruleID int)
}

// Outcome labels for gateway_waf_inspections_total.
const (
	OutcomeClean      = "clean"
	OutcomeDetected   = "detected"
	OutcomeSampledOut = "sampled_out"
	OutcomeDropped    = "dropped"
	OutcomeError      = "error"
)

// maxTrackedApps bounds the per-app budget map. Past it the map is reset,
// which at worst grants each app one fresh burst.
const maxTrackedApps = 10000

// maxTrackedNetworks bounds the per-app client network map of emergency
// budgets (about 100 bytes an entry). Past it the map is reset, which
// grants each network one fresh burst; the per-app budgets still bound the
// checks.
const maxTrackedNetworks = 100000

// Inspector is the node-wide WAF worker pool. Submit never blocks: a sample
// from an app that has used its share of worker time is sampled out, and one
// that finds the queue full is dropped. Both are counted.
type Inspector struct {
	obs   Observer
	log   *slog.Logger
	queue chan job
	now   func() time.Time

	budgetMu sync.Mutex
	budgets  budgets

	events gateway.WAFEventRecorder

	inlineSlots   *slotPool
	inlineWait    time.Duration
	inlineMu      sync.Mutex
	inlineBudgets budgets
	inlineEngine  lazyEngine
	// baselineInlineEngine is the in-path set for accounts
	// edge_waf_strict_inspection leaves out.
	baselineInlineEngine lazyEngine

	engines [api.MaxEdgeWAFParanoiaLevel + 1]lazyEngine

	// emergency is the WAF emergency rule set (ADR-20261202210153); nil
	// checks none. Its checks have slots and per-app budgets of their own,
	// so they never spend what an app's kind=waf rule needs.
	emergency        *EmergencyRules
	emergencySlots   *slotPool
	emergencyMu      sync.Mutex
	emergencyBudgets budgets
	// emergencyNetworkBudgets are each client network's share of its
	// app's emergency budget, keyed by emergencyNetworkKey.
	emergencyNetworkBudgets budgets
	// emergencyActive counts each app's recently active networks, for the
	// fair share while the app is under pressure (amendment 6).
	emergencyActive *activeNetworks
	// emergencyAggregateBudgets are each IPv6 client /32's share of its
	// app's emergency budget under pressure, keyed by
	// emergencyAggregateKey, apart from the network budgets so /32 keys
	// never hasten their map's reset (amendment 8).
	emergencyAggregateBudgets budgets
	// emergencySpare is this gateway's spare emergency budget, for checks
	// of apps that have spent their own (amendment 8).
	emergencySpare *workerBudget
}

// job is a queued sample with the worker time charged for it on admission.
type job struct {
	sample     gateway.WAFSample
	estimateMs float64
}

type lazyEngine struct {
	once sync.Once
	waf  coraza.WAF
	err  error
}

// New returns an Inspector. Call Run to start its workers.
func New(obs Observer, log *slog.Logger) *Inspector {
	if log == nil {
		log = slog.Default()
	}
	return &Inspector{
		obs:     obs,
		log:     log,
		queue:   make(chan job, api.EdgeWAFQueueDepth),
		now:     time.Now,
		budgets: newBudgets(sampleRate),

		inlineSlots:   newSlotPool(api.EdgeWAFInlineSlots(runtime.GOMAXPROCS(0)), api.EdgeWAFInlineAccountSharePercent),
		inlineWait:    api.EdgeWAFInlineSlotWait,
		inlineBudgets: newBudgets(inlineRate),

		emergencySlots:            newSlotPool(api.EdgeWAFEmergencySlots(runtime.GOMAXPROCS(0)), api.EdgeWAFInlineAccountSharePercent).withNetworkShare(api.EdgeWAFEmergencyNetworkSlotSharePercent),
		emergencyBudgets:          newBudgets(emergencyRate),
		emergencyNetworkBudgets:   newBudgetsUpTo(emergencyNetworkRate, maxTrackedNetworks),
		emergencyActive:           newEmergencyActiveNetworks(),
		emergencyAggregateBudgets: newBudgetsUpTo(emergencyAggregateRate, maxTrackedNetworks),
		emergencySpare:            newWorkerBudget(emergencySpareRate, time.Time{}),
	}
}

// WithEventRecorder makes off-path detections security events (ADR-831
// amendment 5). Call before Run; nil keeps them metrics and logs only.
func (i *Inspector) WithEventRecorder(r gateway.WAFEventRecorder) *Inspector {
	i.events = r
	return i
}

// Run starts api.EdgeWAFWorkers workers and blocks until ctx is done.
// Samples still queued at shutdown are discarded; inspection is advisory.
func (i *Inspector) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for range api.EdgeWAFWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case j := <-i.queue:
					i.settle(j, i.inspect(j.sample))
				}
			}
		}()
	}
	wg.Wait()
}

// Submit implements gateway.WAFInspector.
func (i *Inspector) Submit(s gateway.WAFSample) {
	j := job{sample: s, estimateMs: estimateMs(s.ParanoiaLevel, s.ScoredBodyBytes())}
	if !i.admit(s.AppID, s.Plan, j.estimateMs) {
		i.obs.ObserveWAFInspection(s.AppID, OutcomeSampledOut, 0)
		return
	}
	select {
	case i.queue <- j:
	default:
		i.settle(j, 0)
		i.obs.ObserveWAFInspection(s.AppID, OutcomeDropped, 0)
	}
}

func (i *Inspector) admit(appID string, plan api.Plan, estimateMs float64) bool {
	_, rate := planRates(plan)
	i.budgetMu.Lock()
	defer i.budgetMu.Unlock()
	return i.budgets.admitAt(appID, i.now(), estimateMs, rate)
}

// settle trues up an admitted sample's charge to the worker time it used.
func (i *Inspector) settle(j job, elapsed time.Duration) {
	i.budgetMu.Lock()
	defer i.budgetMu.Unlock()
	i.budgets.settle(j.sample.AppID, i.now(), j.estimateMs, elapsed)
}

func (i *Inspector) engine(paranoiaLevel int) (coraza.WAF, error) {
	if paranoiaLevel < 1 || paranoiaLevel > api.MaxEdgeWAFParanoiaLevel {
		paranoiaLevel = api.EdgeWAFDefaultParanoiaLevel
	}
	e := &i.engines[paranoiaLevel]
	e.once.Do(func() {
		e.waf, e.err = compile(paranoiaLevel)
		if e.err != nil {
			i.log.Error("edge waf rule set failed to compile", "paranoia_level", paranoiaLevel, "err", e.err)
		}
	})
	return e.waf, e.err
}

// inspect evaluates one sample and returns the worker time it took.
func (i *Inspector) inspect(s gateway.WAFSample) time.Duration {
	waf, err := i.engine(s.ParanoiaLevel)
	if err != nil {
		i.obs.ObserveWAFInspection(s.AppID, OutcomeError, 0)
		return 0
	}
	start := time.Now()
	res, err := evaluateDecoded(waf, s)
	took := time.Since(start)
	elapsed := took.Seconds()
	if err != nil {
		i.obs.ObserveWAFInspection(s.AppID, OutcomeError, elapsed)
		i.log.Warn("edge waf inspection failed", "app_id", s.AppID, "edge_rule_id", s.RuleID, "request_id", s.RequestID, "err", err)
		return took
	}
	if !res.Detected {
		i.obs.ObserveWAFInspection(s.AppID, OutcomeClean, elapsed)
		return took
	}
	i.obs.ObserveWAFInspection(s.AppID, OutcomeDetected, elapsed)
	for _, c := range res.Categories {
		i.obs.ObserveWAFDetection(s.AppID, c)
	}
	for _, id := range res.RuleIDs {
		i.obs.ObserveWAFRuleMatch(s.AppID, id)
	}
	// A block rule let this request through; the detection counts toward the
	// rule's penalty box when the gateway armed it (ADR-831 amendment 24).
	s.PenalizeDetection(res.CookiesOnly, res.Oversized)
	if i.events != nil && i.events.SampleEdgeRuleDetection(s.RuleID) {
		i.events.RecordEdgeRuleEvent(gateway.NewWAFDetectionEvent(s, gateway.EdgeRuleEventDetected,
			gateway.WAFDetection{RuleIDs: res.RuleIDs, Categories: res.Categories, Score: res.Score, Locations: res.Locations}, i.now()))
	}
	// Never log header values, the query string, or matched data: they can
	// carry customer secrets. Rule IDs and categories are enough to tune.
	i.log.Info("edge waf detection",
		"app_id", s.AppID, "account_id", s.AccountID, "edge_rule_id", s.RuleID,
		"request_id", s.RequestID, "method", s.Method, "path", pathOnly(s.URI),
		"score", res.Score, "threshold", s.AnomalyThreshold,
		"crs_rule_ids", res.RuleIDs, "categories", res.Categories,
		"body_truncated", s.BodyTruncated)
	return took
}

// evaluateDecoded scores a sample's body as the app's framework parses it
// and, when that differs and is clean, as sent, like the in-path check
// (ADR-831 amendment 28), so observe reports what block would refuse.
func evaluateDecoded(waf coraza.WAF, s gateway.WAFSample) (Result, error) {
	s = s.DecodeBody()
	res, err := evaluate(waf, graphqlValues(s))
	if err != nil || res.Detected || s.SentBody == nil {
		return res, err
	}
	s.Body, s.BodyTruncated = s.SentBody, s.SentBodyTruncated
	return evaluate(waf, graphqlValues(s))
}

func pathOnly(uri string) string {
	u, err := url.ParseRequestURI(uri)
	if err != nil {
		return ""
	}
	return u.Path
}
