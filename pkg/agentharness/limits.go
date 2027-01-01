package agentharness

import (
	"fmt"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
)

const millicentsPerUSD = 100_000

// LimitsEnv tells a harness how long its run may take and, when the run can
// call a model, what those calls may cost. guest-init adds the deadline.
func LimitsEnv(env map[string]string, timeoutSec int, budgetMillicents int64) {
	env[api.AgentRunTimeoutEnv] = strconv.Itoa(timeoutSec)
	if budgetMillicents > 0 {
		env[api.AgentRunBudgetEnv] = FormatUSD(budgetMillicents)
	}
}

// LimitsNote is the same for the model, after a preset run's prompt.
func LimitsNote(timeoutSec int, budgetMillicents int64) string {
	limit := strconv.Itoa(timeoutSec) + " seconds"
	if timeoutSec%60 == 0 {
		limit = strconv.Itoa(timeoutSec/60) + " min"
	}
	note := "This run is stopped after " + limit + ", at the Unix time in $" + api.AgentRunDeadlineEnv + " (compare `date +%s`)."
	if budgetMillicents > 0 {
		note += " Its model calls are refused once they have cost $" + FormatUSD(budgetMillicents) + "."
	}
	return note + " Leave enough of both to write your result."
}

// FormatUSD rounds down to a cent, so the limit told is never above the real
// one; below a cent it keeps every digit.
func FormatUSD(millicents int64) string {
	if millicents < millicentsPerUSD/100 {
		return fmt.Sprintf("0.%05d", millicents)
	}
	cents := millicents / (millicentsPerUSD / 100)
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}
