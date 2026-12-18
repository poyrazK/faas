package outbound

// adr: 20261207081550 — a settled AI call keeps its cost below a millicent
// and its caller/model day counts a millicent each time the remainders fill
// one, in every total the call adds to; reservations still round up.

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPriceExactCostKeepsTheRemainder(t *testing.T) {
	// USD 1 per million tokens in and out: 100,000 millicents per million.
	dollar := AIPrice{ModelPrefix: "m", Input: 100_000, Output: 100_000}
	for _, tc := range []struct {
		name      string
		price     AIPrice
		usage     AIUsage
		want      aiExactCost
		roundedUp int64
	}{
		{name: "the load test's call, 4.2 millicents", price: dollar,
			usage: AIUsage{Known: true, InputTokens: 12, OutputTokens: 30},
			want:  aiExactCost{Millicents: 4, Fraction: aiCostFractionScale / 5}, roundedUp: 5},
		{name: "a whole number of millicents", price: dollar,
			usage: AIUsage{Known: true, InputTokens: 10, OutputTokens: 30},
			want:  aiExactCost{Millicents: 4}, roundedUp: 4},
		{name: "less than a millicent", price: AIPrice{ModelPrefix: "m", Input: 10_000, Output: 40_000},
			usage: AIUsage{Known: true, InputTokens: 9, OutputTokens: 4},
			want:  aiExactCost{Fraction: aiCostFractionScale / 4}, roundedUp: 1},
		{name: "unknown usage costs nothing", price: dollar,
			usage: AIUsage{InputTokens: 12, OutputTokens: 30}},
		{name: "a cost past the ceiling is the ceiling, whole",
			price: AIPrice{ModelPrefix: "m", Output: api.MaxOutboundAICostMillicents},
			usage: AIUsage{Known: true, OutputTokens: 3 * api.OutboundAIMaxTokensPerResponse},
			want:  aiExactCost{Millicents: api.MaxOutboundAICostMillicents}, roundedUp: api.MaxOutboundAICostMillicents},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := priceExactCost(tc.price, tc.usage)
			if got != tc.want {
				t.Fatalf("priceExactCost = %+v, want %+v", got, tc.want)
			}
			if up := priceCostMillicents(tc.price, tc.usage); up != tc.roundedUp {
				t.Fatalf("priceCostMillicents (reservations) = %d, want %d", up, tc.roundedUp)
			}
		})
	}
}

func TestCostFractionScaleMatchesItsSQL(t *testing.T) {
	// The settlement SQL and the migration's check spell the scale out.
	if aiCostFractionScale != 60_000_000 {
		t.Fatalf("aiCostFractionScale = %d; the settlement SQL and the cost_fraction check use 60000000", aiCostFractionScale)
	}
}

func TestUsageRecordRejectsAnInvalidCostFraction(t *testing.T) {
	base := AIUsageRecord{IntegrationID: uuid.NewString(), Caller: uuid.NewString(), Outcome: AIUsageOutcomeKnown,
		Usage: AIUsage{Model: "m", Known: true, InputTokens: 1}}
	for _, tc := range []struct {
		name          string
		whole, remain int64
	}{
		{"negative", 1, -1},
		{"a whole millicent", 1, aiCostFractionScale},
		{"past the ceiling", api.MaxOutboundAICostMillicents, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := base
			record.CostMillicents, record.CostFraction = tc.whole, tc.remain
			if err := validateAIUsageRecord(record); err == nil {
				t.Fatalf("a record costing %d and %d/%d was accepted", tc.whole, tc.remain, aiCostFractionScale)
			}
		})
	}
}

// carriedCall is the load test's call: 4.2 millicents, so five of them
// settle at 4, 4, 4, 4 and 5.
func carriedCall(integrationID, appID, accountID string) AIUsageRecord {
	return AIUsageRecord{IntegrationID: integrationID, Caller: appID, Outcome: AIUsageOutcomeKnown,
		Usage:          AIUsage{Model: "gpt-4o", Known: true, InputTokens: 12, OutputTokens: 30},
		CostMillicents: 4, CostFraction: aiCostFractionScale / 5, EndUser: "user-1",
		Log: &AIRequestLog{Status: http.StatusOK, Attempts: 1},
		Export: &AILogExport{AppID: appID, AccountID: accountID,
			Line: `{"source":"gregale.ai","model":"gpt-4o","cost_millicents":4,"duration_ms":7}`}}
}

var exportedCost = regexp.MustCompile(`"cost_millicents":(\d+),`)

// exportedCosts reads the cost of each exported line.
func exportedCosts(t *testing.T, lines []string) []int64 {
	t.Helper()
	var costs []int64
	for _, line := range lines {
		match := exportedCost.FindAllStringSubmatch(line, -1)
		if len(match) != 1 {
			t.Fatalf("export line %s has %d cost fields", line, len(match))
		}
		cost, _ := strconv.ParseInt(match[0][1], 10, 64)
		costs = append(costs, cost)
	}
	return costs
}

func TestMemorySettlementCarriesTheCostRemainder(t *testing.T) {
	ctx := context.Background()
	backend := NewMemoryBackend()
	integrationID, appID, accountID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	var reported []int64
	for range 5 {
		record := carriedCall(integrationID, appID, accountID)
		var settled int64
		record.settledCost = &settled
		if _, err := backend.RecordAIUsageAlerts(ctx, record); err != nil {
			t.Fatal(err)
		}
		reported = append(reported, settled)
	}
	if !slices.Equal(reported, []int64{4, 4, 4, 4, 5}) {
		t.Fatalf("reported settled costs = %v, want [4 4 4 4 5]", reported)
	}
	rollup, _ := backend.AIUsageRollup(integrationID, appID, "gpt-4o")
	user, _ := backend.AIUserUsage(integrationID, "user-1")
	daily := backend.states[integrationID].dailyAICost
	if rollup.CostMillicents != 21 || user.CostMillicents != 21 || daily != 21 {
		t.Fatalf("five calls of 4.2 millicents settled as rollup %d, end user %d, daily cap %d; want 21 each",
			rollup.CostMillicents, user.CostMillicents, daily)
	}
	if got := backend.states[integrationID].aiCostFractions[memoryAIUsageKey{caller: appID, model: "gpt-4o"}]; got != 0 {
		t.Fatalf("remainder after five fifths = %d, want 0", got)
	}
	var lines []string
	for _, export := range backend.AILogExports() {
		lines = append(lines, export.Line)
	}
	if got := exportedCosts(t, lines); len(got) != 5 || got[0] != 4 || got[3] != 4 || got[4] != 5 {
		t.Fatalf("exported costs = %v, want [4 4 4 4 5]", got)
	}
}

func TestPostgresSettlementCarriesTheCostRemainder(t *testing.T) {
	f := newAIPreviewFixture(t, okChatCompletion, state.OutboundAIPolicy{RequestLogEnabled: true})
	ctx := context.Background()
	backend, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	// Admission creates the counters' state row.
	decision, err := backend.Admit(ctx, f.spec())
	if err != nil || !decision.Granted {
		t.Fatalf("admission = %+v, %v", decision, err)
	}
	var reported []int64
	for i := range 5 {
		record := carriedCall(f.offer.ID, f.app.ID, f.account.ID)
		if i == 0 {
			record.LeaseID = decision.LeaseID
		}
		var settled int64
		record.settledCost = &settled
		if _, err := backend.RecordAIUsageAlerts(ctx, record); err != nil {
			t.Fatal(err)
		}
		reported = append(reported, settled)
	}
	if !slices.Equal(reported, []int64{4, 4, 4, 4, 5}) {
		t.Fatalf("reported settled costs = %v, want [4 4 4 4 5]", reported)
	}
	var rollup, fraction, daily, monthly, user, logged int64
	if err := f.pool.QueryRow(ctx, `
		SELECT (SELECT cost_millicents FROM outbound_ai_usage_daily WHERE integration_id = $1),
		       (SELECT cost_fraction FROM outbound_ai_usage_daily WHERE integration_id = $1),
		       (SELECT daily_ai_cost_millicents FROM outbound_admission_state WHERE integration_id = $1),
		       (SELECT monthly_ai_cost_millicents FROM outbound_admission_state WHERE integration_id = $1),
		       (SELECT cost_millicents FROM outbound_ai_user_usage_daily WHERE integration_id = $1),
		       (SELECT sum(cost_millicents)::bigint FROM outbound_ai_request_log WHERE integration_id = $1)`, f.offer.ID).
		Scan(&rollup, &fraction, &daily, &monthly, &user, &logged); err != nil {
		t.Fatal(err)
	}
	if rollup != 21 || fraction != 0 || daily != 21 || monthly != 21 || user != 21 || logged != 21 {
		t.Fatalf("five calls of 4.2 millicents settled as rollup %d (+%d), daily %d, monthly %d, end user %d, logged %d; want 21 each",
			rollup, fraction, daily, monthly, user, logged)
	}
	rows, err := f.pool.Query(ctx, `SELECT line FROM outbound_ai_log_exports WHERE app_id = $1 ORDER BY id`, f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if got := exportedCosts(t, lines); len(got) != 5 || got[0] != 4 || got[3] != 4 || got[4] != 5 {
		t.Fatalf("exported costs = %v, want [4 4 4 4 5]", got)
	}
	// The setting is transaction-local: nothing outside a settlement sees it.
	var leaked string
	if err := f.pool.QueryRow(ctx, `SELECT COALESCE(current_setting('faas.ai_call_cost_millicents', true), '')`).Scan(&leaked); err != nil || leaked != "" {
		t.Fatalf("the settled cost setting outlived its transaction: %q, %v", leaked, err)
	}
}
