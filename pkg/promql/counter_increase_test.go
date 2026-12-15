package promql

import (
	"fmt"
	"testing"
)

// A counter born inside the window counts its first scrape: one event that
// set it to 1 (scraped once, or many times), and a burst whose first scrape
// already read 2. Older series keep increase()'s count, also after a
// scrape gap just before the window.
func TestCounterIncreaseCountsNewSeries(t *testing.T) {
	query := CounterIncrease(`gateway_waf_emergency_matches_total{app="app"}`, "1h")
	fixture := fmt.Sprintf(`evaluation_interval: 1m
tests:
- interval: 1m
  input_series:
  - series: 'gateway_waf_emergency_matches_total{app="app",rule="GM-0001",instance="once"}'
    values: '_x60 1 stale'
  - series: 'gateway_waf_emergency_matches_total{app="app",rule="GM-0002",instance="flat"}'
    values: '_x30 1x45'
  - series: 'gateway_waf_emergency_matches_total{app="app",rule="GM-0003",instance="burst"}'
    values: '_x30 2 2 5x43'
  - series: 'gateway_waf_emergency_matches_total{app="app",rule="GM-0004",instance="old"}'
    values: '0x44 1x31'
  - series: 'gateway_waf_emergency_matches_total{app="app",rule="GM-0005",instance="idle"}'
    values: '7x75'
  # A scrape gap of 10 minutes just before the window: not a new series.
  - series: 'gateway_waf_emergency_matches_total{app="app",rule="GM-0006",instance="gap"}'
    values: '1000x5 _x10 1000x59'
  - series: 'gateway_waf_emergency_matches_total{app="other",rule="GM-0001",instance="once"}'
    values: '_x60 1 stale'
  promql_expr_test:
  - expr: 'round(sum by (rule) (%s))'
    eval_time: 75m
    exp_samples:
    - labels: '{rule="GM-0001"}'
      value: 1
    - labels: '{rule="GM-0002"}'
      value: 1
    - labels: '{rule="GM-0003"}'
      value: 5
    - labels: '{rule="GM-0004"}'
      value: 1
    - labels: '{rule="GM-0005"}'
      value: 0
    - labels: '{rule="GM-0006"}'
      value: 0
`, query)
	testCacheActivityPromQL(t, fixture)
}
