package api

// adr: 20261222164500 — a usage-priced run costs its model spend plus the
// markup and its memory at the seller's price, and nothing when Gregale
// ended it.

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"slices"
	"testing"
)

func TestAgentUsagePriceAmount(t *testing.T) {
	const gbHour = 1024 * 3_600_000
	for name, tc := range map[string]struct {
		price           AgentUsagePrice
		ai, mbMs, wants int64
	}{
		"nothing used":        {AgentUsagePrice{2_000, 5_000}, 0, 0, 0},
		"cost passed on":      {AgentUsagePrice{0, 0}, 12_345, gbHour, 12_345},
		"markup":              {AgentUsagePrice{2_500, 0}, 10_000, gbHour, 12_500},
		"markup rounds up":    {AgentUsagePrice{5_000, 0}, 1, 0, 2},
		"markup rounds down":  {AgentUsagePrice{4_999, 0}, 1, 0, 1},
		"one GB-hour":         {AgentUsagePrice{0, 5_000}, 0, gbHour, 5_000},
		"half a millicent":    {AgentUsagePrice{0, 1}, 0, gbHour / 2, 1},
		"less than half":      {AgentUsagePrice{0, 1}, 0, gbHour/2 - 1, 0},
		"both":                {AgentUsagePrice{10_000, 5_000}, 300, gbHour / 10, 1_100},
		"product past int64":  {AgentUsagePrice{100_000, 10_000_000}, 1_000_000_000_000, 100 * gbHour, 11_001_000_000_000},
		"amount past int64":   {AgentUsagePrice{100_000, 0}, math.MaxInt64, 0, math.MaxInt64},
		"both sums past that": {AgentUsagePrice{0, 10_000_000}, math.MaxInt64, math.MaxInt64, math.MaxInt64},
	} {
		if got := tc.price.Amount(tc.ai, tc.mbMs); got != tc.wants {
			t.Errorf("%s: %d, want %d", name, got, tc.wants)
		}
	}
}

func TestAgentRunPlatformFault(t *testing.T) {
	for _, tc := range []struct {
		code     string
		reported bool
		want     bool
	}{
		{"", true, false}, {"", false, false}, {"cancelled", false, false}, {"output_limit", true, false},
		{"lease_lost", false, true}, {"transport_failed", false, true}, {"infra", true, true},
		{"invalid_result", true, false}, {"invalid_result", false, true},
		{"a_code_nobody_classified", true, true},
		{AgentOutcomeCheckFailedCode, true, false}, {AgentOutcomeCheckUnavailableCode, true, true},
	} {
		if got := AgentRunPlatformFault(tc.code, tc.reported); got != tc.want {
			t.Errorf("%q (reported %v) is a platform fault: %v, want %v", tc.code, tc.reported, got, tc.want)
		}
	}
}

// Every code the sources can end a run with must be classified: a missing one
// would make the run free, or charge a customer for Gregale's failure once
// someone guesses.
func TestAgentRunOutcomesAreClassified(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		body, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	files, err := filepath.Glob("../agentd/*.go")
	if err != nil {
		t.Fatal(err)
	}
	var agentd strings.Builder
	for _, file := range files {
		name := filepath.Base(file)
		if !strings.HasSuffix(name, "_test.go") && !strings.Contains(name, "sandbox") {
			agentd.WriteString(read("agentd/" + name))
		}
	}
	var updates strings.Builder
	for _, query := range strings.Split(read("state/agents/queries.sql"), "-- name: ") {
		if strings.Contains(query, "UPDATE agent_runs ") {
			updates.WriteString(query)
		}
	}
	for name, src := range map[string]struct {
		text, pattern string
		atLeast       int
	}{
		"agentd's own codes":  {agentd.String(), `(?:agentstore\.Finish\{[^}]*OutcomeCode: |\boutcome[A-Z]\w* += +)"([a-z_]+)"`, 8},
		"the guest's codes":   {read("agentrunproto/protocol.go"), `\bFailure[A-Z]\w* += +"([a-z_]+)"`, 7},
		"finished deliveries": {read("state/agents/deliveries.go"), `params\.State, params\.OutcomeCode[^\n]*State(?:Failed|Cancelled), optText\("([a-z_]+)"\)`, 3},
		"shared codes":        {read("api/agent_results.go"), `\bAgentOutcome[A-Z]\w* += +"([a-z_]+)"`, 2},
		"queries":             {updates.String(), `outcome_code='([a-z_]+)'`, 3},
	} {
		found := regexp.MustCompile(src.pattern).FindAllStringSubmatch(src.text, -1)
		if len(found) < src.atLeast {
			t.Errorf("%s: found %d codes, want at least %d; the pattern no longer matches the source", name, len(found), src.atLeast)
		}
		for _, m := range found {
			if !AgentRunOutcomeClassified(m[1]) {
				t.Errorf("%s: outcome code %q is not in agentRunOutcomes: say whether Gregale ends a run with it", name, m[1])
			}
		}
	}
}

// adr: 20261224190100 — the agent spent its budget or missed its schema, so
// the offer decides whether the run is charged.
func TestBudgetAndSchemaStopsAreNotGregalesFault(t *testing.T) {
	for _, code := range []string{AgentOutcomeBudgetExhausted, AgentOutcomeResultSchema} {
		if AgentRunPlatformFault(code, true) || AgentRunPlatformFault(code, false) {
			t.Errorf("%s counts as Gregale's fault", code)
		}
	}
}

// adr: 20261227160000 §3 — no prompt changes what an image holds.
func TestPromptOutcomesLeaveOutAnUnsupportedImage(t *testing.T) {
	if !slices.Contains(AgentRunJudgingOutcomes(), "agent_image_unsupported") || slices.Contains(AgentRunPromptOutcomes(), "agent_image_unsupported") {
		t.Error("agent_image_unsupported must judge the agent, and take no prompt fix")
	}
}
