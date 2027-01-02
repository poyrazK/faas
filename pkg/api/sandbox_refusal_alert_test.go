package api

import "testing"

// adr: 20270101090000 §5 — a rule the database would refuse is refused with
// its reason.
func TestValidateSandboxRefusalAlert(t *testing.T) {
	const metric = AlertMetricSandboxRefusedConnections
	for _, tc := range []struct {
		metric, comparison, window string
		threshold                  float64
		ok                         bool
	}{
		{metric, "gt", "1h", 5, true}, {metric, "gte", "24h", 0, true},
		{metric, "lt", "1h", 5, false}, {metric, "gt", "1h", -1, false}, {metric, "gt", "7d", 5, false},
		{AlertMetricJobFailures, "lt", "7d", -1, true},
	} {
		if p := ValidateSandboxRefusalAlert(tc.metric, tc.comparison, tc.window, tc.threshold); (p == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, p)
		}
	}
}
