package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"testing"
	"time"
)

// dataAPIProbeRounds is how many sequential requests each probe kind sends.
const dataAPIProbeRounds = 100

// TestDataAPILatencyProbe measures where one Data API request's time goes
// on a deployed Gregale, one request at a time on one connection: a call the
// runtime refuses before the database (the edge, gateway and runtime path),
// a read and a write through PostgREST (adding the guest-to-database round
// trips), and the runtime's own request log for the same calls, whose
// database_timings carry PostgREST's transaction time. It is not a load test:
// nothing runs concurrently, and every resource is deleted after.
func TestDataAPILatencyProbe(t *testing.T) {
	if os.Getenv("GREGALE_E2E_DATA_API_PROBE") == "" {
		t.Skip("opt-in: set GREGALE_E2E_DATA_API_PROBE=1 to run the Data API latency probe (owner approval required on production)")
	}
	tg := needs(t, tierFull, true)
	j := &dataAPILoadJourney{
		api:    &dataAPIJourney{tg: tg, note: "latency probe " + tg.runID},
		issuer: &realtimeJourney{owner: t, tg: tg, slug: tg.app(t, "dprobe-iss")},
		client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 1, MaxConnsPerHost: 1, IdleConnTimeout: 60 * time.Second}},
	}
	j.api.app = tg.app(t, "dprobe")
	j.api.database = tg.slug("dprobe-db")
	evidence := map[string]any{"api": tg.api, "started": time.Now().UTC(), "rounds": dataAPIProbeRounds}
	t.Cleanup(func() { j.api.cleanupDatabase(t) })
	t.Cleanup(func() { j.api.cleanupAPI(t) })
	t.Cleanup(func() {
		out := os.Getenv("GREGALE_E2E_DATA_API_PROBE_OUT")
		if out == "" {
			out = filepath.Join(t.TempDir(), "data-api-latency-probe.json")
		}
		raw, _ := json.MarshalIndent(evidence, "", "  ")
		if err := os.WriteFile(out, raw, 0o644); err != nil {
			t.Errorf("write evidence: %v", err)
		}
		t.Logf("probe evidence: %s", raw)
	})
	s := newStory(t)
	s.step("data_api_enabled", j.api.enabled)
	s.step("deploy_issuer_app", j.issuer.deployIssuerApp)
	s.step("create_database", j.api.createDatabase)
	s.step("create_api", j.createAPI)
	s.check("health_before", func(t *testing.T) { evidence["health_before"] = j.healthy(t) })
	s.step("sequential_probe", func(t *testing.T) {
		token := j.issuer.signWith(t, j.issuer.signer, "probe-user")
		kinds := []struct {
			name string
			call func(i int) dataAPILoadCall
		}{
			// A malformed token is refused by the runtime before PostgREST.
			{"refused_before_database", func(int) dataAPILoadCall {
				return dataAPILoadCall{method: http.MethodGet, url: j.rest("load_public?select=id&limit=1"), header: map[string]string{"Authorization": "Bearer not-a-token"}, access: "user"}
			}},
			{"read", func(int) dataAPILoadCall {
				return j.userCall(token, http.MethodGet, "load_public?select=id,name&limit=20", nil)
			}},
			{"write", func(i int) dataAPILoadCall {
				return j.userCall(token, http.MethodPost, "load_notes", []byte(fmt.Sprintf(`{"body":"probe %d"}`, i)))
			}},
		}
		// Warm the connection and the instance first.
		for range 5 {
			j.send(j.userCall(token, http.MethodGet, "load_public?select=id&limit=1", nil))
		}
		results := map[string]any{}
		for _, kind := range kinds {
			var ms []float64
			statuses := map[string]int{}
			for i := range dataAPIProbeRounds {
				r := j.send(kind.call(i))
				statuses[strconv.Itoa(r.status)]++
				ms = append(ms, float64(r.elapsed.Microseconds())/1000)
				time.Sleep(50 * time.Millisecond)
			}
			results[kind.name] = map[string]any{"statuses": statuses, "client_ms": probeSummary(ms)}
		}
		evidence["client"] = results
		evidence["live_instances"] = liveInstances(t, tg, j.api.app)
	})
	s.check("runtime_request_log", func(t *testing.T) {
		// The runtime logs each request's total and PostgREST's phases.
		// Only requests that reach PostgREST carry database_timings: the
		// reads and the writes, in equal numbers. The limit covers them all,
		// so the summary is of both kinds together and is recorded as such.
		res := tg.run(t, 2*time.Minute, "logs", j.api.app, "--grep", "database_timings", "--since", "20m", "--limit", strconv.Itoa(4*dataAPIProbeRounds))
		if res.exit != 0 {
			t.Fatalf("logs (exit %d): %s", res.exit, res.problem())
		}
		total, transaction := probeLogDurations(string(res.stdout))
		evidence["runtime_log"] = map[string]any{"lines": len(total), "covers": "reads and writes together",
			"runtime_total_ms": probeSummary(total), "postgrest_transaction_ms": probeSummary(transaction)}
		if len(transaction) == 0 {
			t.Errorf("no request log line carried database_timings; output: %.2000s", string(res.stdout))
		}
	})
	s.step("data_api_delete", j.api.deleteAPI)
}

var (
	probeTransaction = regexp.MustCompile(`\\?"transaction\\?":\{\\?"duration_ms\\?":([0-9.]+)`)
	probeTotal       = regexp.MustCompile(`\\?"duration_ms\\?":([0-9.]+),\\?"outcome`)
)

// probeLogDurations reads the runtime request lines' total duration and
// PostgREST transaction phase from log output, escaped or not.
func probeLogDurations(out string) (total, transaction []float64) {
	for _, m := range probeTotal.FindAllStringSubmatch(out, -1) {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			total = append(total, v)
		}
	}
	for _, m := range probeTransaction.FindAllStringSubmatch(out, -1) {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			transaction = append(transaction, v)
		}
	}
	return total, transaction
}

func probeSummary(ms []float64) map[string]float64 {
	if len(ms) == 0 {
		return nil
	}
	s := append([]float64(nil), ms...)
	sort.Float64s(s)
	at := func(p float64) float64 { return s[min(len(s)-1, int(p*float64(len(s))))] }
	return map[string]float64{"n": float64(len(s)), "min": s[0], "p50": at(0.5), "p90": at(0.9), "p99": at(0.99), "max": s[len(s)-1]}
}
