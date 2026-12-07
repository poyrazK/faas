package promql

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestCacheRefreshWakeIncreaseAcrossGatewayRestart(t *testing.T) {
	query := CacheRefreshWakeIncrease("app", "rule", "1h", time.Unix(900, 0))
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="node"}'
    values: '1x75'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",app="app",rule="rule",instance="node",outcome="automatic_refresh_wake",cache_activity_generation="before"}'
    values: '_x69 3 3 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",app="app",rule="rule",instance="node",cache_activity_generation="before"}'
    values: '_x69 4200 4200 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",app="app",rule="rule",instance="node",outcome="automatic_refresh_wake",cache_activity_generation="after"}'
    values: '_x71 1x3'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",app="app",rule="rule",instance="node",cache_activity_generation="after"}'
    values: '_x71 4320x3'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="old-node",outcome="automatic_refresh_wake"}'
    values: '0x44 1x30'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="legacy",outcome="refresh_wake"}'
    values: '0x44 8x30'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="publisher",outcome="publication_wake"}'
    values: '0x44 8x30'
  promql_expr_test:
  - expr: 'round(sum by (instance) (%s))'
    eval_time: 75m
    exp_samples:
    - labels: '{instance="node"}'
      value: 4
    - labels: '{instance="old-node"}'
      value: 1
`, query)
	testCacheActivityPromQL(t, fixture)
}

func testCacheActivityPromQL(t *testing.T, fixture string) {
	t.Helper()
	promtool, err := exec.LookPath("promtool")
	if err != nil {
		t.Skip("promtool is not installed")
	}
	path := filepath.Join(t.TempDir(), "cache-refresh.yml")
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), promtool, "test", "rules", path).CombinedOutput(); err != nil {
		t.Fatalf("promtool: %v\n%s", err, out)
	}
}

func TestCacheActivityIncreaseCountsRequestWakeReasonsAndRecreatedCounters(t *testing.T) {
	activity := CacheActivityIncrease("app", "1h", time.Unix(900, 0))
	wakes := CacheRefreshWakeIncrease("app", "rule", "24h", time.Unix(600, 0))
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local"}'
    values: '1x1450'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="local",app="app",rule="rule",outcome="route_wake",cache_activity_generation="before"}'
    values: '_x59 1x15'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="local",app="app",rule="rule",outcome="route_wake_missing",cache_activity_generation="before"}'
    values: '_x59 1x15'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="local",app="app",rule="rule",cache_activity_generation="before"}'
    values: '_x59 3600x15'
  promql_expr_test:
  - expr: 'sum by (rule, outcome) (%s)'
    eval_time: 75m
    exp_samples:
    - labels: '{rule="rule",outcome="route_wake"}'
      value: 1
    - labels: '{rule="rule",outcome="route_wake_missing"}'
      value: 1
- interval: 1m
  input_series:
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local"}'
    values: '1x1450'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="local",app="app",rule="rule",outcome="automatic_refresh_wake",cache_activity_generation="before"}'
    values: '_x19 1x60 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="local",app="app",rule="rule",cache_activity_generation="before"}'
    values: '_x19 1200x60 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="local",app="app",rule="rule",outcome="automatic_refresh_wake",cache_activity_generation="after"}'
    values: '_x119 1x60 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="local",app="app",rule="rule",cache_activity_generation="after"}'
    values: '_x119 7200x60 stale'
  promql_expr_test:
  - expr: 'sum(%s)'
    eval_time: 1450m
    exp_samples:
    - labels: '{}'
      value: 2
`, activity, wakes)
	testCacheActivityPromQL(t, fixture)
}

func TestCacheRefreshWakeAlertRequiresGatewayScrapeCoverage(t *testing.T) {
	queryAt := func(minute int64) string {
		return CacheRefreshWakeAlertQuery("app", "rule", "1h", time.Unix((minute-60)*60, 0))
	}
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="healthy",app="app",rule="rule",outcome="automatic_refresh_wake",cache_activity_generation="a"}'
    values: '0x180'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="offline",app="app",rule="rule",outcome="automatic_refresh_wake",cache_activity_generation="b"}'
    values: '_ 0x8 1x50 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="offline",app="app",rule="rule",cache_activity_generation="b"}'
    values: '_ 60x59 stale'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="healthy"}'
    values: '1x180'
  - series: 'up{job="gatewayd-internal",instance="healthy"}'
    values: '1x180'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="offline"}'
    values: '1x60 stale _x117 1x1'
  - series: 'up{job="gatewayd-internal",instance="offline"}'
    values: '1x60 0x59 stale _x57 1x1'
  - series: 'up{job="gatewayd",instance="local"}'
    values: '1x180'
  - series: 'faas_compute_metrics_discovery_targets:by_job{job="gatewayd-internal"}'
    values: '2x129 stale _x48 2'
  - series: 'faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"}'
    values: '1x60 0.5x68 stale _x48 1'
  - series: 'faas_cache_activity_discovery_gap'
    values: '0x180'
  promql_expr_test:
  - expr: 'round(%s)'
    eval_time: 60m
    exp_samples:
    - labels: '{}'
      value: 1
  - expr: '%s'
    eval_time: 120m
    exp_samples: []
  - expr: '%s'
    eval_time: 125m
    exp_samples: []
  - expr: '%s'
    eval_time: 150m
    exp_samples: []
  - expr: '%s'
    eval_time: 180m
    exp_samples:
    - labels: '{}'
      value: 0
- interval: 1m
  input_series:
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="127.0.0.1:9090",gateway_topology="single-box",app="app",rule="rule",outcome="automatic_refresh_wake"}'
    values: '0x15 1x44 stale'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="127.0.0.1:9090",gateway_topology="single-box"}'
    values: '1x60 stale'
  - series: 'up{job="gatewayd-internal",instance="127.0.0.1:9090",gateway_topology="single-box"}'
    values: '1x60 stale'
  - series: 'up{job="gatewayd",instance="127.0.0.1:9092"}'
    values: '1x70'
  promql_expr_test:
  - expr: 'round(%s)'
    eval_time: 60m
    exp_samples:
    - labels: '{}'
      value: 1
  - expr: '%s'
    eval_time: 65m
    exp_samples: []
`, queryAt(60), queryAt(120), queryAt(125), queryAt(150), queryAt(180), queryAt(60), queryAt(65))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheRefreshWakeAlertRequiresAutomaticWakeTelemetry(t *testing.T) {
	queryAt := func(minute int64) string {
		return CacheRefreshWakeAlertQuery("app", "rule", "1h", time.Unix((minute-60)*60, 0))
	}
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="upgraded"}'
    values: '1x130'
  - series: 'up{job="gatewayd-internal",instance="legacy"}'
    values: '1x130'
  - series: 'faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"}'
    values: '1x130'
  - series: 'faas_cache_activity_discovery_gap'
    values: '0x130'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="upgraded",app="app",rule="rule",outcome="automatic_refresh_wake"}'
    values: '0x130'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="legacy",app="app",rule="rule",outcome="refresh_wake"}'
    values: '0x20 4x39 stale'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="upgraded"}'
    values: '1x130'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd",instance="legacy"}'
    values: '1x130'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="legacy"}'
    values: '_x65 1x65'
  promql_expr_test:
  - expr: '%s'
    eval_time: 60m
    exp_samples: []
  - expr: '%s'
    eval_time: 70m
    exp_samples: []
  - expr: '%s'
    eval_time: 130m
    exp_samples:
    - labels: '{}'
      value: 0
`, queryAt(60), queryAt(70), queryAt(130))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheActivityQueryDistinguishesEmptyAndIncompleteTelemetry(t *testing.T) {
	query := CacheActivityQuery("app", "1h", time.Unix(0, 0))
	quiet := CacheActivityQuery("quiet", "1h", time.Unix(0, 0))
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="healthy"}'
    values: '1x60'
  - series: 'up{job="gatewayd-internal",instance="unreachable"}'
    values: '1x30 0x29'
  - series: 'faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"}'
    values: '1x30 0.5x29'
  - series: 'faas_cache_activity_discovery_gap'
    values: '0x60'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="healthy"}'
    values: '1x60'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="unreachable"}'
    values: '1x30 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="healthy",app="app",rule="rule",outcome="automatic_refresh_wake"}'
    values: '0x60'
  promql_expr_test:
  - expr: '%s'
    eval_time: 20m
    exp_samples:
    - labels: '{outcome="automatic_refresh_wake",rule="rule"}'
      value: 0
  - expr: '%s'
    eval_time: 20m
    exp_samples:
    - labels: '{}'
      value: 0
  - expr: '%s'
    eval_time: 60m
    exp_samples: []
  - expr: '%s'
    eval_time: 60m
    exp_samples: []
`, query, quiet, query, quiet)
	testCacheActivityPromQL(t, fixture)
}

func TestCacheActivityRequiresScrapeHistoryAtWindowStart(t *testing.T) {
	partial := time.Unix(900, 0)
	complete := time.Unix(3600, 0)
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '_x240 1x240'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '_x240 1x240'
  promql_expr_test:
  - expr: '%s'
    eval_time: 75m
    exp_samples: []
  - expr: '%s'
    eval_time: 75m
    exp_samples: []
  - expr: '%s'
    eval_time: 2h
    exp_samples:
    - labels: '{}'
      value: 0
  - expr: '%s'
    eval_time: 2h
    exp_samples:
    - labels: '{}'
      value: 0
`, CacheRefreshWakeAlertQuery("app", "rule", "1h", partial), CacheActivityQuery("app", "1h", partial),
		CacheRefreshWakeAlertQuery("app", "rule", "1h", complete), CacheActivityQuery("app", "1h", complete))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheActivityRequiresRecentScrapes(t *testing.T) {
	recent := CacheRefreshWakeAlertQuery("app", "rule", "1h", time.Unix(30, 0))
	staleFrom := time.Unix(60, 0)
	staleAlert := CacheRefreshWakeAlertQuery("app", "rule", "1h", staleFrom)
	staleActivity := CacheActivityQuery("app", "1h", staleFrom)
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x240'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x240'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",outcome="automatic_refresh_wake"}'
    values: '0x159 4x80'
  promql_expr_test:
  - expr: 'round(%s)'
    eval_time: 1h30s
    exp_samples:
    - labels: '{}'
      value: 4
  - expr: '%s'
    eval_time: 61m
    exp_samples: []
  - expr: '%s'
    eval_time: 61m
    exp_samples: []
`, recent, staleAlert, staleActivity)
	testCacheActivityPromQL(t, fixture)
}

func TestCacheRefreshWakeAlertRecoversWhenRuleCountersAgeOut(t *testing.T) {
	query := func(minute int64) string {
		return CacheRefreshWakeAlertQuery("app", "rule", "1h", time.Unix((minute-60)*60, 0))
	}
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x80'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x80'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app",rule="rule",outcome="automatic_refresh_wake",cache_activity_generation="last"}'
    values: '_x10 4 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app",rule="rule",cache_activity_generation="last"}'
    values: '_x10 570 stale'
  promql_expr_test:
  - expr: '%s'
    eval_time: 69m
    exp_samples:
    - labels: '{}'
      value: 4
  - expr: '%s'
    eval_time: 71m
    exp_samples:
    - labels: '{}'
      value: 0
`, query(69), query(71))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheWakeTelemetryCoverageAfterScrapeOutage(t *testing.T) {
	const wakes = "\n    - labels: '{}'\n      value: 4"
	const activityRow = "\n    - labels: '{outcome=\"automatic_refresh_wake\",rule=\"rule\"}'\n      value: 4"
	for _, test := range []struct {
		name, starts, gap, alertSamples, activitySamples string
	}{
		{"restart across failed scrapes", "0x40 stale _x9 2700x69", "0x50 1 0x89", "[]", "[]"},
		{"same process through failed scrapes", "0x40 stale _x9 0x69", "0x140", wakes, activityRow},
		{"healthy restart before failed scrapes", "0x19 1200x20 stale _x9 1200x69", "0x140", "[]", "[]"},
		{"healthy restart after recovered scrapes", "0x40 stale _x9 0x8 3600x60", "0x140", "[]", "[]"},
	} {
		t.Run(test.name, func(t *testing.T) {
			alert := func(minute int64) string {
				return CacheRefreshWakeAlertQuery("app", "rule", "1h", time.Unix((minute-60)*60, 0))
			}
			activity := CacheActivityQuery("app", "1h", time.Unix(15*60, 0))
			fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x40 0x9 1x90'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x40 stale _x9 1x90'
  - series: 'gateway_response_cache_activity_start_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '%s'
  - series: 'faas_cache_activity_restart_gap'
    values: '%s'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app",rule="rule",outcome="automatic_refresh_wake",cache_activity_generation="new"}'
    values: '_x69 4x5 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app",rule="rule",cache_activity_generation="new"}'
    values: '_x69 4200x5 stale'
  promql_expr_test:
  - expr: '%s'
    eval_time: 45m
    exp_samples: []
  - expr: '%s'
    eval_time: 75m
    exp_samples: %s
  - expr: '%s'
    eval_time: 75m
    exp_samples: %s
  - expr: '%s'
    eval_time: 132m
    exp_samples:
    - labels: '{}'
      value: 0
`, test.starts, test.gap, alert(45), alert(75), test.alertSamples, activity, test.activitySamples, alert(132))
			testCacheActivityPromQL(t, fixture)
		})
	}
}

func TestCacheWakeTelemetryCoverageAfterDroppedActivity(t *testing.T) {
	alert := func(app string, minute int64) string {
		return CacheRefreshWakeAlertQuery(app, "rule", "1h", time.Unix((minute-60)*60, 0))
	}
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x135'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x135'
  - series: 'gateway_response_cache_activity_app_last_drop_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app"}'
    values: '_x29 1800x105'
  - series: 'gateway_response_cache_activity_last_drop_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '0x69 4200x65'
  promql_expr_test:
  - expr: '%s'
    eval_time: 60m
    exp_samples: []
  - expr: '%s'
    eval_time: 60m
    exp_samples: []
  - expr: '%s'
    eval_time: 60m
    exp_samples:
    - labels: '{}'
      value: 0
  - expr: '%s'
    eval_time: 60m
    exp_samples:
    - labels: '{}'
      value: 0
  - expr: '%s'
    eval_time: 80m
    exp_samples: []
  - expr: '%s'
    eval_time: 135m
    exp_samples:
    - labels: '{}'
      value: 0
`, alert("app", 60), CacheActivityQuery("app", "1h", time.Unix(0, 0)),
		alert("other", 60), CacheActivityQuery("other", "1h", time.Unix(0, 0)),
		alert("other", 80), alert("app", 135))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheWakeTelemetryDetectsDropsByScrapeTime(t *testing.T) {
	alert := func(app string, cutoff int64) string {
		return CacheRefreshWakeAlertQuery(app, "rule", "1h", time.Unix(cutoff, 0))
	}
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x244'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x244'
  - series: 'gateway_response_cache_activity_app_last_drop_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="new-marker"}'
    values: '_x3 29x241'
  - series: 'gateway_response_cache_activity_app_last_drop_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="changed-marker"}'
    values: '29x2 28x241'
  promql_expr_test:
  - expr: '%s'
    eval_time: 3630s
    exp_samples: []
  - expr: '%s'
    eval_time: 3630s
    exp_samples: []
  - expr: '%s'
    eval_time: 3630s
    exp_samples: []
  - expr: '%s'
    eval_time: 3645s
    exp_samples:
    - labels: '{}'
      value: 0
  - expr: '%s'
    eval_time: 3645s
    exp_samples:
    - labels: '{}'
      value: 0
`, alert("new-marker", 30), alert("changed-marker", 30),
		CacheActivityQuery("new-marker", "1h", time.Unix(30, 0)),
		alert("new-marker", 45), alert("changed-marker", 45))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheActivityPausesAcrossRestartBetweenHealthyScrapes(t *testing.T) {
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x480'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x480'
  - series: 'gateway_response_cache_activity_start_timestamp_seconds{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x120 1810x359'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="node",gateway_topology="single-box",app="shop",rule="pricing",outcome="automatic_refresh_wake",cache_activity_generation="old"}'
    values: '0x120 stale'
  promql_expr_test:
  - expr: '%s'
    eval_time: 75m
    exp_samples: []
  - expr: '%s'
    eval_time: 90m
    exp_samples: []
  - expr: '%s'
    eval_time: 2h
    exp_samples:
    - labels: '{}'
      value: 0
`, CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(900, 0)),
		CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(1800, 0)),
		CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(3600, 0)))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheActivityOverflowResetDoesNotInventDrop(t *testing.T) {
	query := CacheRefreshWakeAlertQuery("another-app", "rule", "1h", time.Unix(30, 0))
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x242'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x242'
  - series: 'gateway_response_cache_activity_last_drop_timestamp_seconds{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '0 15x2 0x239'
  promql_expr_test:
  - expr: '%s'
    eval_time: 3630s
    exp_samples:
    - labels: '{}'
      value: 0
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x242'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x242'
  - series: 'gateway_response_cache_activity_last_drop_timestamp_seconds{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '0 15x1 42 0x238'
  promql_expr_test:
  - expr: '%s'
    eval_time: 3630s
    exp_samples: []
`, query, query)
	testCacheActivityPromQL(t, fixture)
}

func TestCacheWakeTelemetryUsesScrapesToClassifyNewCounters(t *testing.T) {
	from := time.Unix(30, 0)
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x242'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="node",gateway_topology="single-box"}'
    values: '1x242'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="node",gateway_topology="single-box",app="shop",rule="ambiguous",outcome="automatic_refresh_wake",cache_activity_generation="first"}'
    values: '_x3 3x239'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="node",gateway_topology="single-box",app="shop",rule="ambiguous",cache_activity_generation="first"}'
    values: '_x3 31x239'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="node",gateway_topology="single-box",app="shop",rule="new",outcome="automatic_refresh_wake",cache_activity_generation="second"}'
    values: '_x5 3x237'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="node",gateway_topology="single-box",app="shop",rule="new",cache_activity_generation="second"}'
    values: '_x5 29x237'
  promql_expr_test:
  - expr: '%s'
    eval_time: 3630s
    exp_samples: []
  - expr: '%s'
    eval_time: 3630s
    exp_samples:
    - labels: '{}'
      value: 3
`, CacheRefreshWakeAlertQuery("shop", "ambiguous", "1h", from), CacheRefreshWakeAlertQuery("shop", "new", "1h", from))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheTelemetryDetectsRecoveredGapsAcrossWindowStart(t *testing.T) {
	from := time.Unix(315*60, 0)
	recovered := time.Unix(325*60, 0)
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x309 0x10 1x70'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x309 stale _x9 1x70'
  - series: 'faas_cache_activity_recovered_gap_start_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '_x320 18540 stale'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",outcome="automatic_refresh_wake",cache_activity_generation="original"}'
    values: '0x309 stale _x9 4x70'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{app="app",rule="rule",cache_activity_generation="original"}'
    values: '60x309 stale _x9 60x70'
  promql_expr_test:
  - expr: '%s'
    eval_time: 375m
    exp_samples: []
  - expr: '%s'
    eval_time: 375m
    exp_samples: []
  - expr: '%s'
    eval_time: 385m
    exp_samples:
    - labels: '{}'
      value: 0
  - expr: '%s'
    eval_time: 375m
    exp_samples:
    - labels: '{}'
      value: 4
`, CacheRefreshWakeAlertQuery("app", "rule", "1h", from), CacheActivityQuery("app", "1h", from),
		CacheRefreshWakeAlertQuery("app", "rule", "1h", recovered),
		CacheRefreshWakeAlertQuery("app", "rule", "6h", time.Unix((375-360)*60, 0)))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheTelemetryRejectsGapsLongEnoughToEvictIdleCounters(t *testing.T) {
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x40 0x68 1x420'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x40 stale _x68 1x420'
  - series: 'faas_cache_activity_recovered_gap_start_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '_x109 2400 stale'
  - series: 'faas_cache_activity_eviction_gap'
    values: '0x109 1 0x385'
  promql_expr_test:
  - expr: '%s'
    eval_time: 120m
    exp_samples: []
  - expr: '%s'
    eval_time: 120m
    exp_samples: []
  - expr: '%s'
    eval_time: 480m
    exp_samples:
    - labels: '{}'
      value: 0
`, CacheRefreshWakeAlertQuery("app", "rule", "6h", time.Unix((120-360)*60, 0)),
		CacheActivityQuery("app", "24h", time.Unix((120-1440)*60, 0)),
		CacheRefreshWakeAlertQuery("app", "rule", "6h", time.Unix((480-360)*60, 0)))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheTelemetryUsesPairedRecoveryTimeForBaseline(t *testing.T) {
	betweenOutages := time.Unix(45, 0)
	duringSecondOutage := time.Unix(75, 0)
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x245'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x245'
  - series: 'faas_cache_activity_recovered_gap_start_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '_x3 0 stale _x2 60 stale'
  - series: 'faas_cache_activity_recovered_gap_end_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '_x3 30 stale _x2 90 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app",rule="rule",outcome="automatic_refresh_wake",cache_activity_generation="current"}'
    values: '_x8 4x237'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app",rule="rule",cache_activity_generation="current"}'
    values: '_x8 120x237'
  promql_expr_test:
  - expr: '%s'
    eval_time: 1h45s
    exp_samples:
    - labels: '{}'
      value: 4
  - expr: '%s'
    eval_time: 1h45s
    exp_samples:
    - labels: '{outcome="automatic_refresh_wake",rule="rule"}'
      value: 4
  - expr: '%s'
    eval_time: 1h1m15s
    exp_samples: []
`, CacheRefreshWakeAlertQuery("app", "rule", "1h", betweenOutages),
		CacheActivityQuery("app", "1h", betweenOutages),
		CacheRefreshWakeAlertQuery("app", "rule", "1h", duringSecondOutage))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheTelemetryDistinguishesSingleSampleCounterWindows(t *testing.T) {
	from := time.Unix(60*60, 0)
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="online",gateway_topology="single-box"}'
    values: '1x120'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="online",gateway_topology="single-box"}'
    values: '1x120'
  - series: 'up{job="gatewayd-internal",instance="sparse",gateway_topology="single-box"}'
    values: '1x120'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="sparse",gateway_topology="single-box"}'
    values: '1x120'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="old",instance="sparse",outcome="automatic_refresh_wake",cache_activity_generation="old"}'
    values: '_x61 4 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="old",instance="sparse",cache_activity_generation="old"}'
    values: '_x60 3599 3599 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="new",instance="sparse",outcome="automatic_refresh_wake",cache_activity_generation="new"}'
    values: '_x61 2 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="new",instance="sparse",cache_activity_generation="new"}'
    values: '_x61 3601 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="zero",instance="sparse",outcome="automatic_refresh_wake",cache_activity_generation="old"}'
    values: '_x61 0 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="zero",instance="sparse",cache_activity_generation="old"}'
    values: '_x61 3599 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="old",instance="online",outcome="automatic_refresh_wake",cache_activity_generation="new"}'
    values: '_x62 3x57'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",gateway_topology="single-box",app="app",rule="old",instance="online",cache_activity_generation="new"}'
    values: '_x62 3721x57'
  promql_expr_test:
  - expr: '%s'
    eval_time: 2h
    exp_samples: []
  - expr: '%s'
    eval_time: 2h
    exp_samples: []
  - expr: '%s'
    eval_time: 2h
    exp_samples: []
  - expr: '%s'
    eval_time: 2h
    exp_samples:
    - labels: '{}'
      value: 2
  - expr: '%s'
    eval_time: 2h
    exp_samples:
    - labels: '{}'
      value: 0
  - expr: '%s'
    eval_time: 2h
    exp_samples:
    - labels: '{}'
      value: 7
`, CacheRefreshWakeAlertQuery("app", "old", "1h", from),
		CacheActivityQuery("app", "1h", from),
		CacheRuleActivityQuery("app", "old", "eligible_get|automatic_refresh_wake|route_wake", time.Hour, from),
		CacheRefreshWakeAlertQuery("app", "new", "1h", from),
		CacheRefreshWakeAlertQuery("app", "zero", "1h", from),
		CacheRefreshWakeAlertQuery("app", "old", "2h", time.Unix(0, 0)))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheTelemetryRetainsCoverageGapAfterGatewayLeaves(t *testing.T) {
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="online"}'
    values: '1x130'
  - series: 'up{job="gatewayd-internal",instance="offline"}'
    values: '_x35 0x20 stale'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="online"}'
    values: '1x130'
  - series: 'faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"}'
    values: '1x34 0.5x20 1x74'
  - series: 'faas_cache_activity_discovery_gap'
    values: '0x130'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="online",app="app",rule="rule",outcome="automatic_refresh_wake",cache_activity_generation="online"}'
    values: '0x74 4x55'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="online",app="app",rule="rule",cache_activity_generation="online"}'
    values: '3x130'
  promql_expr_test:
  - expr: '%s'
    eval_time: 75m
    exp_samples: []
  - expr: '%s'
    eval_time: 75m
    exp_samples: []
  - expr: '%s'
    eval_time: 130m
    exp_samples:
    - labels: '{}'
      value: 4
`, CacheRefreshWakeAlertQuery("app", "rule", "1h", time.Unix(15*60, 0)),
		CacheActivityQuery("app", "1h", time.Unix(15*60, 0)),
		CacheRefreshWakeAlertQuery("app", "rule", "1h", time.Unix(70*60, 0)))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheTelemetryRetainsCoverageGapAfterHealthyGatewayLeaves(t *testing.T) {
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="online"}'
    values: '1x480'
  - series: 'up{job="gatewayd-internal",instance="departing"}'
    values: '1x120 stale'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="online"}'
    values: '1x480'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="departing"}'
    values: '1x120 stale'
  - series: 'faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"}'
    values: '1x480'
  - series: 'faas_cache_activity_discovery_gap'
    values: '0x480'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="departing",app="shop",rule="pricing",outcome="automatic_refresh_wake",cache_activity_generation="old"}'
    values: '0x120 stale'
  promql_expr_test:
  - expr: '%s'
    eval_time: 75m
    exp_samples: []
  - expr: '%s'
    eval_time: 90m
    exp_samples: []
  - expr: '%s'
    eval_time: 96m
    exp_samples: []
  - expr: '%s'
    eval_time: 101m
    exp_samples:
    - labels: '{}'
      value: 0
`, CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(900, 0)),
		CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(1800, 0)),
		CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(36*60, 0)),
		CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(41*60, 0)))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheTelemetryRetainsSilentDepartureGap(t *testing.T) {
	rules, err := filepath.Abs("../../deploy/ansible/roles/prometheus/files/faas.rules.yml")
	if err != nil {
		t.Fatal(err)
	}
	// Gateway a is not scraped after minute 30 but stays in the registry
	// until minute 35. An isolated edge could still use it after minute 42.
	fixture := fmt.Sprintf(`rule_files: [%q]
evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="a"}'
    values: '1x120 _x19 stale'
  - series: 'up{job="gatewayd-internal",instance="b"}'
    values: '1x480'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="a"}'
    values: '1x120 _x19 stale'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="b"}'
    values: '1x480'
  - series: 'apid_metrics_discovery_targets{job="apid",exported_job="gatewayd-internal"}'
    values: '2x140 1x339'
  - series: 'apid_metrics_discovery_gateway_target{job="apid",target="a"}'
    values: '1x140 stale'
  - series: 'apid_metrics_discovery_gateway_target{job="apid",target="b"}'
    values: '1x480'
  - series: 'apid_metrics_discovery_invalid_targets{job="apid",exported_job="gatewayd-internal"}'
    values: '0x480'
  - series: 'apid_metrics_discovery_last_success_timestamp_seconds{job="apid",exported_job="gatewayd-internal"}'
    values: '0+15x480'
  promql_expr_test:
  - expr: 'faas_cache_activity_unscraped_gateway_process_start_timestamp_seconds'
    eval_time: 34m
    exp_samples:
    - labels: 'faas_cache_activity_unscraped_gateway_process_start_timestamp_seconds{instance="a"}'
      value: 0
  - expr: '%s'
    eval_time: 102m
    exp_samples: []
  - expr: '%s'
    eval_time: 107m
    exp_samples:
    - labels: '{}'
      value: 0
`, rules, CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(42*60, 0)),
		CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(47*60, 0)))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheTelemetryRecoversAfterSilentScrapeGap(t *testing.T) {
	rules, err := filepath.Abs("../../deploy/ansible/roles/prometheus/files/faas.rules.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, process, samples string
	}{
		{"same process", "10", "\n    - labels: '{}'\n      value: 4"},
		{"restarted process", "11", " []"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := fmt.Sprintf(`rule_files: [%q]
evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="a"}'
    values: '1x120 _x7 1x181'
  - series: 'up{job="gatewayd-internal",instance="b"}'
    values: '1x310'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="a"}'
    values: '1x120 _x7 1x181'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="b"}'
    values: '1x310'
  - series: 'gateway_response_cache_activity_start_timestamp_seconds{job="gatewayd-internal",instance="a"}'
    values: '10x120 _x7 %sx181'
  - series: 'gateway_response_cache_activity_start_timestamp_seconds{job="gatewayd-internal",instance="b"}'
    values: '20x310'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="a",app="shop",rule="pricing",outcome="automatic_refresh_wake",cache_activity_generation="same"}'
    values: '0x120 _x7 4x181'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="a",app="shop",rule="pricing",cache_activity_generation="same"}'
    values: '10x120 _x7 10x181'
  - series: 'apid_metrics_discovery_targets{job="apid",exported_job="gatewayd-internal"}'
    values: '2x310'
  - series: 'apid_metrics_discovery_gateway_target{job="apid",target="a"}'
    values: '1x310'
  - series: 'apid_metrics_discovery_gateway_target{job="apid",target="b"}'
    values: '1x310'
  - series: 'apid_metrics_discovery_invalid_targets{job="apid",exported_job="gatewayd-internal"}'
    values: '0x310'
  - series: 'apid_metrics_discovery_last_success_timestamp_seconds{job="apid",exported_job="gatewayd-internal"}'
    values: '0+15x310'
  promql_expr_test:
  - expr: '%s'
    eval_time: 31m
    exp_samples: []
  - expr: '%s'
    eval_time: 75m
    exp_samples:%s
`, rules, test.process, CacheRefreshWakeAlertQuery("shop", "pricing", "30m", time.Unix(60, 0)),
				CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(900, 0)), test.samples)
			testCacheActivityPromQL(t, fixture)
		})
	}
}

func TestCacheTelemetryRejectsAnUnscrapedReplacementGateway(t *testing.T) {
	rules, err := filepath.Abs("../../deploy/ansible/roles/prometheus/files/faas.rules.yml")
	if err != nil {
		t.Fatal(err)
	}
	// The roster changes from a+b to c+b and back. C may serve traffic
	// while discovery lists it, but Prometheus never scrapes it.
	fixture := fmt.Sprintf(`rule_files: [%q]
evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="a:8080",node_id="node-a"}'
    values: '1x120 stale _x6 1x185'
  - series: 'up{job="gatewayd-internal",instance="b:8080",node_id="node-b"}'
    values: '1x315'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="a:8080",node_id="node-a"}'
    values: '1x120 stale _x6 1x185'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="b:8080",node_id="node-b"}'
    values: '1x315'
  - series: 'gateway_response_cache_activity_start_timestamp_seconds{job="gatewayd-internal",instance="a:8080",node_id="node-a"}'
    values: '10x120 stale _x6 10x185'
  - series: 'gateway_response_cache_activity_start_timestamp_seconds{job="gatewayd-internal",instance="b:8080",node_id="node-b"}'
    values: '20x315'
  - series: 'apid_metrics_discovery_gateway_target{job="apid",target="a:8080",node_id="node-a"}'
    values: '1x120 stale _x6 1x185'
  - series: 'apid_metrics_discovery_gateway_target{job="apid",target="b:8080",node_id="node-b"}'
    values: '1x315'
  - series: 'apid_metrics_discovery_gateway_target{job="apid",target="c:8080",node_id="node-c"}'
    values: '_x120 1x7 stale'
  - series: 'apid_metrics_discovery_targets{job="apid",exported_job="gatewayd-internal"}'
    values: '2x315'
  - series: 'apid_metrics_discovery_invalid_targets{job="apid",exported_job="gatewayd-internal"}'
    values: '0x315'
  - series: 'apid_metrics_discovery_last_success_timestamp_seconds{job="apid",exported_job="gatewayd-internal"}'
    values: '0+15x315'
  promql_expr_test:
  - expr: 'faas_cache_activity_unscraped_gateway_process_start_timestamp_seconds'
    eval_time: 31m
    exp_samples:
    - labels: 'faas_cache_activity_unscraped_gateway_process_start_timestamp_seconds{instance="c:8080",node_id="node-c"}'
      value: 0
  - expr: '%s'
    eval_time: 75m
    exp_samples: []
`, rules, CacheRefreshWakeAlertQuery("shop", "pricing", "1h", time.Unix(900, 0)))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheActivityChecksForCounterChangesAcrossTheCutoff(t *testing.T) {
	from := time.Unix(905, 0)
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x300'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x300'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",outcome="automatic_refresh_wake",cache_activity_generation="same"}'
    values: '17x61 21x238'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{app="app",rule="rule",cache_activity_generation="same"}'
    values: '0x300'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="departing",outcome="automatic_refresh_wake",cache_activity_generation="same"}'
    values: '17x60 21 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{app="app",rule="departing",cache_activity_generation="same"}'
    values: '0x61 stale'
  promql_expr_test:
  - expr: '%s'
    eval_time: 75m5s
    exp_samples:
    - labels: '{}'
      value: 4
  - expr: '%s'
    eval_time: 75m5s
    exp_samples: []
  - expr: '%s'
    eval_time: 75m5s
    exp_samples: []
  - expr: '%s'
    eval_time: 75m
    exp_samples:
    - labels: '{}'
      value: 4
`, CacheRefreshWakeAlertQuery("app", "rule", "1h", from),
		CacheRefreshWakeAlertQuery("app", "departing", "1h", from),
		CacheActivityQuery("app", "1h", from),
		CacheRefreshWakeAlertQuery("app", "departing", "1h", time.Unix(900, 0)))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheActivityRequiresEvidenceForInitialCountsFromAJoiningGateway(t *testing.T) {
	from := time.Unix(900, 0)
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="existing"}'
    values: '1x300'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="existing"}'
    values: '1x300'
  - series: 'up{job="gatewayd-internal",instance="joining"}'
    values: '_x80 1x220'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="joining"}'
    values: '_x80 1x220'
  - series: 'faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"}'
    values: '1x300'
  - series: 'faas_cache_activity_discovery_gap'
    values: '0x300'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="joining",app="app",rule="initial",cache_activity_generation="joined"}'
    values: '_x80 1185x220'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="joining",app="app",rule="initial",outcome="automatic_refresh_wake",cache_activity_generation="joined"}'
    values: '_x80 3x220'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="joining",app="app",rule="observed",cache_activity_generation="joined"}'
    values: '_x80 1185x220'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="joining",app="app",rule="observed",outcome="automatic_refresh_wake",cache_activity_generation="joined"}'
    values: '_x80 0 3x219'
  promql_expr_test:
  - expr: '%s'
    eval_time: 75m
    exp_samples: []
  - expr: 'round(%s)'
    eval_time: 75m
    exp_samples:
    - labels: '{}'
      value: 3
`, CacheRefreshWakeAlertQuery("app", "initial", "1h", from),
		CacheRefreshWakeAlertQuery("app", "observed", "1h", from))
	testCacheActivityPromQL(t, fixture)
}

func TestCacheActivityIgnoresAnAmbiguousPublicationCounter(t *testing.T) {
	query := CacheActivityQuery("app", "1h", time.Unix(10, 0))
	fixture := fmt.Sprintf(`evaluation_interval: 15s
tests:
- interval: 15s
  input_series:
  - series: 'up{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x245'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="local",gateway_topology="single-box"}'
    values: '1x245'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app",rule="pricing",outcome="publication_wake",cache_activity_generation="old"}'
    values: '_ 1 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app",rule="pricing",cache_activity_generation="old"}'
    values: '_ 9 stale'
  - series: 'gateway_response_cache_rule_activity_total{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app",rule="pricing",outcome="automatic_refresh_wake",cache_activity_generation="new"}'
    values: '_x3 4x242'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{job="gatewayd-internal",instance="local",gateway_topology="single-box",app="app",rule="pricing",cache_activity_generation="new"}'
    values: '_x3 45x242'
  promql_expr_test:
  - expr: '%s'
    eval_time: 1h10s
    exp_samples:
    - labels: '{outcome="automatic_refresh_wake",rule="pricing"}'
      value: 4
`, query)
	testCacheActivityPromQL(t, fixture)
}

func TestCacheTelemetryRequiresFreshDiscoveryThroughoutWindow(t *testing.T) {
	query := func(minute int64) string {
		return CacheRefreshWakeAlertQuery("app", "rule", "1h", time.Unix((minute-60)*60, 0))
	}
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'up{job="gatewayd-internal",instance="online"}'
    values: '1x120'
  - series: 'gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal",instance="online"}'
    values: '1x120'
  - series: 'faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"}'
    values: '1x120'
  - series: 'faas_cache_activity_discovery_gap'
    values: '0x39 1x9 0x70'
  promql_expr_test:
  - expr: '%s'
    eval_time: 45m
    exp_samples: []
  - expr: '%s'
    eval_time: 60m
    exp_samples: []
  - expr: '%s'
    eval_time: 120m
    exp_samples:
    - labels: '{}'
      value: 0
`, query(45), CacheActivityQuery("app", "1h", time.Unix(0, 0)), query(120))
	testCacheActivityPromQL(t, fixture)
}
