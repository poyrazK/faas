package agentharness

import (
	"strings"
	"testing"
)

func TestLimits(t *testing.T) {
	for _, tc := range []struct {
		seconds int
		budget  int64
		usd     string
		want    string
	}{
		{600, 200_000, "2.00", "after 10 min,"},
		{90, 50_999, "0.50", "after 90 seconds"},
		{60, 999, "0.00999", "cost $0.00999."},
		{60, 0, "", "after 1 min,"},
	} {
		env := map[string]string{}
		LimitsEnv(env, tc.seconds, tc.budget)
		note := LimitsNote(tc.seconds, tc.budget)
		if env["GREGALE_RUN_BUDGET_USD"] != tc.usd || !strings.Contains(note, tc.want) || strings.Contains(note, "model calls") != (tc.budget > 0) {
			t.Errorf("%+v: %v %q", tc, env, note)
		}
	}
}
