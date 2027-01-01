package edgewaf

// An opt-in load run for offering kind=waf rules on every plan: a few paying
// apps share one gateway with many small apps, some of them flooding. It
// compares giving every app the full budget with Free and Hobby budgets
// (ADR-831 amendment 31).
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

// newMixedInspector compiles the rule sets and starts each flooding app with
// its burst spent, so a flood is measured in its steady state.
func newMixedInspector(t *testing.T, obs Observer, plan api.Plan, flood int) *Inspector {
	t.Helper()
	i := New(obs, nil)
	if _, err := i.inlineWAF(true); err != nil {
		t.Fatal(err)
	}
	if _, err := i.engine(1); err != nil {
		t.Fatal(err)
	}
	inline, sampled := planRates(plan)
	for n := range flood {
		id := "flood-" + strconv.Itoa(n)
		i.inlineBudgets.m[id], i.budgets.m[id] = newWorkerBudget(inline, time.Now()), newWorkerBudget(sampled, time.Now())
		i.inlineBudgets.m[id].balance, i.budgets.m[id].balance = 0, 0
	}
	return i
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
	seconds, norm, flood := env("SECONDS", 8), env("NORMAL", 130), env("FLOOD", 40)
	t.Logf("GOMAXPROCS %d, %d slots, %d workers; %d normal and %d flooding apps beside 4 on Pro, %ds each",
		runtime.GOMAXPROCS(0), New(&classObserver{}, nil).InlineSlots(), api.EdgeWAFWorkers, norm, flood, seconds)
	for _, r := range []struct {
		plan        api.Plan // of the normal and flooding apps
		norm, flood int
	}{
		{api.PlanPro, 0, 0}, // control A
		{api.PlanFree, norm, 0},
		{api.PlanPro, norm, flood}, // every app with the full budget
		{api.PlanFree, norm, flood},
		{api.PlanHobby, norm, flood},
		{api.PlanHobby, norm, flood / 4},
		{api.PlanPro, 0, 0}, // control B
	} {
		runMixedLoad(t, r.plan, r.norm, r.flood, seconds)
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

func runMixedLoad(t *testing.T, plan api.Plan, norm, flood, seconds int) {
	t.Helper()
	obs := &classObserver{n: map[string]int{}}
	i := newMixedInspector(t, obs, plan, flood)
	runtime.GC()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { i.Run(ctx); close(done) }()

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
					s.AppID, s.AccountID, s.Plan = id, "acct-"+id, plan
					if class == "paid" {
						s.Plan = api.PlanPro
					}
					if a%2 == 1 { // every second app only observes
						reqs.Go(func() { i.Submit(s) })
						continue
					}
					reqs.Go(func() { serveMixed(i, s, class, attack, st) })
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
	t.Logf("%-5s normal %3d flood %2d: CPU %.2f cores, probe p95 %.2f ms", plan, norm, flood, cpu/float64(seconds), p95(st.probeMs))
	for _, c := range []string{"paid", "norm", "flood"} {
		st.report(t, c, obs)
	}
}

// serveMixed is a block rule: the in-path check, then, for a request it let
// through, a sample when the check was skipped or the request has a body.
func serveMixed(i *Inspector, s gateway.WAFSample, class string, attack bool, st *mixedStats) {
	in := s
	if len(in.Body) > api.EdgeWAFMaxInlineBodyBytes {
		in.Body, in.BodyTruncated = in.Body[:api.EdgeWAFMaxInlineBodyBytes], true
	}
	res := i.CheckInline(in)
	if res.Outcome == gateway.WAFInlineSkipped || (res.Outcome == gateway.WAFInlineClean && len(s.Body) > 0) {
		i.Submit(s)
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
