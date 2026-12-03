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
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="node",outcome="refresh_wake",cache_activity_generation="before"}'
    values: '_x69 3 3 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{app="app",rule="rule",instance="node",cache_activity_generation="before"}'
    values: '_x69 4200 4200 stale'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="node",outcome="refresh_wake",cache_activity_generation="after"}'
    values: '_x71 1x3'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{app="app",rule="rule",instance="node",cache_activity_generation="after"}'
    values: '_x71 4320x3'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",instance="old-node",outcome="refresh_wake"}'
    values: '0x44 1x30'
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
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",outcome="route_wake",cache_activity_generation="before"}'
    values: '_x59 1x15'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",outcome="route_wake_missing",cache_activity_generation="before"}'
    values: '_x59 1x15'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{app="app",rule="rule",cache_activity_generation="before"}'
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
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",outcome="refresh_wake",cache_activity_generation="before"}'
    values: '_x19 1x60 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{app="app",rule="rule",cache_activity_generation="before"}'
    values: '_x19 1200x60 stale'
  - series: 'gateway_response_cache_rule_activity_total{app="app",rule="rule",outcome="refresh_wake",cache_activity_generation="after"}'
    values: '_x119 1x60 stale'
  - series: 'gateway_response_cache_rule_activity_created_timestamp_seconds{app="app",rule="rule",cache_activity_generation="after"}'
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
