package main

// adr: 20261202210153 amendment 2 — gregalectl waf-emergency stats prints
// each rule's matches and its top apps' hints, and filters to one rule.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func wafEmergencyStatsFixture() api.ObsWAFEmergencyResponse {
	return api.ObsWAFEmergencyResponse{
		Window: "24h0m0s", Source: "observed", Version: 7,
		Checks: api.ObsWAFEmergencyChecks{Clean: 900, Matched: 12, Skipped: 2, Refused: 5, SkippedBy: map[string]int64{"busy": 2, "network_budget": 5}, P95Ms: 0.41},
		Rules: []api.ObsWAFEmergencyRuleStat{
			{ID: "GM-0001", Title: "Log4Shell JNDI lookup", Mode: "observe", Observed: 10, Apps: 1, TopApps: []api.ObsWAFEmergencyAppStat{
				{AppID: "a1", Slug: "shop", Matches: 10, Hint: api.EdgeWAFEmergencyHintLikelyAttack, HintReason: "scanners"},
			}},
			{ID: "GM-0004", Title: "Next.js middleware bypass", Mode: "block", Blocked: 2, Apps: 1, TopApps: []api.ObsWAFEmergencyAppStat{
				{AppID: "a2", Slug: "blog", Matches: 2, Excluded: true, Hint: api.EdgeWAFEmergencyHintPossibleFalsePositive, HintReason: "many clients"},
			}},
		},
	}
}

func wafEmergencyStatsAPID(t *testing.T) *[]*http.Request {
	t.Helper()
	var seen []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r)
		_ = json.NewEncoder(w).Encode(wafEmergencyStatsFixture())
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_APID_URL", srv.URL)
	t.Setenv("FAAS_ADMIN_TOKEN", "admin")
	return &seen
}

func TestCmdWAFEmergencyStats(t *testing.T) {
	out, stderr := obsBundleTestStreams(t)
	seen := wafEmergencyStatsAPID(t)
	if code := cmdWAFEmergencyDispatch([]string{"stats", "--window", "6h"}); code != 0 {
		t.Fatalf("code %d: %s", code, stderr)
	}
	r := (*seen)[0]
	if r.URL.Path != "/v1/admin/obs/waf-emergency" || r.URL.Query().Get("window") != "6h0m0s" || r.Header.Get("Authorization") != "Bearer admin" {
		t.Fatalf("request %s %v", r.URL, r.Header)
	}
	for _, want := range []string{"version=7", "p95=0.410ms", "skipped_busy=2", "refused=5", "skipped_network_budget=5", "GM-0001", "GM-0004 top apps",
		"blog", api.EdgeWAFEmergencyHintPossibleFalsePositive, "true"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	out.Reset()
	jsonOutput = true // the global --json flag
	if code := cmdWAFEmergencyDispatch([]string{"stats", "--id", "GM-0004"}); code != 0 {
		t.Fatalf("json code %d: %s", code, stderr)
	}
	var got api.ObsWAFEmergencyResponse
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(got.Rules) != 1 || got.Rules[0].ID != "GM-0004" {
		t.Errorf("--id kept %+v", got.Rules)
	}
}

func TestCmdWAFEmergencyStatsUsage(t *testing.T) {
	_, _ = obsBundleTestStreams(t)
	for _, args := range [][]string{{"stats", "--window", "1m"}, {"stats", "--window", "200h"}, {"stats", "--id", "GM-1"}, {"stats", "extra"}} {
		if code := cmdWAFEmergencyDispatch(args); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
}
