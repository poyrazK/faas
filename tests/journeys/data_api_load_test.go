package journeys

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The Data API beta load run (ADR-20261209125254): one opt-in run against a
// deployed Gregale, approved by the owner before it starts. It is not part of
// the regular suite: set GREGALE_E2E_DATA_API_LOAD=1 to run it, and
// GREGALE_E2E_DATA_API_LOAD_OUT to a file path to write the measurements
// (the evidence committed under docs/ops/evidence/).

// dataAPILoadRelease is the load run's single-app migration: signed-in users
// write and read their own notes, anyone reads the public table, server keys
// read everything, a function holds an engine connection for three seconds
// (pool pressure), and one summarises the bulk-imported table.
const dataAPILoadRelease = `import pg from 'pg'

const client = new pg.Client({ connectionString: process.env.MIGRATION_DATABASE_URL, connectionTimeoutMillis: 30000 })
await client.connect()
try {
  await client.query(` + "`" + `
    CREATE SCHEMA IF NOT EXISTS api;
    CREATE TABLE IF NOT EXISTS api.load_notes (
      id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
      subject text NOT NULL DEFAULT (current_setting('request.jwt.claims', true)::jsonb ->> 'sub'),
      body text NOT NULL
    );
    ALTER TABLE api.load_notes ENABLE ROW LEVEL SECURITY;
    DROP POLICY IF EXISTS own_notes ON api.load_notes;
    CREATE POLICY own_notes ON api.load_notes
      USING (subject = current_setting('request.jwt.claims', true)::jsonb ->> 'sub')
      WITH CHECK (subject = current_setting('request.jwt.claims', true)::jsonb ->> 'sub');
    DROP POLICY IF EXISTS servers_read_notes ON api.load_notes;
    CREATE POLICY servers_read_notes ON api.load_notes FOR SELECT
      USING ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') = 'server');
    CREATE TABLE IF NOT EXISTS api.load_public (id integer PRIMARY KEY, name text NOT NULL);
    ALTER TABLE api.load_public ENABLE ROW LEVEL SECURITY;
    DROP POLICY IF EXISTS anyone_reads ON api.load_public;
    CREATE POLICY anyone_reads ON api.load_public FOR SELECT
      USING ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') IN ('anonymous', 'user'));
    INSERT INTO api.load_public SELECT g, 'item ' || g FROM generate_series(1, 100) g ON CONFLICT DO NOTHING;
    CREATE TABLE IF NOT EXISTS api.load_import (id bigint PRIMARY KEY, name text NOT NULL, n integer NOT NULL);
    ALTER TABLE api.load_import ENABLE ROW LEVEL SECURITY;
    DROP POLICY IF EXISTS servers_read_import ON api.load_import;
    CREATE POLICY servers_read_import ON api.load_import FOR SELECT
      USING ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') = 'server');
    CREATE OR REPLACE FUNCTION api.load_pause() RETURNS integer
    LANGUAGE sql AS $$ SELECT pg_sleep(3); SELECT 1 $$;
    COMMENT ON FUNCTION api.load_pause() IS '@gregale:rpc';
    CREATE OR REPLACE FUNCTION api.load_import_summary() RETURNS text
    LANGUAGE sql STABLE AS $$ SELECT count(*) || ':' || coalesce(sum(n), 0) FROM api.load_import $$;
    COMMENT ON FUNCTION api.load_import_summary() IS '@gregale:rpc';
    -- Approved RPCs need an explicit EXECUTE grant to the API's login role,
    -- found as the starter's rpc:permissions tool finds it; without it
    -- PostgREST does not see them (load run 4 got 404 on every call).
    DO $grant$ DECLARE m text; r text; n int := 0; BEGIN
      m := substring(shobj_description((SELECT oid FROM pg_roles WHERE rolname = session_user), 'pg_authid')
        FROM '^gregale:credential:v1:([a-f0-9]{40}):migration$');
      FOR r IN SELECT rolname FROM pg_roles WHERE rolcanlogin
          AND shobj_description(oid, 'pg_authid') = 'gregale:credential:v1:' || m || ':data_api' LOOP
        EXECUTE format('GRANT EXECUTE ON FUNCTION api.load_pause(), api.load_import_summary() TO %I', r);
        n := n + 1;
      END LOOP;
      IF n = 0 THEN RAISE EXCEPTION 'no Data API login role to grant the load RPCs to'; END IF;
    END $grant$;` + "`" + `)
} finally {
  await client.end()
}
`

const (
	dataAPILoadRate      = 10 // DATA_API_RATE_LIMIT_PER_SECOND
	dataAPILoadBurst     = 20 // DATA_API_RATE_LIMIT_BURST
	dataAPILoadUsers     = 4
	dataAPILoadUserRate  = 8 // requests per second per user, under the limit
	dataAPILoadAnonRate  = 8 // anonymous requests per second, under the limit
	dataAPILoadSustained = 2 * time.Minute
	dataAPILoadOverRate  = 30
	dataAPILoadOverFor   = 30 * time.Second
	dataAPILoadPressure  = 24 // concurrent callers of the 3 s function
	dataAPILoadPressFor  = 60 * time.Second
	dataAPILoadRecovery  = 30 * time.Second
	dataAPILoadRows      = 1_000_000
	dataAPILoadRampFor   = 10 * time.Second // each step of the capacity ramp
)

// dataAPILoadJourney is the state TestDataAPILoad's steps share.
type dataAPILoadJourney struct {
	api       *dataAPIJourney
	issuer    *realtimeJourney // the probe app that is the users' OIDC issuer
	serverKey string
	client    *http.Client
	result    dataAPILoadResult
	expected  dataAPILoadUsage // what the API's usage report must show
	mu        sync.Mutex
	// sustainedWritten is the writes each user had accepted in the sustained phase.
	sustainedWritten map[string]int
}

// dataAPILoadUsage mirrors the usage report's request counters.
type dataAPILoadUsage struct {
	User      int64 `json:"user_requests"`
	Anonymous int64 `json:"anonymous_requests"`
	Server    int64 `json:"server_requests"`
	Rejected  int64 `json:"rejected_requests"`
	Errors    int64 `json:"error_requests"`
	Transport int64 `json:"transport_errors,omitempty"` // no HTTP status: not countable
	// AdmittedFailed counts failed answers that did not come from the
	// runtime's own refusal before admission (rate limit, overload). The
	// runtime counts such a request under its access kind as well as under
	// rejected or error, and the client cannot tell which kind it was given.
	AdmittedFailed int64 `json:"admitted_failed,omitempty"`
}

type dataAPILoadPhase struct {
	Requests      int            `json:"requests"`
	Seconds       float64        `json:"seconds"`
	Statuses      map[string]int `json:"statuses"`
	Codes         map[string]int `json:"codes,omitempty"`
	NoRetryAfter  int            `json:"refusals_without_retry_after"`
	P50Ms         int64          `json:"p50_ms"`
	P95Ms         int64          `json:"p95_ms"`
	P99Ms         int64          `json:"p99_ms"`
	LiveInstances int            `json:"live_instances_after"`
}

type dataAPILoadResult struct {
	API             string                      `json:"api"`
	Started         time.Time                   `json:"started"`
	Settings        map[string]int              `json:"settings"`
	Phases          map[string]dataAPILoadPhase `json:"phases"`
	WritesAccepted  int                         `json:"writes_accepted"`
	WritesStored    int                         `json:"writes_stored"`
	RateAdmitted    int                         `json:"rate_phase_admitted"`
	RateBound       int                         `json:"rate_phase_bound"`
	RecoverySeconds float64                     `json:"pool_recovery_seconds"`
	ImportRows      int                         `json:"import_rows"`
	ImportSeconds   float64                     `json:"import_seconds"`
	ImportSummary   string                      `json:"import_summary"`
	UsageExpected   dataAPILoadUsage            `json:"usage_expected"`
	UsageReported   map[string]any              `json:"usage_reported,omitempty"`
	HealthBefore    string                      `json:"health_before"`
	HealthAfter     string                      `json:"health_after"`
}

// dataAPILoadCall is one request the load sends, and the access kind the
// API's usage report counts it as when admitted.
type dataAPILoadCall struct {
	method, url string
	header      map[string]string
	body        []byte
	access      string // user, anonymous or server
}

// dataAPILoadTally collects one phase's responses.
type dataAPILoadTally struct {
	mu        sync.Mutex
	started   time.Time
	statuses  map[string]int
	codes     map[string]int
	noRetry   int
	latencies []time.Duration
	admitted  map[string]int // 2xx per access kind
	written   map[string]int // 201 writes per subject
}

func newDataAPILoadTally() *dataAPILoadTally {
	return &dataAPILoadTally{started: time.Now(), statuses: map[string]int{}, codes: map[string]int{}, admitted: map[string]int{}, written: map[string]int{}}
}

// TestDataAPILoad loads a Data API on a deployed Gregale and records the
// evidence the beta ADR asks for: sustained signed-in and anonymous traffic
// under the rate limit with no 5xx and every write stored; one user over the
// limit refused with 429 and Retry-After, never admitted past the bucket;
// the engine pool saturated by slow calls answering 503 with Retry-After and
// serving again once the pressure stops; a 1,000,000-row import that
// completes and sums right; and a usage report that matches the requests
// sent. The probe app is the users' OIDC issuer, as in TestRealtime.
func TestDataAPILoad(t *testing.T) {
	if os.Getenv("GREGALE_E2E_DATA_API_LOAD") == "" {
		t.Skip("opt-in: set GREGALE_E2E_DATA_API_LOAD=1 to run the Data API load journey (owner approval required on production)")
	}
	tg := needs(t, tierFull, true)
	j := &dataAPILoadJourney{
		api:    &dataAPIJourney{tg: tg, note: "load run " + tg.runID},
		issuer: &realtimeJourney{owner: t, tg: tg, slug: tg.app(t, "dload-iss")},
		client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 64, IdleConnTimeout: 30 * time.Second}},
	}
	j.api.app = tg.app(t, "dload")
	j.api.database = tg.slug("dload-db")
	j.result = dataAPILoadResult{API: tg.api, Started: time.Now().UTC(), Phases: map[string]dataAPILoadPhase{},
		Settings: map[string]int{"rate_per_second": dataAPILoadRate, "burst": dataAPILoadBurst}}
	t.Cleanup(func() { j.api.cleanupDatabase(t) })
	t.Cleanup(func() { j.api.cleanupAPI(t) })
	// Registered last, so it runs first: a failed phase still leaves evidence.
	t.Cleanup(func() { j.writeEvidence(t) })
	s := newStory(t)
	s.step("data_api_enabled", j.api.enabled)
	s.step("deploy_issuer_app", j.issuer.deployIssuerApp)
	s.step("create_database", j.api.createDatabase)
	s.step("create_api", j.createAPI)
	s.step("set_rate_limit", j.setRateLimit)
	s.check("health_before", func(t *testing.T) { j.result.HealthBefore = j.healthy(t) })
	s.step("sustained_mix_under_limit", j.sustained)
	s.step("writes_reconcile", j.writesReconcile)
	s.step("over_rate_limit", j.overRateLimit)
	s.step("pool_saturation_and_recovery", j.poolSaturation)
	s.step("bulk_import_1m_rows", j.bulkImport)
	s.check("usage_matches_requests", j.usageMatches)
	// After the usage check: the gateway may refuse what one instance cannot
	// take, and the API's own usage never sees those requests.
	s.check("capacity_batching_on", func(t *testing.T) { j.capacity(t, "on") })
	s.check("capacity_batching_off", func(t *testing.T) { j.capacity(t, "off") })
	s.check("health_after", func(t *testing.T) { j.result.HealthAfter = j.healthy(t) })
	s.step("data_api_delete", j.api.deleteAPI)
}

func (j *dataAPILoadJourney) createAPI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "migrations")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "release.mjs"), []byte(dataAPILoadRelease), 0o644); err != nil {
		t.Fatal(err)
	}
	j.api.tg.ok(t, 25*time.Minute, "data-api", "create", j.api.app, "--database", j.api.database,
		"--issuer", j.issuer.base, "--jwks-url", j.issuer.base+"/.well-known/jwks.json",
		"--audience", realtimeAudience, "--public-read", "api.load_public", "--migrations", dir)
	j.serverKey = str(object(t, j.api.tg.ok(t, 5*time.Minute, "data-api", "server-key", "create", j.api.app).stdout), "key")
	if j.serverKey == "" {
		t.Fatal("server-key create showed no key")
	}
	j.api.tg.addSensitive(j.serverKey)
}

// setRateLimit turns on the per-user and anonymous rate policy and restarts
// the API fresh so the runtime reads it.
func (j *dataAPILoadJourney) setRateLimit(t *testing.T) {
	// GREGALE_E2E_DATA_API_LOAD_POOL measures another engine pool (1-8) than
	// the default; the fresh restart below applies it with the rate policy.
	if pool := os.Getenv("GREGALE_E2E_DATA_API_LOAD_POOL"); pool != "" {
		n, err := strconv.Atoi(pool)
		if err != nil || n < 1 || n > 8 {
			t.Fatalf("GREGALE_E2E_DATA_API_LOAD_POOL=%q: want 1 to 8", pool)
		}
		j.api.tg.ok(t, 5*time.Minute, "data-api", "configure", j.api.app, "--pool", pool)
		j.result.Settings["pool"] = n
	}
	j.api.tg.ok(t, 2*time.Minute, "env", "set", "--app", j.api.app,
		"DATA_API_RATE_LIMIT_PER_SECOND="+strconv.Itoa(dataAPILoadRate), "DATA_API_RATE_LIMIT_BURST="+strconv.Itoa(dataAPILoadBurst))
	// A parked API has nothing to restart: its next wake boots with the
	// settings, and the health step that follows wakes it.
	res := j.api.tg.run(t, 12*time.Minute, "app", j.api.app, "restart", "--fresh", "--wait", "--timeout", "10m")
	if res.exit != 0 && !strings.Contains(res.problem(), "is parked") {
		t.Fatalf("app restart --fresh --wait (exit %d): %s", res.exit, res.problem())
	}
}

// healthy waits for data-api health to report healthy over the last minute.
func (j *dataAPILoadJourney) healthy(t *testing.T) string {
	var doc map[string]any
	eventually(t, "Data API "+j.api.app+" healthy", 5*time.Minute, 10*time.Second, func() (bool, string) {
		res, report := j.api.healthReport(t, "--since", "1m")
		if report == nil {
			return false, fmt.Sprintf("exit %d: %s", res.exit, res.problem())
		}
		doc = report
		// The engine pool the run measured is the one the runtime reports
		// (two, or four from 448 MiB, unless configured).
		if readiness, _ := field(doc, "readiness").(map[string]any); readiness != nil {
			if pool, _ := readiness["pool"].(map[string]any); pool != nil {
				if n, err := strconv.Atoi(str(pool, "capacity")); err == nil && n > 0 {
					j.result.Settings["pool"] = n
				}
			}
		}
		// An unknown connection budget alone (no capacity observer) is not
		// ill health (owner decision 2026-12-09); the report still lists it.
		ready := str(doc, "status") == "healthy" || (str(doc, "status") == "degraded" && (compact(field(doc, "current_findings")) == "[]" || compact(field(doc, "current_findings")) == "null") && compact(field(doc, "partial_reasons")) == `["connection_budget_unknown"]`)
		return ready, "report " + compact(doc)
	})
	return str(doc, "status")
}

func (j *dataAPILoadJourney) rest(path string) string {
	return j.api.tg.appURL(j.api.app) + "/rest/v1/" + path
}

func (j *dataAPILoadJourney) userCall(token, method, path string, body []byte) dataAPILoadCall {
	h := map[string]string{"Authorization": "Bearer " + token}
	if body != nil {
		h["Content-Type"] = "application/json"
		h["Prefer"] = "return=minimal"
	}
	return dataAPILoadCall{method: method, url: j.rest(path), header: h, body: body, access: "user"}
}

func (j *dataAPILoadJourney) serverCall(method, path string, header map[string]string, body []byte) dataAPILoadCall {
	h := map[string]string{"Authorization": "Bearer " + j.serverKey}
	for k, v := range header {
		h[k] = v
	}
	if body != nil {
		h["Content-Type"] = "application/json"
	}
	return dataAPILoadCall{method: method, url: j.rest(path), header: h, body: body, access: "server"}
}

// do sends one call, records it in the tally (when given) and in the usage
// the API must report, and returns the result.
func (j *dataAPILoadJourney) do(c dataAPILoadCall, tally *dataAPILoadTally, subject string) httpResult {
	r := j.send(c)
	status := r.status
	var code string
	if status >= 400 {
		var problem struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(r.body, &problem)
		code = problem.Code
	}
	j.mu.Lock()
	switch {
	case status == 0:
		j.expected.Transport++
	case status >= 400:
		if status >= 500 {
			j.expected.Errors++
		} else {
			j.expected.Rejected++
		}
		if code != "data_api_rate_limited" && code != "data_api_overloaded" {
			j.expected.AdmittedFailed++
		}
	default:
		switch c.access {
		case "user":
			j.expected.User++
		case "anonymous":
			j.expected.Anonymous++
		case "server":
			j.expected.Server++
		}
	}
	j.mu.Unlock()
	if tally == nil {
		return r
	}
	tally.mu.Lock()
	defer tally.mu.Unlock()
	tally.statuses[strconv.Itoa(status)]++
	if code != "" {
		tally.codes[code]++
	}
	if (status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable) && r.header.Get("Retry-After") == "" {
		tally.noRetry++
	}
	if status != 0 {
		tally.latencies = append(tally.latencies, r.elapsed)
	}
	if status >= 200 && status < 300 {
		tally.admitted[c.access]++
		if c.method == http.MethodPost && status == http.StatusCreated {
			tally.written[subject]++
		}
	}
	return r
}

// send is the harness's send on the load's own client, whose idle pool
// keeps up with the concurrency.
func (j *dataAPILoadJourney) send(c dataAPILoadCall) httpResult {
	var body *strings.Reader
	if c.body != nil {
		body = strings.NewReader(string(c.body))
	}
	var req *http.Request
	var err error
	if body != nil {
		req, err = http.NewRequest(c.method, c.url, body)
	} else {
		req, err = http.NewRequest(c.method, c.url, nil)
	}
	if err != nil {
		return httpResult{err: err}
	}
	req.Header.Set("User-Agent", "gregale-e2e-journeys")
	for k, v := range c.header {
		req.Header.Set(k, v)
	}
	start := time.Now()
	resp, err := j.client.Do(req)
	if err != nil {
		return httpResult{err: err, elapsed: time.Since(start)}
	}
	defer resp.Body.Close()
	var buf strings.Builder
	_, err = bufio.NewReader(resp.Body).WriteTo(&buf)
	return httpResult{status: resp.StatusCode, header: resp.Header, body: []byte(buf.String()), elapsed: time.Since(start), err: err}
}

// paced sends next() rate times a second for d, each on its own goroutine,
// so a slow answer does not slow the offered rate.
func paced(rate int, d time.Duration, next func(i int)) {
	var wg sync.WaitGroup
	tick := time.NewTicker(time.Second / time.Duration(rate))
	defer tick.Stop()
	deadline := time.After(d)
	for i := 0; ; i++ {
		select {
		case <-deadline:
			wg.Wait()
			return
		case <-tick.C:
			wg.Add(1)
			go func(i int) { defer wg.Done(); next(i) }(i)
		}
	}
}

func (j *dataAPILoadJourney) finish(t *testing.T, name string, tally *dataAPILoadTally) dataAPILoadPhase {
	t.Helper()
	tally.mu.Lock()
	phase := dataAPILoadPhase{Seconds: time.Since(tally.started).Seconds(), Statuses: tally.statuses, Codes: tally.codes, NoRetryAfter: tally.noRetry,
		P50Ms: percentile(tally.latencies, 50).Milliseconds(), P95Ms: percentile(tally.latencies, 95).Milliseconds(), P99Ms: percentile(tally.latencies, 99).Milliseconds()}
	for _, n := range tally.statuses {
		phase.Requests += n
	}
	tally.mu.Unlock()
	// Stored first: a failed instance count must not lose the measurements.
	j.result.Phases[name] = phase
	if res := j.api.tg.run(t, time.Minute, "app", "instances", j.api.app); res.exit == 0 {
		phase.LiveInstances = countLiveInstances(t, res.stdout)
		j.result.Phases[name] = phase
	} else {
		t.Logf("%s: live instances not counted (exit %d): %s", name, res.exit, res.problem())
	}
	t.Logf("%s: %d requests in %.0fs, statuses %v, codes %v, p50 %dms p95 %dms p99 %dms, %d live instance(s)",
		name, phase.Requests, phase.Seconds, phase.Statuses, phase.Codes, phase.P50Ms, phase.P95Ms, phase.P99Ms, phase.LiveInstances)
	return phase
}

func failedStatuses(phase dataAPILoadPhase, bad func(status int) bool) int {
	n := 0
	for s, count := range phase.Statuses {
		code, _ := strconv.Atoi(s)
		if bad(code) {
			n += count
		}
	}
	return n
}

// sustained runs four signed-in users at 8 requests a second each (a
// quarter of them writes) and anonymous readers at 8 a second for two
// minutes: all under the 10/s limit, so nothing may fail.
func (j *dataAPILoadJourney) sustained(t *testing.T) {
	// The health check does not block the run and a parked API wakes on its
	// first request, so wait for one served read before offering load: the
	// phase must measure the API, not the gateway's wake queue. Each attempt
	// is a request the usage report counts, so it goes through do.
	eventually(t, "Data API "+j.api.app+" serving before the load", 5*time.Minute, 2*time.Second, func() (bool, string) {
		r := j.do(dataAPILoadCall{method: http.MethodGet, url: j.rest("load_public?select=id&limit=1"), access: "anonymous"}, nil, "")
		return r.status == http.StatusOK, r.String()
	})
	tally := newDataAPILoadTally()
	var wg sync.WaitGroup
	for u := range dataAPILoadUsers {
		subject := fmt.Sprintf("load-user-%d", u)
		token := j.issuer.signWith(t, j.issuer.signer, subject)
		wg.Add(1)
		go func() {
			defer wg.Done()
			paced(dataAPILoadUserRate, dataAPILoadSustained, func(i int) {
				switch i % 4 {
				case 0:
					j.do(j.userCall(token, http.MethodPost, "load_notes", []byte(fmt.Sprintf(`{"body":"note %d"}`, i))), tally, subject)
				case 1:
					j.do(j.userCall(token, http.MethodGet, "load_notes?select=id,body&order=id.desc&limit=20", nil), tally, subject)
				default:
					j.do(j.userCall(token, http.MethodGet, "load_public?select=id,name&limit=20", nil), tally, subject)
				}
			})
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		paced(dataAPILoadAnonRate, dataAPILoadSustained, func(i int) {
			j.do(dataAPILoadCall{method: http.MethodGet, url: j.rest(fmt.Sprintf("load_public?select=id,name&id=gte.%d&limit=20", i%80)), access: "anonymous"}, tally, "")
		})
	}()
	wg.Wait()
	phase := j.finish(t, "sustained", tally)
	tally.mu.Lock()
	for _, n := range tally.written {
		j.result.WritesAccepted += n
	}
	written := tally.written
	tally.mu.Unlock()
	j.sustainedWritten = written
	if n := failedStatuses(phase, func(s int) bool { return s >= 500 || s == 0 }); n > 0 {
		t.Fatalf("%d requests under the rate limit failed with 5xx or no response: %v", n, phase.Statuses)
	}
	if n := failedStatuses(phase, func(s int) bool { return s >= 400 }); n > 0 {
		t.Errorf("%d requests under the rate limit were refused: %v %v", n, phase.Statuses, phase.Codes)
	}
}

// writesReconcile counts each user's stored notes with the server key:
// every accepted write is stored, and nothing else is.
func (j *dataAPILoadJourney) writesReconcile(t *testing.T) {
	for subject, want := range j.sustainedWritten {
		r := j.do(j.serverCall(http.MethodHead, "load_notes?subject=eq."+subject, map[string]string{"Prefer": "count=exact"}, nil), nil, "")
		got := -1
		if cr := r.header.Get("Content-Range"); r.status < 300 && strings.Contains(cr, "/") {
			got, _ = strconv.Atoi(cr[strings.LastIndex(cr, "/")+1:])
		}
		j.result.WritesStored += max(got, 0)
		if got != want {
			t.Errorf("%s: %d writes accepted, %d stored (%s)", subject, want, got, r)
		}
	}
}

// overRateLimit sends one user's requests at three times the limit for 30
// seconds: the excess is refused with 429 and Retry-After, and no more is
// admitted than the bucket allows (per live instance).
func (j *dataAPILoadJourney) overRateLimit(t *testing.T) {
	subject := "load-burst"
	token := j.issuer.signWith(t, j.issuer.signer, subject)
	tally := newDataAPILoadTally()
	paced(dataAPILoadOverRate, dataAPILoadOverFor, func(int) {
		j.do(j.userCall(token, http.MethodGet, "load_public?select=id&limit=5", nil), tally, subject)
	})
	phase := j.finish(t, "over_rate_limit", tally)
	instances := max(phase.LiveInstances, 1)
	tally.mu.Lock()
	j.result.RateAdmitted = tally.admitted["user"]
	tally.mu.Unlock()
	j.result.RateBound = (dataAPILoadBurst + dataAPILoadRate*int(phase.Seconds+1)) * instances
	if n := failedStatuses(phase, func(s int) bool { return s >= 500 || s == 0 }); n > 0 {
		t.Errorf("%d requests over the rate limit failed with 5xx or no response: %v", n, phase.Statuses)
	}
	if phase.Statuses["429"] == 0 || phase.Codes["data_api_rate_limited"] != phase.Statuses["429"] {
		t.Errorf("over the limit: statuses %v codes %v, want 429 data_api_rate_limited", phase.Statuses, phase.Codes)
	}
	if phase.NoRetryAfter > 0 {
		t.Errorf("%d refusals had no Retry-After", phase.NoRetryAfter)
	}
	if j.result.RateAdmitted > j.result.RateBound {
		t.Errorf("admitted %d requests over the limit, the bucket allows at most %d", j.result.RateAdmitted, j.result.RateBound)
	}
}

// poolSaturation keeps 24 users calling a function that holds an engine
// connection for three seconds. The engine pool plus the queue overflows,
// so the API answers 503 data_api_overloaded with Retry-After; once the
// pressure stops, an ordinary read is served again within 30 seconds.
func (j *dataAPILoadJourney) poolSaturation(t *testing.T) {
	tally := newDataAPILoadTally()
	ctx, cancel := context.WithTimeout(context.Background(), dataAPILoadPressFor)
	defer cancel()
	var wg sync.WaitGroup
	for u := range dataAPILoadPressure {
		subject := fmt.Sprintf("load-press-%d", u)
		token := j.issuer.signWith(t, j.issuer.signer, subject)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				r := j.do(j.userCall(token, http.MethodPost, "rpc/load_pause", []byte(`{}`)), tally, subject)
				// A refused caller waits as it is told to before it calls
				// again, so the pressure stays at 24 callers.
				if r.status == 0 || r.status == http.StatusServiceUnavailable || r.status == http.StatusTooManyRequests {
					wait := time.Second
					if n, err := strconv.Atoi(r.header.Get("Retry-After")); err == nil && n > 1 {
						wait = time.Duration(min(n, 5)) * time.Second
					}
					select {
					case <-ctx.Done():
					case <-time.After(wait):
					}
				}
			}
		}()
	}
	wg.Wait()
	// Recovery is timed straight away, before the phase's own CLI call.
	stopped := time.Now()
	recoveryToken := j.issuer.signWith(t, j.issuer.signer, "load-recovery")
	recovered, last := false, httpResult{}
	for !recovered && time.Since(stopped) <= dataAPILoadRecovery {
		last = j.do(j.userCall(recoveryToken, http.MethodGet, "load_public?select=id&limit=1", nil), nil, "load-recovery")
		if recovered = last.status == http.StatusOK; recovered {
			j.result.RecoverySeconds = time.Since(stopped).Seconds()
			t.Logf("served again %.1fs after the pressure stopped", j.result.RecoverySeconds)
		} else {
			time.Sleep(time.Second)
		}
	}
	phase := j.finish(t, "pool_saturation", tally)
	if phase.Codes["data_api_overloaded"] == 0 {
		t.Errorf("no 503 data_api_overloaded under pool pressure: %v %v", phase.Statuses, phase.Codes)
	}
	if other := failedStatuses(phase, func(s int) bool { return s == 0 || (s >= 500 && s != http.StatusServiceUnavailable) }); other > 0 {
		t.Errorf("%d calls failed other than 503: %v", other, phase.Statuses)
	}
	if phase.Statuses["503"] != phase.Codes["data_api_overloaded"] {
		t.Errorf("503s %d, of which data_api_overloaded %d", phase.Statuses["503"], phase.Codes["data_api_overloaded"])
	}
	if phase.NoRetryAfter > 0 {
		t.Errorf("%d refusals had no Retry-After", phase.NoRetryAfter)
	}
	if !recovered {
		t.Fatalf("not serving %s after the pressure stopped: %s", dataAPILoadRecovery, last)
	}
}

// capacity measures what one instance serves: closed-loop readers, more of
// them every ten seconds, with engine batching (ADR-20261220183129) on or
// off. It records the numbers and fails only when requests fail in a way
// that overload does not explain. Each caller alternates two users, so the
// per-user rate limit does not decide the result.
func (j *dataAPILoadJourney) capacity(t *testing.T, batching string) {
	if batching == "off" {
		j.api.tg.ok(t, 12*time.Minute, "data-api", "configure", j.api.app, "--engine-batching", "off")
	}
	j.healthy(t)
	j.batchingState(t, batching)
	for _, callers := range []int{4, 8, 16, 32} {
		tokens := make([]string, 2*callers)
		for i := range tokens {
			tokens[i] = j.issuer.signWith(t, j.issuer.signer, fmt.Sprintf("load-ramp-%d", i))
		}
		tally := newDataAPILoadTally()
		stop := time.Now().Add(dataAPILoadRampFor)
		var wg sync.WaitGroup
		for c := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; time.Now().Before(stop); i++ {
					r := j.do(j.userCall(tokens[2*c+i%2], http.MethodGet, "load_public?select=id&limit=1", nil), tally, "load-ramp")
					if r.status != http.StatusOK {
						time.Sleep(250 * time.Millisecond)
					}
				}
			}()
		}
		wg.Wait()
		phase := j.finish(t, fmt.Sprintf("capacity_batching_%s_%d_callers", batching, callers), tally)
		t.Logf("batching %s, %d callers: %.1f served a second", batching, callers, float64(phase.Statuses["200"])/phase.Seconds)
		if phase.LiveInstances > 1 {
			t.Errorf("%d callers: %d instances served, so this is not what one instance serves", callers, phase.LiveInstances)
		}
		if phase.Statuses["200"] == 0 {
			t.Errorf("%d callers: nothing served: %v %v", callers, phase.Statuses, phase.Codes)
		}
		if other := failedStatuses(phase, func(s int) bool {
			return s == 0 || (s >= 400 && s != http.StatusServiceUnavailable && s != http.StatusTooManyRequests)
		}); other > 0 {
			t.Errorf("%d callers: %d calls failed other than 429 or 503: %v %v", callers, other, phase.Statuses, phase.Codes)
		}
	}
}

// batchingState waits until the runtime itself reports the state the ramp is
// about to be recorded under.
func (j *dataAPILoadJourney) batchingState(t *testing.T, want string) {
	t.Helper()
	eventually(t, "engine batching "+want, 2*time.Minute, 5*time.Second, func() (bool, string) {
		res, report := j.api.healthReport(t, "--since", "1m")
		if report == nil || field(report, "readiness") == nil {
			return false, fmt.Sprintf("no readiness, exit %d: %s", res.exit, res.problem())
		}
		state := str(report, "readiness.engine_batching.state")
		return state == want, fmt.Sprintf("the runtime reports %q", state)
	})
}

// bulkImport writes a 1,000,000-row CSV, imports it with data-api import and
// checks the count and the sum through a server-key RPC.
func (j *dataAPILoadJourney) bulkImport(t *testing.T) {
	file := filepath.Join(t.TempDir(), "load_import.csv")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	_, _ = w.WriteString("id,name,n\n")
	var sum int64
	for id := 1; id <= dataAPILoadRows; id++ {
		n := id % 1000
		sum += int64(n)
		_, _ = fmt.Fprintf(w, "%d,row %d,%d\n", id, id, n)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	doc := object(t, j.api.tg.ok(t, 45*time.Minute, "data-api", "import", j.api.app, "api.load_import", file).stdout)
	j.result.ImportSeconds = time.Since(start).Seconds()
	j.result.ImportRows, _ = strconv.Atoi(str(doc, "rows"))
	t.Logf("imported %d rows in %.0fs", j.result.ImportRows, j.result.ImportSeconds)
	if j.result.ImportRows != dataAPILoadRows || str(doc, "complete") != "true" {
		t.Fatalf("import receipt = %s, want %d rows, complete", compact(doc), dataAPILoadRows)
	}
	r := j.do(j.serverCall(http.MethodPost, "rpc/load_import_summary", nil, []byte(`{}`)), nil, "")
	var summary string
	if r.status != http.StatusOK || json.Unmarshal(r.body, &summary) != nil {
		t.Fatalf("load_import_summary: %s", r)
	}
	j.result.ImportSummary = summary
	if want := fmt.Sprintf("%d:%d", dataAPILoadRows, sum); summary != want {
		t.Errorf("imported table summary %q, want %q", summary, want)
	}
}

// usageMatches waits for the API's usage report to show exactly the
// requests the run sent, per kind.
func (j *dataAPILoadJourney) usageMatches(t *testing.T) {
	j.mu.Lock()
	want := j.expected
	j.mu.Unlock()
	j.result.UsageExpected = want
	var totals map[string]any
	eventually(t, "usage report matching the requests sent", 20*time.Minute, 30*time.Second, func() (bool, string) {
		res := j.api.tg.run(t, time.Minute, "data-api", "usage", j.api.app, "--since", "24h")
		if res.exit != 0 {
			return false, res.problem()
		}
		totals, _ = field(object(t, res.stdout), "totals").(map[string]any)
		ok := true
		for key, n := range map[string]int64{"user_requests": want.User, "anonymous_requests": want.Anonymous, "server_requests": want.Server,
			"rejected_requests": want.Rejected, "error_requests": want.Errors} {
			got, _ := strconv.ParseInt(str(totals, key), 10, 64)
			// An admitted request that failed is also counted under its
			// access kind, so those counters may run higher by that many.
			over := want.Transport
			if key != "rejected_requests" && key != "error_requests" {
				over += want.AdmittedFailed
			}
			if diff := got - n; diff < -want.Transport || diff > over {
				ok = false
			}
		}
		// Kept on every poll: a mismatch must be in the evidence too.
		j.result.UsageReported = totals
		return ok, fmt.Sprintf("reported %s, sent %+v", compact(totals), want)
	})
}

func (j *dataAPILoadJourney) writeEvidence(t *testing.T) {
	out, err := json.MarshalIndent(j.result, "", "  ")
	if err != nil {
		t.Error(err)
		return
	}
	t.Logf("data api load result:\n%s", out)
	if path := os.Getenv("GREGALE_E2E_DATA_API_LOAD_OUT"); path != "" {
		if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
			t.Error(err)
		}
	}
}
