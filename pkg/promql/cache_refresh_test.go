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
	promtool, err := exec.LookPath("promtool")
	if err != nil {
		t.Skip("promtool is not installed")
	}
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
	path := filepath.Join(t.TempDir(), "cache-refresh.yml")
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), promtool, "test", "rules", path).CombinedOutput(); err != nil {
		t.Fatalf("promtool: %v\n%s", err, out)
	}
}
