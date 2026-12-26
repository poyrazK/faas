package api

import "testing"

// adr: 20261225153000
func TestValidateSpareInstances(t *testing.T) {
	for _, tc := range []struct {
		name              string
		plan              Plan
		requested, maxVMs int
		status            int
	}{
		{"off on free", PlanFree, 0, 1, 0},
		{"hobby has none", PlanHobby, 1, 2, 402},
		{"pro at its maximum", PlanPro, 3, 5, 0},
		{"pro over its maximum", PlanPro, 4, 5, 422},
		{"negative", PlanScale, -1, 20, 422},
		{"no room under the app's maximum", PlanPro, 2, 2, 422},
		{"scale at its maximum", PlanScale, 10, 20, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problem := ValidateSpareInstances(tc.plan, tc.requested, tc.maxVMs)
			got := 0
			if problem != nil {
				got = problem.Status
			}
			if got != tc.status {
				t.Fatalf("status = %d (%v), want %d", got, problem, tc.status)
			}
		})
	}
}
