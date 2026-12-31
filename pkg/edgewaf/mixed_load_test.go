package edgewaf

// An opt-in load run for offering kind=waf rules on every plan: a few paying
// apps share one gateway with many small Free apps, some of them flooding.
// It compares today's equal per-app budgets with smaller lower-plan budgets,
// and with those plus a lower-plan slot cap and a paid-first sample queue.
//
//	FAAS_WAF_MIXED_LOAD=1 go test ./pkg/edgewaf/ -run TestMixedPlanLoad -v

import (
	"context"
	"crypto/sha256"
	"math/rand/v2"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// classObserver counts off-path outcomes by app class, the app ID's prefix.
type classObserver struct {
	mu sync.Mutex
	n  map[string]int
}

func appClass(appID string) string { c, _, _ := strings.Cut(appID, "-"); return c }

func (o *classObserver) ObserveWAFInspection(appID, outcome string, _ float64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.n[appClass(appID)+"/"+outcome]++
}
func (*classObserver) ObserveWAFDetection(string, string) {}
func (*classObserver) ObserveWAFRuleMatch(string, int)    {}

// mixedPolicy is one way to share the gateway's WAF capacity between plans.
type mixedPolicy struct {
	name string
	// inline and sampled are a Free app's budgets; zero is the shipped one.
	inline, sampled budgetRate
	// tiered caps lower-plan in-path checks at a quarter of the slots and
	// serves paid samples first.
	tiered bool
}

// mixedPool applies a mixedPolicy around a real Inspector.
type mixedPool struct {
	*Inspector
	policy   mixedPolicy
	lowSlots *slotPool
	lowQueue chan job
}

func newMixedPool(t *testing.T, p mixedPolicy, obs Observer, norm, flood int) *mixedPool {
	t.Helper()
	m := &mixedPool{Inspector: New(obs, nil), policy: p, lowQueue: make(chan job, api.EdgeWAFQueueDepth)}
	m.lowSlots = newSlotPool(m.inlineSlots.size/4, api.EdgeWAFInlineAccountSharePercent)
	if _, err := m.inlineWAF(true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.engine(1); err != nil {
		t.Fatal(err)
	}
	inline, sampled := p.inline, p.sampled
	if inline == (budgetRate{}) {
		inline = inlineRate
	}
	if sampled == (budgetRate{}) {
		sampled = sampleRate
	}
	now := time.Now()
	seed := func(id string, spent bool) {
		a, b := newWorkerBudget(inline, now), newWorkerBudget(sampled, now)
		if spent { // a flood is measured in its steady state, past its burst
			a.balance, b.balance = 0, 0
		}
		m.inlineBudgets.m[id], m.budgets.m[id] = a, b
	}
	for n := range norm {
		seed("norm-"+strconv.Itoa(n), false)
	}
	for n := range flood {
		seed("flood-"+strconv.Itoa(n), true)
	}
	return m
}

func (m *mixedPool) check(s gateway.WAFSample) gateway.WAFInlineResult {
	if m.policy.tiered && appClass(s.AppID) != "paid" {
		if ok, _ := m.lowSlots.acquire(s.AccountID, m.inlineWait); !ok {
			return gateway.WAFInlineResult{Outcome: gateway.WAFInlineSkipped, SkipReason: gateway.WAFInlineSkipBusy}
		}
		defer m.lowSlots.release(s.AccountID)
	}
	return m.CheckInline(s)
}

func (m *mixedPool) submit(s gateway.WAFSample) {
	if !m.policy.tiered || appClass(s.AppID) == "paid" {
		m.Submit(s)
		return
	}
	j := job{sample: s, estimateMs: estimateMs(s.ParanoiaLevel, s.ScoredBodyBytes())}
	if !m.admit(s.AppID, j.estimateMs) {
		m.obs.ObserveWAFInspection(s.AppID, OutcomeSampledOut, 0)
		return
	}
	select {
	case m.lowQueue <- j:
	default:
		m.settle(j, 0)
		m.obs.ObserveWAFInspection(s.AppID, OutcomeDropped, 0)
	}
}

func (m *mixedPool) run(ctx context.Context) {
	if !m.policy.tiered {
		m.Run(ctx)
		return
	}
	var wg sync.WaitGroup
	for range api.EdgeWAFWorkers {
		wg.Go(func() {
			for {
				var j job
				select {
				case j = <-m.queue:
				default:
					select {
					case <-ctx.Done():
						return
					case j = <-m.queue:
					case j = <-m.lowQueue:
					}
				}
				if ctx.Err() != nil {
					return
				}
				m.settle(j, m.inspect(j.sample))
			}
		})
	}
	wg.Wait()
}

// mixedRequest is the n-th request of an app: paid and normal apps send
// three reads to one 1 KiB POST and one attack in twenty; a flood sends
// 8 KiB POSTs, the costliest default sample.
func mixedRequest(class string, n int) (s gateway.WAFSample, attack bool) {
	switch {
	case class == "flood":
		return benchSample(1, jsonBody(8<<10, "")), false
	case n%20 == 10:
		a := inlineAttacks()
		return a[(n/20)%len(a)], true
	case n%4 == 3:
		return benchSample(1, jsonBody(1<<10, "")), false
	default:
		s = benchSample(1, "")
		s.Method = http.MethodGet
		return s, false
	}
}

func TestMixedPlanLoad(t *testing.T) {
	if os.Getenv("FAAS_WAF_MIXED_LOAD") != "1" {
		t.Skip("set FAAS_WAF_MIXED_LOAD=1 to run the mixed-plan WAF load test")
	}
	env := func(name string, def int) int {
		if v, err := strconv.Atoi(os.Getenv("FAAS_WAF_MIXED_" + name)); err == nil && v >= 0 {
			return v
		}
		return def
	}
	seconds, norm, flood := env("SECONDS", 8), env("NORMAL", 130), env("FLOOD", 8)
	free := func(def, burst int, name string) budgetRate {
		return budgetRate{perSecond: float64(env(name, def)), burst: float64(env(name+"_BURST", burst))}
	}
	inline, sampled := free(50, 500, "INLINE"), free(40, 500, "SAMPLED")
	today := mixedPolicy{name: "today"}
	small := mixedPolicy{name: "small budgets", inline: inline, sampled: sampled}
	tiered := mixedPolicy{name: "small+tiered", inline: inline, sampled: sampled, tiered: true}
	t.Logf("GOMAXPROCS %d, %d slots, %d workers; Free in-path %+v, sampled %+v; %d normal, %d flooding, %ds each",
		runtime.GOMAXPROCS(0), New(&classObserver{}, nil).InlineSlots(), api.EdgeWAFWorkers, inline, sampled, norm, flood, seconds)
	for _, r := range []struct {
		policy      mixedPolicy
		norm, flood int
	}{
		{today, 0, 0}, // control A
		{today, norm, 0},
		{tiered, norm, 0},
		{today, norm, flood},
		{small, norm, flood},
		{tiered, norm, flood},
		{today, 0, 0}, // control B
	} {
		runMixedLoad(t, r.policy, r.norm, r.flood, seconds)
	}
}

type mixedStats struct {
	mu      sync.Mutex
	ms      map[string][]float64
	n       map[string]int
	probeMs []float64
}

func p95(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	slices.Sort(v)
	return v[int(0.95*float64(len(v)))]
}

func runMixedLoad(t *testing.T, policy mixedPolicy, norm, flood, seconds int) {
	t.Helper()
	obs := &classObserver{n: map[string]int{}}
	m := newMixedPool(t, policy, obs, norm, flood)
	runtime.GC()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.run(ctx); close(done) }()

	st := &mixedStats{ms: map[string][]float64{}, n: map[string]int{}}
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	cpu := cpuSeconds(t)
	var apps, reqs sync.WaitGroup
	start := func(class string, count int, rate float64) {
		for a := range count {
			apps.Go(func() {
				id := class + "-" + strconv.Itoa(a)
				next := time.Now()
				for n := a; ; n++ {
					next = next.Add(time.Duration(rand.ExpFloat64() * float64(time.Second) / rate))
					if next.After(deadline) {
						return
					}
					time.Sleep(time.Until(next))
					s, attack := mixedRequest(class, n)
					s.AppID, s.AccountID = id, "acct-"+id
					if a%2 == 1 { // every second app only observes
						reqs.Go(func() { m.submit(s) })
						continue
					}
					reqs.Go(func() { m.serve(s, class, attack, st) })
				}
			})
		}
	}
	start("paid", 4, 20)
	start("norm", norm, 1)
	start("flood", flood, 50)
	// The probe is every other request on the gateway: a fixed piece of
	// work whose time grows only when the WAF takes the processors.
	apps.Go(func() {
		buf := make([]byte, 256<<10)
		for time.Now().Before(deadline) {
			t0 := time.Now()
			sha256.Sum256(buf)
			st.probeMs = append(st.probeMs, 1000*time.Since(t0).Seconds())
			time.Sleep(5 * time.Millisecond)
		}
	})
	apps.Wait()
	reqs.Wait()
	cpu = cpuSeconds(t) - cpu
	cancel()
	<-done
	t.Logf("%-14s normal %3d flood %2d: CPU %.2f cores, probe p95 %.2f ms", policy.name, norm, flood, cpu/float64(seconds), p95(st.probeMs))
	for _, c := range []string{"paid", "norm", "flood"} {
		st.report(t, c, obs)
	}
}

// serve is a block rule: the in-path check, then, for a request it let
// through, a sample when the check was skipped or the request has a body.
func (m *mixedPool) serve(s gateway.WAFSample, class string, attack bool, st *mixedStats) {
	in := s
	if len(in.Body) > api.EdgeWAFMaxInlineBodyBytes {
		in.Body, in.BodyTruncated = in.Body[:api.EdgeWAFMaxInlineBodyBytes], true
	}
	res := m.check(in)
	if res.Outcome == gateway.WAFInlineSkipped || (res.Outcome == gateway.WAFInlineClean && len(s.Body) > 0) {
		m.submit(s)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.n[class+"/total"]++
	if res.Outcome == gateway.WAFInlineSkipped {
		st.n[class+"/skip-"+res.SkipReason]++
	} else {
		st.ms[class] = append(st.ms[class], 1000*res.Seconds)
	}
	if attack {
		st.n[class+"/attacks"]++
		if res.Outcome == gateway.WAFInlineDetected {
			st.n[class+"/caught"]++
		}
	}
}

func (st *mixedStats) report(t *testing.T, c string, obs *classObserver) {
	t.Helper()
	total := st.n[c+"/total"]
	if total == 0 {
		return
	}
	pct := func(n, d int) float64 { return 100 * float64(n) / float64(max(d, 1)) }
	seen, out, drop := obs.n[c+"/"+OutcomeClean]+obs.n[c+"/"+OutcomeDetected], obs.n[c+"/"+OutcomeSampledOut], obs.n[c+"/"+OutcomeDropped]
	t.Logf("    %-5s %5d req; in-path p95 %5.2f ms, skipped: budget %.1f%% busy %.1f%% share %.1f%%, attacks caught %d/%d; background: checked %.1f%% over budget %.1f%% dropped %.1f%%",
		c, total, p95(st.ms[c]), pct(st.n[c+"/skip-"+gateway.WAFInlineSkipBudget], total), pct(st.n[c+"/skip-"+gateway.WAFInlineSkipBusy], total),
		pct(st.n[c+"/skip-"+gateway.WAFInlineSkipAccountShare], total), st.n[c+"/caught"], st.n[c+"/attacks"],
		pct(seen, seen+out+drop), pct(out, seen+out+drop), pct(drop, seen+out+drop))
}
