package edgewaf

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// budgetRate is a per-app share of worker time in milliseconds: it refills at
// perSecond up to burst.
type budgetRate struct {
	perSecond float64
	burst     float64
	// debt is how far a check costing more than its estimate may take the
	// balance below zero; 0 is one burst.
	debt float64
}

func (r budgetRate) maxDebt() float64 {
	if r.debt > 0 {
		return r.debt
	}
	return r.burst
}

// sampleRate bounds off-path inspection (ADR-831 amendment 2); inlineRate
// bounds in-path header/URI checks for warn and block rules (amendment 4).
var (
	sampleRate = budgetRate{perSecond: api.EdgeWAFWorkerMsPerAppPerSecond, burst: api.EdgeWAFWorkerMsPerAppBurst}
	inlineRate = budgetRate{perSecond: api.EdgeWAFInlineMsPerAppPerSecond, burst: api.EdgeWAFInlineMsPerAppBurst}
	// emergencyRate bounds in-path WAF emergency rule checks
	// (ADR-20261202210153 decision 5).
	emergencyRate = budgetRate{perSecond: api.EdgeWAFEmergencyMsPerAppPerSecond, burst: api.EdgeWAFEmergencyMsPerAppBurst}
	// emergencyNetworkRate is one client network's share of it
	// (amendment 4).
	emergencyNetworkRate = budgetRate{perSecond: api.EdgeWAFEmergencyMsPerNetworkPerSecond, burst: api.EdgeWAFEmergencyMsPerNetworkBurst}
	// emergencyAggregateRate is an IPv6 /32's share while its app is
	// under pressure: a few networks' worth (amendment 8).
	emergencyAggregateRate = budgetRate{
		perSecond: api.EdgeWAFEmergencyIPv6AggregateNetworks * api.EdgeWAFEmergencyMsPerNetworkPerSecond,
		burst:     api.EdgeWAFEmergencyIPv6AggregateNetworks * api.EdgeWAFEmergencyMsPerNetworkBurst,
	}
	// emergencySpareRate is a gateway's spare budget for apps past their
	// own (amendment 8).
	emergencySpareRate = budgetRate{perSecond: api.EdgeWAFEmergencySpareMsPerSecond, burst: api.EdgeWAFEmergencySpareMsBurst}
)

// planRates are an app's in-path and off-path budgets on its plan (ADR-831
// amendment 31). A small off-path budget keeps the full one's debt: one 64 KiB
// body can cost a second, and forgiving all but a small burst of it would let
// a few Free apps with large bodies hold the workers. In-path checks score 2
// KiB at most, and while their budget is in debt a block rule lets requests
// through, so their debt stays one burst of the plan's.
func planRates(plan api.Plan) (inline, sampled budgetRate) {
	l := api.EdgeWAFLimitsFor(plan)
	return budgetRate{perSecond: float64(l.InlineMsPerSecond), burst: float64(l.InlineMsBurst)},
		budgetRate{perSecond: float64(l.SampledMsPerSecond), burst: float64(l.SampledMsBurst), debt: sampleRate.burst}
}

// workerBudget is one app's share of WAF worker time, in milliseconds. A
// check is admitted only while the balance is positive, charged an estimate
// on admission, and trued up to its measured time afterwards. The balance may
// go negative, down to minus one burst (or the rate's debt): an app whose checks cost more than
// estimated waits longer for its next one instead of having the overrun
// forgiven.
type workerBudget struct {
	rate    budgetRate
	balance float64
	last    time.Time
}

func newWorkerBudget(rate budgetRate, now time.Time) *workerBudget {
	return &workerBudget{rate: rate, balance: rate.burst, last: now}
}

func (b *workerBudget) refill(now time.Time) {
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.balance = min(b.balance+elapsed*b.rate.perSecond, b.rate.burst)
		b.last = now
	}
}

// admit charges estimateMs and reports whether the check may run.
func (b *workerBudget) admit(now time.Time, estimateMs float64) bool {
	b.refill(now)
	if b.balance <= 0 {
		return false
	}
	b.balance -= estimateMs
	return true
}

// settle replaces the estimate charged at admission with the measured time.
func (b *workerBudget) settle(now time.Time, estimateMs, actualMs float64) {
	b.refill(now)
	b.balance = min(max(b.balance+estimateMs-actualMs, -b.rate.maxDebt()), b.rate.burst)
}

// budgets is a keyed (per-app, or per app and network) set of workerBudgets
// sharing one rate, holding at most max keys.
type budgets struct {
	rate budgetRate
	max  int
	m    map[string]*workerBudget
}

func newBudgets(rate budgetRate) budgets {
	return newBudgetsUpTo(rate, maxTrackedApps)
}

func newBudgetsUpTo(rate budgetRate, maxKeys int) budgets {
	return budgets{rate: rate, max: maxKeys, m: map[string]*workerBudget{}}
}

func (bs *budgets) admit(appID string, now time.Time, estimateMs float64) bool {
	b, ok := bs.m[appID]
	if !ok {
		if len(bs.m) >= bs.max {
			bs.m = map[string]*workerBudget{}
		}
		b = newWorkerBudget(bs.rate, now)
		bs.m[appID] = b
	}
	return b.admit(now, estimateMs)
}

// settle trues up an admitted check. A budget forgotten by a map reset is not
// recreated: the overrun is lost, as the reset already granted a fresh burst.
func (bs *budgets) settle(appID string, now time.Time, estimateMs float64, elapsed time.Duration) {
	if b, ok := bs.m[appID]; ok {
		b.settle(now, estimateMs, float64(elapsed)/float64(time.Millisecond))
	}
}

// admitAt is admit for a budget whose rate changes with load: key's budget
// refills at rate from now on (a new one starts with rate's burst), and a
// balance above rate's burst is cut to it.
func (bs *budgets) admitAt(key string, now time.Time, estimateMs float64, rate budgetRate) bool {
	b, ok := bs.m[key]
	if !ok {
		if len(bs.m) >= bs.max {
			bs.m = map[string]*workerBudget{}
		}
		b = newWorkerBudget(rate, now)
		bs.m[key] = b
	}
	b.refill(now)
	b.rate = rate
	b.balance = min(b.balance, rate.burst)
	return b.admit(now, estimateMs)
}

// balance is key's refilled balance; a key not tracked has a full burst.
func (bs *budgets) balance(key string, now time.Time) float64 {
	b, ok := bs.m[key]
	if !ok {
		return bs.rate.burst
	}
	b.refill(now)
	return b.balance
}

// Inspection cost model from ADR-831 amendment 2 (one 2.8 GHz Xeon core):
// about 2 ms per request at paranoia level 1 plus about 25 µs per inspected
// body byte for many-field JSON, the expensive common case; level 2 costs
// about twice as much. The estimate only has to be close enough that a burst
// of admissions cannot queue far more work than the app's balance; settle
// corrects it with the measured time.
const (
	estimateBaseMs        = 2.0
	estimateMsPerBodyByte = 0.025
	// estimateInlineMs is a header/URI check with the in-path rule set
	// (amendment 3 addendum: ~0.9 ms p50, ~1.1 ms p95).
	estimateInlineMs = 1.0
	// estimateInlineMsPerBodyByte is the in-path body prefix (amendment 22):
	// about 60–100 µs per JSON or form field on an M3, so 8 KiB of small
	// fields took up to 50 ms, about 6 µs a byte. The worst case is used, so
	// a burst of body checks cannot admit far more than the app's balance.
	estimateInlineMsPerBodyByte = 0.006
	// estimateEmergencyMs is an emergency check's estimate without a body:
	// the full 50-rule set measured about 0.06 ms (ADR-20261202210153).
	estimateEmergencyMs = 0.1
	// estimateEmergencyRawMsPerKiB is the raw pass over a body past the
	// parsed check's bound (amendment 7), per KiB scanned; settle charges
	// the measured time.
	estimateEmergencyRawMsPerKiB = 0.01
)

// estimateEmergency is what an emergency check is charged on admission: the
// full 50-rule set measured about 0.06 ms. A body is not charged up front:
// the kind=waf per-byte worst case (12 ms for 2 KiB) is two orders of
// magnitude above what the narrow emergency rules spend, so a few dozen
// concurrent POSTs would drain an app's budget and skip every check, the
// exploit's included. settle charges the measured time.
func estimateEmergency() float64 {
	return estimateEmergencyMs
}

// estimateInline is an in-path check's admission estimate.
func estimateInline(bodyBytes int) float64 {
	return estimateInlineMs + estimateInlineMsPerBodyByte*float64(bodyBytes)
}

func estimateMs(paranoiaLevel, bodyBytes int) float64 {
	est := estimateBaseMs + estimateMsPerBodyByte*float64(bodyBytes)
	if paranoiaLevel >= 2 {
		est *= 2
	}
	return est
}
