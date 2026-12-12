package journeys

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// scenarioTestManifest declares one passing and one failing real-VM
// scenario against the probe app, both in project.
func scenarioTestManifest(project, source string) string {
	return `version: 1
scenarios:
  smoke:
    project: ` + project + `
    source: ` + source + `
    timeout: 5m
    requests:
      - name: health
        method: GET
        path: /
        expect:
          status: 200
  smoke-fail:
    project: ` + project + `
    source: ` + source + `
    timeout: 5m
    requests:
      - name: health
        method: GET
        path: /
        expect:
          status: 201
`
}

// TestScenarioTests is `gregale test` against real VMs: a manifest
// validates offline, preflight reads the account's opt-in and developer
// slots, a passing scenario deploys into an expiring developer session and
// reports `passed`, a failing one reports the failed expectation, and both
// runs remove their sessions. An account that has not joined the scenario
// tests preview skips after preflight.
func TestScenarioTests(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	s := newStory(t)
	project := tg.slug("scnt")
	dir := t.TempDir()
	src := probeSource(t, "scenario-v1")
	manifest := filepath.Join(src, "gregale-test.yaml")
	if err := os.WriteFile(manifest, []byte(scenarioTestManifest(project, ".")), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The CLI destroys its sessions; this is the backstop if a step died
		// mid-run (the server lease would otherwise hold them for an hour).
		res := tg.run(t, time.Minute, "dev", "list")
		if res.exit != 0 {
			t.Logf("warning: could not list developer sessions to clean up: %s", res.problem())
			return
		}
		sessions, _ := field(object(t, res.stdout), "sessions").([]any)
		for _, session := range sessions {
			if str(session, "project") == project {
				tg.run(t, 3*time.Minute, "dev", "--name", project, "--app", str(session, "app"), "--stop", "--yes")
			}
		}
	})

	if !s.step("validate", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "test", "--validate", "--manifest", manifest)
	}) {
		return
	}
	if !s.step("preflight", func(t *testing.T) {
		res := tg.run(t, 2*time.Minute, "test", "--manifest", manifest, "--scenario", "smoke", "--profile", "warm", "--preflight")
		var preflight struct {
			Ready  bool `json:"ready"`
			Checks []struct {
				Name   string `json:"name"`
				Passed bool   `json:"passed"`
				Detail string `json:"detail"`
			} `json:"checks"`
		}
		if err := json.Unmarshal(res.stdout, &preflight); err != nil {
			t.Fatalf("preflight output is not JSON (exit %d): %v\n%s", res.exit, err, res.problem())
		}
		for _, check := range preflight.Checks {
			if check.Name == "scenario tests" && !check.Passed {
				t.Fatalf("scenario tests are off for the journey account (beta, ADR-20261208170000): %s", check.Detail)
			}
		}
		if !preflight.Ready || res.exit != 0 {
			t.Fatalf("preflight not ready (exit %d): %+v", res.exit, preflight.Checks)
		}
	}) {
		return
	}
	if !s.step("passing_run", func(t *testing.T) {
		start := time.Now()
		report := filepath.Join(dir, "report.json")
		res := tg.run(t, 15*time.Minute, "test", "--manifest", manifest, "--scenario", "smoke", "--profile", "warm", "--report", report)
		receipts := scenarioReceipts(t, res)
		if res.exit != 0 || len(receipts) != 1 || receipts[0].Status != "passed" {
			t.Fatalf("smoke run exit %d, receipts %+v: %s", res.exit, receipts, res.problem())
		}
		if r := receipts[0]; r.Engine != "real-vm" || r.Profile != "warm" || r.RunID == "" {
			t.Fatalf("receipt %+v, want a real-vm warm run with a run ID", r)
		}
		if _, err := os.Stat(report); err != nil {
			t.Fatalf("--report not written: %v", err)
		}
		t.Logf("metric scenario_test_warm_run_s=%.1f", time.Since(start).Seconds())
	}) {
		return
	}
	if !s.step("failing_run", func(t *testing.T) {
		res := tg.run(t, 15*time.Minute, "test", "--manifest", manifest, "--scenario", "smoke-fail", "--profile", "warm")
		receipts := scenarioReceipts(t, res)
		if res.exit == 0 || len(receipts) != 1 || receipts[0].Status != "failed" {
			t.Fatalf("failing run exit %d, receipts %+v, want one failed run and a non-zero exit", res.exit, receipts)
		}
		if !strings.Contains(receipts[0].Error, "expected status 201, received 200") {
			t.Fatalf("failure reason %q does not name the failed expectation", receipts[0].Error)
		}
	}) {
		return
	}
	s.step("sessions_removed", func(t *testing.T) {
		eventually(t, "no developer session left for the test project", 2*time.Minute, 5*time.Second, func() (bool, string) {
			if url := tg.devSessionURL(t, project); url != "" {
				return false, "still listed: " + url
			}
			return true, ""
		})
	})
}

type scenarioReceipt struct {
	Scenario string `json:"scenario"`
	Profile  string `json:"profile"`
	Engine   string `json:"engine"`
	RunID    string `json:"run_id"`
	Status   string `json:"status"`
	Error    string `json:"error"`
}

// scenarioReceipts reads the receipts `gregale --json test` prints.
func scenarioReceipts(t *testing.T, res cliResult) []scenarioReceipt {
	t.Helper()
	var receipts []scenarioReceipt
	if err := json.Unmarshal(res.stdout, &receipts); err != nil {
		t.Fatalf("test output is not a JSON receipt list (exit %d): %v\nstdout: %s\nstderr: %s",
			res.exit, err, tail(string(res.stdout), 2000), res.problem())
	}
	return receipts
}
