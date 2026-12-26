package billing

import (
	"fmt"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// TenantAIMarkupAt is the request card in force at minute when it sets an
// AI markup (ADR-20261212122309 slice 6). ok is false when no request card
// is in force or the one in force sets none: that minute's AI use is not
// billed.
func TenantAIMarkupAt(cards []state.PlatformTenantRateCard, minute time.Time) (state.PlatformTenantRateCard, bool) {
	requestCards := make([]state.PlatformTenantRateCard, 0, len(cards))
	for _, card := range sortedTenantCards(cards) {
		if card.PricesRequests() {
			requestCards = append(requestCards, card)
		}
	}
	card := tenantCardAt(requestCards, minute)
	if card == nil || card.AIMarkupBasisPoints == nil {
		return state.PlatformTenantRateCard{}, false
	}
	return *card, true
}

// AddTenantAIStatementLines bills AI gateway minutes on a tenant revision:
// one line per calling app, integration and card, whose units are tokens
// and whose amount is the cost with the card's markup, rounded once. A
// minute without a markup in force stays unbilled and uncovered. It returns
// whether it added any line.
func AddTenantAIStatementLines(in *state.PlatformTenantStatementInput, delta []state.PlatformTenantAIUsageMinute,
	cards []state.PlatformTenantRateCard) (bool, error) {
	type group struct {
		line state.PlatformTenantStatementLine
		cost int64
		bp   int64
	}
	groups := map[string]*group{}
	for _, minute := range delta {
		if minute.Tokens <= 0 && minute.CostMillicents <= 0 {
			continue
		}
		card, ok := TenantAIMarkupAt(cards, minute.WindowStart)
		if !ok {
			continue
		}
		key := state.PlatformTenantAILineKey(minute.AppID, minute.IntegrationID, card.ID)
		g := groups[key]
		if g == nil {
			g = &group{bp: *card.AIMarkupBasisPoints, line: state.PlatformTenantStatementLine{AppID: minute.AppID,
				AIIntegrationID: minute.IntegrationID, PlatformTenantRateCardID: card.ID, Currency: api.BillingCurrency,
				WindowStart: minute.WindowStart, WindowEnd: minute.WindowStart.Add(time.Minute)}}
			groups[key] = g
		}
		if !addsWithinInt64(g.line.BillableUnits, minute.Tokens) || !addsWithinInt64(g.cost, minute.CostMillicents) {
			return false, fmt.Errorf("platform tenant AI line overflow")
		}
		g.line.BillableUnits += minute.Tokens
		g.cost += minute.CostMillicents
		if minute.WindowStart.Before(g.line.WindowStart) {
			g.line.WindowStart = minute.WindowStart
		}
		if end := minute.WindowStart.Add(time.Minute); end.After(g.line.WindowEnd) {
			g.line.WindowEnd = end
		}
		in.AICoverage = append(in.AICoverage, state.PlatformTenantStatementAICoverage{PlatformTenantAIUsageMinute: minute,
			PlatformTenantRateCardID: card.ID, MarkupBasisPoints: *card.AIMarkupBasisPoints})
	}
	if len(groups) == 0 {
		return false, nil
	}
	if in.Currency != "" && in.Currency != api.BillingCurrency {
		return false, ErrMixedTenantCurrency
	}
	in.Currency = api.BillingCurrency
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		g := groups[key]
		amount, ok := state.PlatformTenantAIAmount(g.cost, g.bp)
		if !ok {
			return false, fmt.Errorf("platform tenant AI line overflow")
		}
		g.line.AmountMillicents = amount
		if !addsWithinInt64(in.BillableUnits, g.line.BillableUnits) || !addsWithinInt64(in.AmountMillicents, amount) {
			return false, fmt.Errorf("platform tenant statement total overflow")
		}
		in.BillableUnits += g.line.BillableUnits
		in.AmountMillicents += amount
		in.Lines = append(in.Lines, g.line)
	}
	return true, nil
}

// WithoutTenantAILines drops AI and agent lines from earlier revisions, for
// the request pricing that diffs against their lines: AI lines are billed
// from AI coverage and agent lines from run charges, and neither is ever
// re-priced.
func WithoutTenantAILines(statements []state.PlatformTenantStatement) []state.PlatformTenantStatement {
	out := make([]state.PlatformTenantStatement, 0, len(statements))
	for _, statement := range statements {
		lines := make([]state.PlatformTenantStatementLine, 0, len(statement.Lines))
		for _, line := range statement.Lines {
			if line.AIIntegrationID == "" && !line.AgentLine() {
				lines = append(lines, line)
			}
		}
		statement.Lines = lines
		out = append(out, statement)
	}
	return out
}
