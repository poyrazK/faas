package edgerules

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

func vs(value float64, labels ...string) promql.VectorSample {
	m := map[string]string{}
	for i := 0; i+1 < len(labels); i += 2 {
		m[labels[i]] = labels[i+1]
	}
	return promql.VectorSample{Labels: m, Value: value}
}

// statsEvents makes n sampled events from clients, cycling, over span, each
// client on its own /24 when spread, on paths per client.
func statsEvents(n, clients, pathsPerClient int, span time.Duration, end time.Time) []state.EdgeRuleEvent {
	out := make([]state.EdgeRuleEvent, n)
	for i := range n {
		c := i % clients
		out[i] = state.EdgeRuleEvent{
			ClientIP:   fmt.Sprintf("198.51.%d.%d", c, 10+c),
			Path:       fmt.Sprintf("/p%d", i%pathsPerClient),
			OccurredAt: end.Add(-span * time.Duration(i) / time.Duration(max(n-1, 1))),
		}
	}
	return out
}

// adr: 20261202210153 amendment 2 — the operator report: matches by rule and
// action, apps per rule, the top apps with slugs, exclusions and a hint
// from sampled events, retired rules after the stored ones, and the check's
// outcomes, skips and p95.
func TestBuildEmergencyStats(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	set := api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
		{ID: "GM-0001", Title: "Log4Shell", Reference: "CVE-2021-44228", Mode: api.EdgeWAFEmergencyModeObserve},
		{ID: "GM-0004", Title: "Next.js middleware bypass", Reference: "CVE-2025-29927", Mode: api.EdgeWAFEmergencyModeBlock},
	}}
	samples := EmergencyStatsSamples{Source: EmergencyStatsObserved, ByQuery: map[string][]promql.VectorSample{
		qEmergencyRuleAction: {vs(120.4, "rule", "GM-0001", "action", "observed"), vs(7, "rule", "GM-0004", "action", "blocked"),
			vs(3, "rule", "GM-0003", "action", "observed"), vs(2, "rule", "not-a-rule", "action", "observed")},
		qEmergencyRuleApp: {vs(100, "rule", "GM-0001", "app", "app-scan"), vs(20, "rule", "GM-0001", "app", "app-real"),
			vs(7, "rule", "GM-0004", "app", "app-next"), vs(3, "rule", "GM-0003", "app", "app-old")},
		qEmergencyRuleApps: {vs(2, "rule", "GM-0001"), vs(1, "rule", "GM-0004"), vs(1, "rule", "GM-0003")},
		qEmergencyChecks:   {vs(9000, "outcome", "clean"), vs(130, "outcome", "matched"), vs(4, "outcome", "skipped"), vs(1, "outcome", "error"), vs(6, "outcome", "refused")},
		qEmergencySkips:    {vs(3, "reason", "busy"), vs(1, "reason", "budget"), vs(6, "reason", "network_budget")},
		qEmergencyP95:      {vs(0.000412)},
	}}
	events := map[string][]state.EdgeRuleEvent{
		// One client on many paths: a scanner.
		"app-scan": statsEvents(40, 1, 12, time.Hour, now),
		// Many clients on many networks over hours, one path each.
		"app-real": statsEvents(20, 10, 1, 6*time.Hour, now),
		// Two clients within minutes.
		"app-next": statsEvents(7, 2, 1, 5*time.Minute, now),
	}
	var eventCalls []string
	in := EmergencyStatsInput{
		Now: now, Window: 24 * time.Hour, Samples: samples, Set: set, Version: 9,
		Lookup: func(appID string) (string, string, bool) {
			return strings.TrimPrefix(appID, "app-"), "acct-" + appID, appID != "app-old"
		},
		Excluded: func(appID, rule string) bool { return appID == "app-next" && rule == "GM-0004" },
		Events: func(appID, ruleUUID string, since time.Time) []state.EdgeRuleEvent {
			eventCalls = append(eventCalls, appID)
			if !since.Equal(now.Add(-24 * time.Hour)) {
				t.Errorf("events since %s", since)
			}
			if id, ok := api.EdgeWAFEmergencyRuleIDForUUID(ruleUUID); !ok || id == "" {
				t.Errorf("events read for rule uuid %s", ruleUUID)
			}
			return events[appID]
		},
	}
	got := BuildEmergencyStats(in)
	if got.Version != 9 || got.Source != EmergencyStatsObserved || got.Window != "24h0m0s" {
		t.Errorf("header = %+v", got)
	}
	wantChecks := api.ObsWAFEmergencyChecks{Clean: 9000, Matched: 130, Skipped: 4, Errors: 1, Refused: 6, SkippedBy: map[string]int64{"busy": 3, "budget": 1, "network_budget": 6}, P95Ms: 0.412}
	if fmt.Sprint(got.Checks) != fmt.Sprint(wantChecks) {
		t.Errorf("checks = %+v, want %+v", got.Checks, wantChecks)
	}
	var ids []string
	for _, r := range got.Rules {
		ids = append(ids, r.ID+"/"+r.Mode)
	}
	if strings.Join(ids, ",") != "GM-0001/observe,GM-0004/block,GM-0003/retired" {
		t.Fatalf("rules = %v", ids)
	}
	log4 := got.Rules[0]
	if log4.Observed != 120 || log4.Blocked != 0 || log4.Apps != 2 || len(log4.TopApps) != 2 {
		t.Fatalf("GM-0001 = %+v", log4)
	}
	if a := log4.TopApps[0]; a.AppID != "app-scan" || a.Slug != "scan" || a.AccountID != "acct-app-scan" || a.Matches != 100 ||
		a.Hint != api.EdgeWAFEmergencyHintLikelyAttack || a.Sampled != 40 || a.ScannerPercent != 100 {
		t.Errorf("scanner app = %+v", a)
	}
	if a := log4.TopApps[1]; a.AppID != "app-real" || a.Hint != api.EdgeWAFEmergencyHintPossibleFalsePositive || a.Clients != 10 || a.Networks != 10 || a.TopClientPercent != 10 {
		t.Errorf("real-traffic app = %+v", a)
	}
	next := got.Rules[1]
	if next.Blocked != 7 || len(next.TopApps) != 1 || !next.TopApps[0].Excluded || next.TopApps[0].Hint != api.EdgeWAFEmergencyHintReview {
		t.Errorf("GM-0004 = %+v", next)
	}
	old := got.Rules[2]
	if old.Observed != 3 || len(old.TopApps) != 1 || old.TopApps[0].Slug != "" || old.TopApps[0].Hint != api.EdgeWAFEmergencyHintNoEvents {
		t.Errorf("retired GM-0003 = %+v", old)
	}
	if len(eventCalls) != 4 {
		t.Errorf("read events for %v, want each listed app once", eventCalls)
	}
}

// adr: 20261202210153 amendment 2 — only the apps a rule matched most are
// listed and read; with nothing from Prometheus every stored rule is still
// listed, empty.
func TestBuildEmergencyStatsBounds(t *testing.T) {
	now := time.Now().UTC()
	var rows []promql.VectorSample
	for i := range api.ObsWAFEmergencyAppsPerRule + 3 {
		rows = append(rows, vs(float64(100-i), "rule", "GM-0001", "app", fmt.Sprintf("app-%02d", i)))
	}
	calls := 0
	got := BuildEmergencyStats(EmergencyStatsInput{
		Now: now, Window: time.Hour,
		Samples: EmergencyStatsSamples{Source: EmergencyStatsObserved, ByQuery: map[string][]promql.VectorSample{qEmergencyRuleApp: rows}},
		Set:     api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{{ID: "GM-0001", Mode: "observe"}, {ID: "GM-0002", Mode: "off"}}},
		Events:  func(string, string, time.Time) []state.EdgeRuleEvent { calls++; return nil },
	})
	if n := len(got.Rules[0].TopApps); n != api.ObsWAFEmergencyAppsPerRule || calls != n {
		t.Errorf("listed %d apps, read %d, want %d", n, calls, api.ObsWAFEmergencyAppsPerRule)
	}
	if got.Rules[0].TopApps[0].AppID != "app-00" || got.Rules[0].Apps != api.ObsWAFEmergencyAppsPerRule+3 {
		t.Errorf("rule = %+v", got.Rules[0])
	}

	empty := BuildEmergencyStats(EmergencyStatsInput{Now: now, Window: time.Hour, Samples: EmergencyStatsSamples{Source: EmergencyStatsNotConfigured},
		Set: api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{{ID: "GM-0001", Mode: "observe"}}}})
	if len(empty.Rules) != 1 || empty.Rules[0].TopApps == nil || empty.Checks.SkippedBy == nil || empty.Source != EmergencyStatsNotConfigured {
		t.Errorf("empty report = %+v", empty)
	}
}

type fakeStatsQuerier struct{ fail map[string]bool }

func (f fakeStatsQuerier) QueryVectorAt(_ context.Context, query string, _ time.Time) ([]promql.VectorSample, error) {
	for name, q := range EmergencyStatsQueries(time.Hour) {
		if q == query && f.fail[name] {
			return nil, errors.New("down")
		}
	}
	return []promql.VectorSample{vs(math.NaN())}, nil
}

// adr: 20261202210153 amendment 2 — the report says how much of Prometheus
// answered.
func TestReadEmergencyStatsSource(t *testing.T) {
	all := map[string]bool{}
	for name := range EmergencyStatsQueries(time.Hour) {
		all[name] = true
	}
	for want, fail := range map[string]map[string]bool{
		EmergencyStatsObserved:    nil,
		EmergencyStatsPartial:     {qEmergencyP95: true},
		EmergencyStatsUnavailable: all,
	} {
		got := readEmergencyStats(context.Background(), fakeStatsQuerier{fail}, time.Hour, time.Now())
		if got.Source != want {
			t.Errorf("source = %s (failed %v), want %s", got.Source, got.Failed, want)
		}
	}
	if got := ReadEmergencyStats(context.Background(), nil, time.Hour, time.Now()); got.Source != EmergencyStatsNotConfigured {
		t.Errorf("nil client source = %s", got.Source)
	}
}
