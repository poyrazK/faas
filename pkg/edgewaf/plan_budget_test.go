package edgewaf

import (
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// adr: 831 amendment 31 — an app's checks spend its plan's budget, in-path
// and off-path, and a plan change applies to the next check.
func TestPlanBudgets(t *testing.T) {
	spend := func(admit func() bool) int {
		n := 0
		for n < 100000 && admit() {
			n++
		}
		return n
	}
	for _, plan := range []api.Plan{api.PlanFree, api.PlanHobby, api.PlanPro, api.PlanScale} {
		i, clock := newClockedInspector(&recordingObserver{})
		l := api.EdgeWAFLimitsFor(plan)
		inline := func() bool { return i.admitInline("app", plan, 1) }
		sampled := func() bool { return i.admit("app", plan, 1) }
		if got := spend(inline); got != l.InlineMsBurst {
			t.Errorf("%s in-path burst = %d ms, want %d", plan, got, l.InlineMsBurst)
		}
		if got := spend(sampled); got != l.SampledMsBurst {
			t.Errorf("%s sampled burst = %d ms, want %d", plan, got, l.SampledMsBurst)
		}
		clock.advance(time.Second)
		if got := spend(inline); got != l.InlineMsPerSecond {
			t.Errorf("%s in-path refill = %d ms/s, want %d", plan, got, l.InlineMsPerSecond)
		}
		if got := spend(sampled); got != l.SampledMsPerSecond {
			t.Errorf("%s sampled refill = %d ms/s, want %d", plan, got, l.SampledMsPerSecond)
		}
	}

	i, clock := newClockedInspector(&recordingObserver{})
	spend(func() bool { return i.admitInline("app", api.PlanFree, 1) })
	clock.advance(time.Second)
	i.admitInline("app", api.PlanPro, 0)
	clock.advance(time.Second)
	if got, want := spend(func() bool { return i.admitInline("app", api.PlanPro, 1) }), 525; got != want {
		t.Errorf("after an upgrade the app has %d ms, want %d", got, want)
	}
}

// A check that costs far more than a small plan's burst is still paid for:
// were the debt one Free burst, an app sending 64 KiB bodies would get a
// second of worker time every 12 s, four times its budget.
func TestSmallPlanPaysForCostlyCheck(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	s := sample(http.MethodPost, "/", nil, "")
	s.AppID, s.Plan = "app", api.PlanFree
	est := estimateMs(1, 0)
	if !i.admit(s.AppID, s.Plan, est) {
		t.Fatal("first sample refused")
	}
	i.settle(job{sample: s, estimateMs: est}, time.Second) // 250 - 1000 ms
	clock.advance(37 * time.Second)
	if i.admit(s.AppID, s.Plan, est) {
		t.Error("admitted before the check was paid for")
	}
	clock.advance(time.Second)
	if !i.admit(s.AppID, s.Plan, est) {
		t.Error("refused after the check was paid for")
	}
}

// The decode of a request's body comes before its check, so it must open the
// app's budget at the plan's size too.
func TestDecodeUsesPlanBudget(t *testing.T) {
	i, _ := newClockedInspector(&recordingObserver{})
	ok, charge := i.AdmitInlineDecode("app", api.PlanFree)
	if !ok {
		t.Fatal("fresh budget refused a decode")
	}
	charge(time.Duration(api.EdgeWAFLimitsFor(api.PlanFree).InlineMsBurst) * time.Millisecond)
	s := sample(http.MethodGet, "/", nil, "")
	s.AppID, s.Plan = "app", api.PlanFree
	if res := i.CheckInline(s); res.Outcome != gateway.WAFInlineSkipped || res.SkipReason != gateway.WAFInlineSkipBudget {
		t.Errorf("check after the burst was spent = %+v, want skipped for budget", res)
	}
}

// A Free app's in-path budget recovers within one burst's refill, however
// costly the work was: until then its block rule lets requests through.
func TestInlineDebtIsOneBurst(t *testing.T) {
	i, clock := newClockedInspector(&recordingObserver{})
	_, charge := i.AdmitInlineDecode("app", api.PlanFree)
	charge(10 * time.Second)
	l := api.EdgeWAFLimitsFor(api.PlanFree)
	clock.advance(time.Duration(l.InlineMsBurst/l.InlineMsPerSecond)*time.Second + 100*time.Millisecond)
	if !i.admitInline("app", api.PlanFree, 1) {
		t.Error("in-path checks still skipped after one burst's refill")
	}
}
