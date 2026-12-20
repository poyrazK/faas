package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261210122852 — feature flags, experiments and product analytics join
// beta after a production load run on a Scale account. This journey is that
// run. It is opt-in even in the full tier (GREGALE_E2E_FLAGS_LOAD=1) and must
// be approved by the owner before it runs against production.
//
//   - runtime_reads: many instances of the flags probe answer /checkout for
//     several customers at once, each reading its configuration through the
//     SDK and tracking an event per request. Halfway through, the rollout
//     changes; every instance must serve the new configuration version
//     within the SDK's freshness bound. No request may answer 5xx.
//   - ingest_at_limit: POST /v1/events at the ingest key's rate with full
//     batches. No 5xx; every event accepted or counted as dropped.
//   - ingest_above_limit: the same key well above its rate answers 429 with
//     Retry-After.
//   - counts_match: the event series and the export count exactly the events
//     the API accepted, for both track() and the ingest key.
//   - quota_drops: on an account close to its monthly quota (a Hobby account:
//     100,000 events), events past the quota are dropped, counted and never
//     exported. It skips on a Scale account, whose 5,000,000-event quota a
//     load run does not reach.
//
// Set GREGALE_E2E_FLAGS_LOAD_OUT to a file path to write the measurements as
// JSON, the evidence under docs/ops/evidence/<date>-flags-analytics-prod-load/.
func TestFlagsAnalyticsLoad(t *testing.T) {
	if os.Getenv("GREGALE_E2E_FLAGS_LOAD") != "1" {
		t.Skip("opt-in: set GREGALE_E2E_FLAGS_LOAD=1 to run the flags and analytics load journey (production needs the owner's approval)")
	}
	tg := needs(t, tierFull, true)
	skipFlagsUnreleased(t, tg)
	j := &flagsJourney{tg: tg, runtime: "node", count: flagsLoadCustomers, project: tg.slug("flagsload")}
	j.app = j.project + "-web"
	tg.ownApp(t, j.app)
	t.Cleanup(func() {
		if res := tg.run(t, 2*time.Minute, "project", "delete", j.project, "--yes"); res.exit != 0 {
			t.Logf("warning: cleanup could not delete project %s (%s)", j.project, res.problem())
		}
	})
	l := &flagsLoad{j: j, t: t}
	s := newStory(t)
	if !s.step("deploy_project", j.deploy) {
		return
	}
	if !s.step("verified_customers", j.makeCustomers) {
		return
	}
	if !s.step("create_variant_flag", j.createFlag) {
		return
	}
	s.step("scale_out", l.scaleOut)
	s.check("runtime_reads", l.runtimeReads)
	if !s.step("ingest_at_limit", l.ingestAtLimit) {
		return
	}
	s.check("ingest_above_limit", l.ingestAboveLimit)
	s.check("counts_match", l.countsMatch)
	s.check("quota_drops", l.quotaDrops)
	s.check("write_evidence", l.writeEvidence)
}

const (
	flagsLoadCustomers = 16
	// flagsLoadInstances is the app's instance ceiling for the run: a Scale
	// app's most (api.PlanScale's MaxConcurrency); a smaller plan keeps its own.
	flagsLoadInstances = 20
	flagsLoadWarm      = 4
	flagsLoadWorkers   = 64
	flagsLoadReadFor   = 3 * time.Minute
	// flagsLoadFreshness is how long after a change every instance must serve
	// it: the SDK's 60 s freshness bound plus one refresh and the request.
	flagsLoadFreshness = 90 * time.Second
	// The ingest phases. At the limit the run sends the key's own rate; one
	// apid process allows api.AnalyticsIngestKeyRequestsPerSecond batches a
	// second and every apid replica keeps its own count, so production with
	// several replicas accepts a multiple of it. Above the limit it sends
	// flagsLoadAboveRate, past any replica count production runs.
	flagsLoadIngestFor  = 60 * time.Second
	flagsLoadAboveRate  = 400
	flagsLoadAboveFor   = 5 * time.Second
	flagsLoadEvent      = "load_ingest"
	flagsLoadTrackEvent = "checkout_viewed"
	flagsLoadDropEvent  = "load_over_quota"
	// flagsLoadQuotaBudget is the most events quota_drops sends to reach the
	// monthly quota; an account with more left skips the step.
	flagsLoadQuotaBudget = 150_000
)

// flagsLoad is the load run's state and its measurements.
type flagsLoad struct {
	j      *flagsJourney
	t      *testing.T // the whole run; the ingest key lives as long as it
	key    string
	result flagsLoadResult
}

type flagsLoadResult struct {
	Instances     int                `json:"instances_seen"`
	Reads         flagsLoadReads     `json:"runtime_reads"`
	IngestAtLimit flagsLoadIngest    `json:"ingest_at_limit"`
	AboveLimit    flagsLoadIngest    `json:"ingest_above_limit"`
	Counts        map[string][3]int  `json:"counts"` // event: accepted, series, export
	Quota         *flagsLoadQuotaRun `json:"quota,omitempty"`
}

type flagsLoadReads struct {
	Requests      int64         `json:"requests"`
	Status        map[int]int64 `json:"status"`
	Errors        int64         `json:"transport_errors"`
	P50, P95, P99 time.Duration `json:"-"`
	P50MS         int64         `json:"p50_ms"`
	P95MS         int64         `json:"p95_ms"`
	P99MS         int64         `json:"p99_ms"`
	Tracked       int64         `json:"tracked"`
	// SDKDropped is the events the instances' SDKs queued but could not
	// deliver (droppedEvents(), summed over instances).
	SDKDropped       int64  `json:"sdk_dropped"`
	OldVersion       int64  `json:"old_config_version"`
	NewVersion       int64  `json:"new_config_version"`
	SlowestFreshness string `json:"slowest_instance_to_new_version"`
	StaleAfterBound  int    `json:"instances_stale_after_bound"`
}

type flagsLoadIngest struct {
	Batches    int64         `json:"batches"`
	RatePerSec float64       `json:"sent_per_second"`
	Status     map[int]int64 `json:"status"`
	Errors     int64         `json:"transport_errors"`
	Accepted   int64         `json:"events_accepted"`
	Dropped    int64         `json:"events_dropped"`
	RetryAfter int64         `json:"429_with_retry_after"`
	// IngestLimited counts the 429s from the ingest key's own limit
	// (api_rate_limited), as opposed to the per-IP auth-failure limiter.
	IngestLimited int64   `json:"429_ingest_limit"`
	AcceptedRate  float64 `json:"accepted_batches_per_second"`
}

type flagsLoadQuotaRun struct {
	Limit          int64 `json:"month_limit"`
	SentToReach    int64 `json:"events_sent_to_reach_quota"`
	DroppedQuota   int64 `json:"events_dropped_for_quota"`
	MonthDropped   int64 `json:"month_dropped_after"`
	DroppedInStore int   `json:"dropped_events_exported"`
}

// scaleOut lets the app run its plan's most instances, so the reads come from
// many SDK clients at once. A plan with fewer keeps its own ceiling.
func (l *flagsLoad) scaleOut(t *testing.T) {
	res := l.j.tg.run(t, time.Minute, "app", "scale", l.j.app, "--max-concurrency", strconv.Itoa(flagsLoadInstances))
	if res.exit != 0 {
		t.Logf("app scale --max-concurrency %d: %s (the plan's ceiling applies)", flagsLoadInstances, res.problem())
	}
	// One instance absorbs the read rate on its own (prod load run
	// 2026-12-16: 43,318 reads, 1 instance), so keep several warm.
	// A plan with a lower instance ceiling (Hobby: 2) refuses the larger
	// number; warm as many as it allows, down to 2.
	for warm := flagsLoadWarm; warm >= 2; warm-- {
		res := l.j.tg.run(t, time.Minute, "app", "scale", l.j.app, "--min", strconv.Itoa(warm))
		if res.exit == 0 {
			break
		}
		t.Logf("app scale --min %d: %s (the plan's ceiling applies)", warm, res.problem())
	}
}

// runtimeReads drives /checkout from flagsLoadWorkers workers for
// flagsLoadReadFor and changes the rollout halfway.
func (l *flagsLoad) runtimeReads(t *testing.T) {
	j := l.j
	var (
		mu        sync.Mutex
		latencies []time.Duration
		status    = map[int]int64{}
		instances = map[string]time.Time{} // instance -> first response on the new version
		dropped   = map[string]int64{}     // instance -> its SDK's dropped events so far
		seen      = map[string]bool{}
		oldV      int64
		newV      atomic.Int64
		published atomic.Int64 // unix nanos of the change
		errs      atomic.Int64
		tracked   atomic.Int64
		requests  atomic.Int64
	)
	deadline := time.Now().Add(flagsLoadReadFor)
	var wg sync.WaitGroup
	for w := range flagsLoadWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; time.Now().Before(deadline); i++ {
				c := j.customers[(w+i)%len(j.customers)]
				r := j.call(c, "/checkout")
				requests.Add(1)
				if r.err != nil {
					errs.Add(1)
					continue
				}
				var doc struct {
					Instance      string `json:"instance"`
					ConfigVersion int64  `json:"config_version"`
					Tracked       bool   `json:"tracked"`
					Dropped       int64  `json:"dropped"`
				}
				_ = json.Unmarshal(r.body, &doc)
				if doc.Tracked {
					tracked.Add(1)
				}
				mu.Lock()
				status[r.status]++
				latencies = append(latencies, r.elapsed)
				if doc.Instance != "" {
					seen[doc.Instance] = true
					dropped[doc.Instance] = max(dropped[doc.Instance], doc.Dropped)
					if published.Load() == 0 && doc.ConfigVersion > oldV {
						oldV = doc.ConfigVersion
					}
					if nv := newV.Load(); nv != 0 && doc.ConfigVersion >= nv {
						if _, ok := instances[doc.Instance]; !ok {
							instances[doc.Instance] = time.Now()
						}
					}
				}
				mu.Unlock()
			}
		}()
	}
	time.Sleep(flagsLoadReadFor / 2)
	j.flag(t, "rollout", "set", "checkout", "50")
	published.Store(time.Now().UnixNano())
	newV.Store(l.flagVersion(t))
	wg.Wait()
	if newV.Load() <= oldV {
		t.Fatalf("configuration version after the rollout change is %d, not above the %d the instances served", newV.Load(), oldV)
	}

	pub := time.Unix(0, published.Load())
	res := &l.result.Reads
	res.Requests, res.Status, res.Errors, res.Tracked = requests.Load(), status, errs.Load(), tracked.Load()
	res.P50, res.P95, res.P99 = percentile(latencies, 50), percentile(latencies, 95), percentile(latencies, 99)
	res.P50MS, res.P95MS, res.P99MS = res.P50.Milliseconds(), res.P95.Milliseconds(), res.P99.Milliseconds()
	res.OldVersion, res.NewVersion = oldV, newV.Load()
	l.result.Instances = len(seen)
	for _, n := range dropped {
		res.SDKDropped += n
	}
	slowest := time.Duration(0)
	for inst := range seen {
		at, ok := instances[inst]
		if !ok || at.Sub(pub) > flagsLoadFreshness {
			res.StaleAfterBound++
			continue
		}
		slowest = max(slowest, at.Sub(pub))
	}
	res.SlowestFreshness = slowest.Round(time.Second).String()
	t.Logf("runtime reads: %d requests from %d instances, status %v, p95 %s, slowest instance to version %d: %s, SDK dropped %d of %d tracked",
		res.Requests, len(seen), status, res.P95, res.NewVersion, res.SlowestFreshness, res.SDKDropped, res.Tracked)
	// A dropped batch is lost for good (the SDK never retries), so more than
	// a sliver means delivery does not keep up with the load.
	if res.SDKDropped*100 > res.Tracked {
		t.Errorf("the SDKs dropped %d of %d tracked events (over 1%%)", res.SDKDropped, res.Tracked)
	}
	for code, n := range status {
		if code >= 500 {
			t.Errorf("%d /checkout requests answered %d", n, code)
		}
	}
	if res.Errors > 0 {
		t.Errorf("%d /checkout requests failed in transport", res.Errors)
	}
	if res.StaleAfterBound > 0 {
		t.Errorf("%d of %d instances did not serve configuration version %d within %s", res.StaleAfterBound, len(seen), res.NewVersion, flagsLoadFreshness)
	}
	if len(seen) < 2 {
		t.Errorf("the reads reached %d instance(s); the run needs several SDK clients at once", len(seen))
	}
}

// flagVersion is the environment's current configuration version.
func (l *flagsLoad) flagVersion(t *testing.T) int64 {
	t.Helper()
	doc := object(t, l.j.tg.ok(t, time.Minute, "--json", "flag", "get", "--project", l.j.project).stdout)
	return int64(num(doc, "version"))
}

// ingestBatch is one full POST /v1/events body of name, spread over the
// customers.
func (l *flagsLoad) ingestBatch(name string, seq int) []byte {
	events := make([]map[string]any, api.FlagEventsMaxBatch)
	for i := range events {
		c := l.j.customers[(seq+i)%len(l.j.customers)]
		events[i] = map[string]any{"name": name, "customer_id": c.tenant, "value": 1}
	}
	body, _ := json.Marshal(map[string]any{"events": events})
	return body
}

// pace sends batches of name at rate a second for d and counts the answers.
// last receives every 200 answer's body, in no particular order.
func (l *flagsLoad) pace(name string, rate int, d time.Duration, last func(api.FlagEventsResponse)) flagsLoadIngest {
	var (
		mu  sync.Mutex
		out = flagsLoadIngest{Status: map[int]int64{}}
		wg  sync.WaitGroup
		seq int
	)
	tick := time.NewTicker(time.Second / time.Duration(rate))
	defer tick.Stop()
	start := time.Now()
	for time.Since(start) < d {
		<-tick.C
		seq++
		body := l.ingestBatch(name, seq)
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := send(http.MethodPost, l.j.tg.api+"/v1/events", map[string]string{"Authorization": "Bearer " + l.key, "Content-Type": "application/json"}, body)
			mu.Lock()
			defer mu.Unlock()
			out.Batches++
			if r.err != nil {
				out.Errors++
				return
			}
			out.Status[r.status]++
			switch r.status {
			case http.StatusOK:
				var res api.FlagEventsResponse
				if json.Unmarshal(r.body, &res) == nil {
					out.Accepted += int64(res.Accepted)
					out.Dropped += int64(res.Dropped.Quota + res.Dropped.UnknownCustomer + res.Dropped.NameLimit + res.Dropped.Invalid)
					if last != nil {
						last(res)
					}
				}
			case http.StatusTooManyRequests:
				if r.header.Get("Retry-After") != "" {
					out.RetryAfter++
				}
				var p api.Problem
				if json.Unmarshal(r.body, &p) == nil && p.Code == api.CodeAPIRateLimited {
					out.IngestLimited++
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start).Seconds()
	out.RatePerSec = float64(out.Batches) / elapsed
	out.AcceptedRate = float64(out.Status[http.StatusOK]) / elapsed
	return out
}

func (l *flagsLoad) ingestAtLimit(t *testing.T) {
	// The key outlives this step: ingest_above_limit and quota_drops send
	// with it.
	l.key = l.j.ingestKeyUntil(t, l.t, "e2e-load")
	res := l.pace(flagsLoadEvent, int(api.AnalyticsIngestKeyRequestsPerSecond), flagsLoadIngestFor, nil)
	l.result.IngestAtLimit = res
	t.Logf("ingest at the limit: %+v", res)
	for code, n := range res.Status {
		if code >= 500 {
			t.Errorf("%d batches answered %d", n, code)
		}
	}
	if res.Errors > 0 {
		t.Errorf("%d batches failed in transport", res.Errors)
	}
	if res.Accepted == 0 {
		t.Fatalf("no event accepted at the ingest key's rate: %+v", res)
	}
}

func (l *flagsLoad) ingestAboveLimit(t *testing.T) {
	res := l.pace(flagsLoadEvent, flagsLoadAboveRate, flagsLoadAboveFor, nil)
	l.result.AboveLimit = res
	t.Logf("ingest above the limit: %+v", res)
	if res.Status[http.StatusTooManyRequests] == 0 {
		t.Errorf("no batch answered 429 at %d a second: %+v", flagsLoadAboveRate, res)
	}
	if res.RetryAfter != res.Status[http.StatusTooManyRequests] {
		t.Errorf("%d of %d 429 answers had Retry-After", res.RetryAfter, res.Status[http.StatusTooManyRequests])
	}
	// A valid key never answers 401, and every 429 is the key's own limit: a
	// 401 trips the per-IP auth-failure limiter, whose 429s would hide the
	// ingest limit (prod load run 2026-12-16).
	if n := res.Status[http.StatusUnauthorized]; n > 0 {
		t.Errorf("%d batches with a valid key answered 401", n)
	}
	if res.IngestLimited != res.Status[http.StatusTooManyRequests] {
		t.Errorf("%d of %d 429 answers came from the ingest key's limit (api_rate_limited)", res.IngestLimited, res.Status[http.StatusTooManyRequests])
	}
	for code, n := range res.Status {
		if code >= 500 {
			t.Errorf("%d batches answered %d", n, code)
		}
	}
}

// countsMatch compares, per event, what the API accepted with the event
// series and the export.
func (l *flagsLoad) countsMatch(t *testing.T) {
	want := map[string]int{
		flagsLoadEvent: int(l.result.IngestAtLimit.Accepted + l.result.AboveLimit.Accepted),
		// The SDKs' own drops are reported by runtime_reads; the series must
		// hold every event they delivered.
		flagsLoadTrackEvent: int(l.result.Reads.Tracked - l.result.Reads.SDKDropped),
	}
	l.result.Counts = map[string][3]int{}
	for name, accepted := range want {
		series := 0
		eventually(t, name+" series counts every accepted event", 10*time.Minute, 20*time.Second, func() (bool, string) {
			doc, problem := l.j.insight(t, "event", "list", name, "--from", "1d")
			if doc == nil {
				return false, problem
			}
			series = 0
			points, _ := field(doc, "points").([]any)
			for _, p := range points {
				series += int(num(p, "events"))
			}
			return series == accepted, fmt.Sprintf("series %d, accepted %d", series, accepted)
		})
		exported := l.exportCount(t, name)
		l.result.Counts[name] = [3]int{accepted, series, exported}
		if exported != accepted {
			t.Errorf("export of %s has %d events, the API accepted %d", name, exported, accepted)
		}
	}
}

// exportCount downloads the environment's events of name and counts them.
func (l *flagsLoad) exportCount(t *testing.T, name string) int {
	t.Helper()
	out := t.TempDir() + "/events.ndjson"
	res := l.j.tg.run(t, 10*time.Minute, "insight", "export", "--event", name, "--output", out, "--project", l.j.project)
	if res.exit != 0 {
		t.Fatalf("export %s: %s", name, res.problem())
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range b {
		if c == '\n' {
			n++
		}
	}
	return n
}

// quotaDrops fills the account's monthly quota, then sends one batch of a new
// event: all of it is dropped for the quota, counted, and never exported.
func (l *flagsLoad) quotaDrops(t *testing.T) {
	var month api.FlagEventsMonth
	var mu sync.Mutex
	keep := func(r api.FlagEventsResponse) {
		mu.Lock()
		defer mu.Unlock()
		if r.Month.Accepted >= month.Accepted {
			month = r.Month
		}
	}
	// The phase before may leave the key's limiter, or the per-IP one,
	// answering 429 for a while: wait it out before reading the quota.
	var probe flagsLoadIngest
	for deadline := time.Now().Add(90 * time.Second); ; {
		probe = l.pace(flagsLoadEvent, 1, time.Second, keep)
		if probe.Status[http.StatusOK] > 0 || probe.Status[http.StatusTooManyRequests] == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Second)
	}
	if probe.Status[http.StatusOK] == 0 {
		t.Fatalf("read the month's quota: %+v", probe)
	}
	left := month.Limit - month.Accepted
	if left > flagsLoadQuotaBudget {
		t.Skipf("%d events left of the %d monthly quota; quota_drops runs on an account with at most %d left (a Hobby account)",
			left, month.Limit, flagsLoadQuotaBudget)
	}
	run := &flagsLoadQuotaRun{Limit: month.Limit}
	l.result.Quota = run
	// Stay under one replica's rate, so every batch is answered.
	rate := int(api.AnalyticsIngestKeyRequestsPerSecond) / 2
	need := time.Duration(left/int64(api.FlagEventsMaxBatch)+int64(rate)) * time.Second / time.Duration(rate)
	fill := l.pace(flagsLoadEvent, rate, need, keep)
	run.SentToReach = fill.Accepted
	if month.Accepted < month.Limit {
		t.Fatalf("the quota is not reached after %d batches: month %+v", fill.Batches, month)
	}
	before := month.Dropped
	var over api.FlagEventsResponse
	r := send(http.MethodPost, l.j.tg.api+"/v1/events", map[string]string{"Authorization": "Bearer " + l.key, "Content-Type": "application/json"}, l.ingestBatch(flagsLoadDropEvent, 0))
	if r.status != http.StatusOK || json.Unmarshal(r.body, &over) != nil {
		t.Fatalf("POST /v1/events over the quota = %s", l.j.tg.redact(r.String()))
	}
	run.DroppedQuota, run.MonthDropped = int64(over.Dropped.Quota), over.Month.Dropped
	if over.Accepted != 0 || over.Dropped.Quota != api.FlagEventsMaxBatch {
		t.Errorf("over the quota: accepted %d, dropped for the quota %d; want 0 and %d", over.Accepted, over.Dropped.Quota, api.FlagEventsMaxBatch)
	}
	if over.Month.Dropped < before+int64(api.FlagEventsMaxBatch) {
		t.Errorf("month dropped %d after %d, want at least %d more", over.Month.Dropped, before, api.FlagEventsMaxBatch)
	}
	run.DroppedInStore = l.exportCount(t, flagsLoadDropEvent)
	if run.DroppedInStore != 0 {
		t.Errorf("%d events dropped for the quota were exported", run.DroppedInStore)
	}
}

func (l *flagsLoad) writeEvidence(t *testing.T) {
	out, err := json.MarshalIndent(l.result, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("flags and analytics load result:\n%s", out)
	if path := os.Getenv("GREGALE_E2E_FLAGS_LOAD_OUT"); path != "" {
		if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
