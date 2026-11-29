package api

import "fmt"

// CanaryStepOf renders a canary's ladder position for people: "3 of 4" for
// canary_step 2 of 4 stages. canary_step itself is 0-based (the value
// `--expected-step` and the canary_step_conflict check take); every
// human-facing "step N of M" uses this so the CLI, conditions and the
// release timeline agree (2026-11-29: the timeline said "step 3 of 4" while
// `release wait` said "canary step 2 of 4" for the same deployment).
func CanaryStepOf(step, total int) string {
	n := step + 1
	if n > total {
		n = total
	}
	if n < 1 {
		n = 1
	}
	return fmt.Sprintf("%d of %d", n, total)
}
