package journeys

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// usageAndStats reads the journey session's measured use and live stats the
// way a customer does, with `gregale sandbox session stats|usage --json`
// (ADR-20261214155209). The session burns CPU for a while, writes 64 MiB to
// /workspace and fetches a page; then:
//   - stats shows a running session with a sample in its history that used
//     CPU, a nonzero memory figure, traffic in both directions and the
//     workspace's disk use;
//   - usage reports measured running seconds and GB-hours, priced as an
//     unbilled estimate at a named rate.
//
// Skips where the installation predates the endpoints.
func (j *sandboxJourney) usageAndStats(t *testing.T) {
	j.mustRun(t, "", "end=$(($(date +%s)+12)); while [ $(date +%s) -lt $end ]; do :; done; "+
		"dd if=/dev/urandom of=/workspace/e2e-stats.bin bs=1M count=64 status=none && sync; "+
		`node -e 'fetch("https://registry.npmjs.org/",{signal:AbortSignal.timeout(15000)}).then(()=>{},()=>{})'`)
	t.Cleanup(func() { j.run(t, j.id, j.token, "", "rm -f /workspace/e2e-stats.bin") })

	var stats api.SandboxStats
	eventually(t, "stats with a busy CPU sample, traffic and disk", 2*time.Minute, 5*time.Second, func() (bool, string) {
		res := j.tg.run(t, time.Minute, "sandbox", "session", "stats", j.id, "--json")
		if res.exit != 0 {
			j.skipStatsUnavailable(t, res)
			return false, res.problem()
		}
		if err := json.Unmarshal(res.stdout, &stats); err != nil {
			return false, "stats --json: " + err.Error() + ": " + tail(string(res.stdout), 300)
		}
		var busy bool
		var rx, tx int64
		for _, s := range stats.History {
			busy = busy || s.CPUPercent >= 20
			rx += s.RxBytes
			tx += s.TxBytes
		}
		switch {
		case stats.Current == nil || stats.Current.MemoryBytes <= 0:
			return false, "no current sample with memory yet"
		case !busy:
			return false, "no sample at or above 20% CPU in the history"
		case rx <= 0 || tx <= 0:
			return false, "no traffic in the history"
		case stats.Disk == nil || stats.Disk.UsedBytes < 64<<20:
			return false, "disk use not yet past the 64 MiB written"
		}
		return true, ""
	})
	if stats.State != api.SandboxStatsRunning && stats.State != api.SandboxStatsFrozen {
		t.Errorf("stats state %q", stats.State)
	}
	if stats.VCPUs <= 0 || stats.MemoryLimitMB <= 0 || stats.IntervalSeconds <= 0 {
		t.Errorf("stats shape: vcpus %d, memory limit %d MB, interval %d s", stats.VCPUs, stats.MemoryLimitMB, stats.IntervalSeconds)
	}
	if stats.Disk != nil && stats.Disk.TotalBytes < stats.Disk.UsedBytes {
		t.Errorf("disk %d of %d bytes", stats.Disk.UsedBytes, stats.Disk.TotalBytes)
	}

	// The node reports usage every minute.
	eventually(t, "measured usage with an estimate", 3*time.Minute, 10*time.Second, func() (bool, string) {
		res := j.tg.run(t, time.Minute, "sandbox", "session", "usage", j.id, "--json")
		if res.exit != 0 {
			j.skipStatsUnavailable(t, res)
			return false, res.problem()
		}
		var u api.SandboxUsage
		if err := json.Unmarshal(res.stdout, &u); err != nil {
			return false, "usage --json: " + err.Error() + ": " + tail(string(res.stdout), 300)
		}
		e := u.Estimate
		switch {
		case u.SandboxID != j.id:
			t.Fatalf("usage is for %q, want %q", u.SandboxID, j.id)
		case u.UpdatedAt == nil || u.RunningSeconds <= 0 || u.GBHours <= 0 || u.PeakMemoryMB <= 0:
			return false, "not measured yet: " + tail(string(res.stdout), 300)
		case e.Billed || e.Basis == "" || e.RateMillicentsPerGBHour <= 0 || e.AmountMillicents < 0:
			t.Fatalf("estimate %+v: want an unbilled estimate at a named, positive rate", e)
		}
		return true, ""
	})
}

// runningTimeBilling checks the journey session's charge and the month's
// sandbox line against the platform's sandbox billing mode
// (ADR-20261214155209 amendment 1). The mode is a platform-wide operator
// setting, so the journey reads it rather than sets it:
//   - the session's charge names its basis (included or overage) at the
//     overage rate, and costs nothing while included;
//   - with billing live, the charge is billed, `gregale billing usage summary`
//     shows billed sandbox GB-hours and `gregale billing usage` names the session's
//     row as a sandbox;
//   - otherwise the charge is not billed and the summary never says live.
//
// Skips where the installation predates the charge.
func (j *sandboxJourney) runningTimeBilling(t *testing.T) {
	var charge api.SandboxUsageCharge
	eventually(t, "a measured session with a charge", 3*time.Minute, 10*time.Second, func() (bool, string) {
		res := j.tg.run(t, time.Minute, "sandbox", "session", "usage", j.id, "--json")
		if res.exit != 0 {
			j.skipStatsUnavailable(t, res)
			return false, res.problem()
		}
		var u api.SandboxUsage
		if err := json.Unmarshal(res.stdout, &u); err != nil {
			return false, "usage --json: " + err.Error() + ": " + tail(string(res.stdout), 300)
		}
		if u.Charge.Basis == "" {
			t.Skip("this installation's usage has no charge yet (ADR-20261214155209 amendment 1)")
		}
		if u.GBHours <= 0 {
			return false, "not measured yet"
		}
		charge = u.Charge
		return true, ""
	})
	switch {
	case charge.RateMillicentsPerGBHour != api.OverageMillicentsPerGBHour:
		t.Errorf("charge rate %d, want %d", charge.RateMillicentsPerGBHour, api.OverageMillicentsPerGBHour)
	case charge.Basis == api.SandboxUsageChargeIncluded && charge.AmountMillicents != 0:
		t.Errorf("an included charge costs %d millicents", charge.AmountMillicents)
	case charge.Basis != api.SandboxUsageChargeIncluded && (charge.Basis != api.SandboxUsageChargeOverage || charge.AmountMillicents <= 0):
		t.Errorf("charge %+v: want included, or overage with an amount", charge)
	}
	if !charge.Billed {
		res := j.tg.run(t, time.Minute, "billing", "usage", "summary", "--json")
		var summary api.UsageSummaryResponse
		if res.exit != 0 || json.Unmarshal(res.stdout, &summary) != nil {
			t.Fatalf("usage summary: %s", res.problem())
		}
		if summary.Sandboxes != nil && summary.Sandboxes.BillingMode == string(api.SandboxRunningBillingLive) {
			t.Errorf("the summary says sandbox billing is live but the charge is not billed: %+v", summary.Sandboxes)
		}
		t.Logf("sandbox billing is not live here (summary sandboxes %+v); billed rows not checked", summary.Sandboxes)
		return
	}
	// Live: apid's sweep meters the session's use within a pass or two.
	eventually(t, "billed sandbox time on the usage pages", 3*time.Minute, 10*time.Second, func() (bool, string) {
		res := j.tg.run(t, time.Minute, "billing", "usage", "summary", "--json")
		var summary api.UsageSummaryResponse
		if res.exit != 0 || json.Unmarshal(res.stdout, &summary) != nil {
			return false, "usage summary: " + res.problem()
		}
		if sb := summary.Sandboxes; sb == nil || sb.BillingMode != string(api.SandboxRunningBillingLive) || sb.GBHours <= 0 || sb.Sessions < 1 {
			return false, "no billed sandbox line yet: " + tail(string(res.stdout), 300)
		}
		res = j.tg.run(t, time.Minute, "billing", "usage", "--json")
		if res.exit != 0 {
			return false, "usage: " + res.problem()
		}
		for _, line := range strings.Split(strings.TrimSpace(string(res.stdout)), "\n") {
			var row api.UsageResponse
			if json.Unmarshal([]byte(line), &row) == nil && row.AppID == j.id && row.Kind == api.UsageKindSandbox && row.MBSeconds > 0 {
				return true, ""
			}
		}
		return false, "no usage row for the session yet"
	})
}

// skipStatsUnavailable skips where the API has no usage or stats endpoint.
func (j *sandboxJourney) skipStatsUnavailable(t *testing.T, res cliResult) {
	t.Helper()
	code := res.problemCode()
	if code == "not_found" || code == "sandbox_unsupported" || (code == "" && strings.Contains(string(res.stderr), "404")) {
		t.Skipf("this installation has no sandbox usage/stats: %s", tail(string(res.stderr), 300))
	}
}
