package state

import (
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// PlatformTenantAIAmount is AI gateway cost billed with a markup
// (ADR-20261212122309 slice 6): cost × (10,000 + markup) / 10,000, rounded
// half up. ok is false when the markup is out of range or the amount
// overflows.
func PlatformTenantAIAmount(costMillicents, markupBasisPoints int64) (int64, bool) {
	if costMillicents < 0 || markupBasisPoints < 0 || markupBasisPoints > api.PlatformTenantAIMarkupMaxBasisPoints {
		return 0, false
	}
	factor := 10_000 + markupBasisPoints
	if costMillicents > (maxAPIConsumerUsageStatementInt64-5_000)/factor {
		return 0, false
	}
	return (costMillicents*factor + 5_000) / 10_000, true
}

// PlatformTenantAILineKey groups AI minutes into one statement line: one
// per calling app, integration and pricing card.
func PlatformTenantAILineKey(appID, integrationID, cardID string) string {
	return appID + "\x00" + integrationID + "\x00" + cardID
}

type platformTenantAIGroup struct {
	tokens, cost, markup int64
	start, end           time.Time
}

// splitPlatformTenantAIStatement checks a revision's AI lines against its AI
// coverage: each line is one app, integration and card, its units are the
// group's tokens, and its amount is the group's cost with the card's markup,
// rounded once. It returns the revision without them, for the request
// statement rules, and whether it had any.
func splitPlatformTenantAIStatement(in PlatformTenantStatementInput) (PlatformTenantStatementInput, bool, error) {
	rest := in
	rest.Lines, rest.AICoverage = nil, nil
	groups := map[string]*platformTenantAIGroup{}
	seenMinutes := map[string]bool{}
	for _, minute := range in.AICoverage {
		if !validPlatformTenantAISource(minute.AppID, minute.IntegrationID) || uuid.Validate(minute.PlatformTenantRateCardID) != nil ||
			minute.WindowStart.Before(in.PeriodStart) || !minute.WindowStart.Before(in.PeriodEnd) ||
			!minute.WindowStart.Equal(minute.WindowStart.UTC().Truncate(time.Minute)) ||
			minute.Tokens < 0 || minute.CostMillicents < 0 || minute.Tokens+minute.CostMillicents == 0 ||
			minute.MarkupBasisPoints < 0 || minute.MarkupBasisPoints > api.PlatformTenantAIMarkupMaxBasisPoints {
			return rest, false, ErrInvalidArgument
		}
		minuteKey := minute.AppID + "\x00" + minute.IntegrationID + "\x00" + minute.WindowStart.Format(time.RFC3339)
		if seenMinutes[minuteKey] {
			return rest, false, ErrInvalidArgument
		}
		seenMinutes[minuteKey] = true
		key := PlatformTenantAILineKey(minute.AppID, minute.IntegrationID, minute.PlatformTenantRateCardID)
		group := groups[key]
		if group == nil {
			group = &platformTenantAIGroup{markup: minute.MarkupBasisPoints, start: minute.WindowStart, end: minute.WindowStart.Add(time.Minute)}
			groups[key] = group
		}
		if group.markup != minute.MarkupBasisPoints || !addsWithin(group.tokens, minute.Tokens) || !addsWithin(group.cost, minute.CostMillicents) {
			return rest, false, ErrInvalidArgument
		}
		group.tokens += minute.Tokens
		group.cost += minute.CostMillicents
		if minute.WindowStart.Before(group.start) {
			group.start = minute.WindowStart
		}
		if end := minute.WindowStart.Add(time.Minute); end.After(group.end) {
			group.end = end
		}
	}
	var units, amount int64
	lines := 0
	for _, line := range in.Lines {
		if line.AIIntegrationID == "" {
			rest.Lines = append(rest.Lines, line)
			continue
		}
		lines++
		group := groups[PlatformTenantAILineKey(line.AppID, line.AIIntegrationID, line.PlatformTenantRateCardID)]
		if group == nil || line.ConsumerID != "" || line.SurfaceID != "" || line.JWTAuthorizationRuleID != "" ||
			line.RateCardID != "" || line.PriceMillicentsPerUnit != 0 ||
			line.Currency != api.BillingCurrency || in.Currency != api.BillingCurrency ||
			line.BillableUnits != group.tokens || !line.WindowStart.Equal(group.start) || !line.WindowEnd.Equal(group.end) {
			return rest, false, ErrInvalidArgument
		}
		want, ok := PlatformTenantAIAmount(group.cost, group.markup)
		if !ok || line.AmountMillicents != want || !addsWithin(units, line.BillableUnits) || !addsWithin(amount, line.AmountMillicents) {
			return rest, false, ErrInvalidArgument
		}
		units += line.BillableUnits
		amount += line.AmountMillicents
	}
	if lines != len(groups) {
		return rest, false, ErrInvalidArgument
	}
	if lines == 0 {
		return in, false, nil
	}
	rest.BillableUnits -= units
	rest.AmountMillicents -= amount
	priced := len(rest.Fees) > 0
	for _, line := range rest.Lines {
		priced = priced || line.RateCardID != "" || line.PlatformTenantRateCardID != ""
	}
	if !priced {
		// The AI lines alone set the currency.
		rest.Currency = ""
	}
	return rest, true, nil
}

func validPlatformTenantAISource(appID, integrationID string) bool {
	if appID != "" && uuid.Validate(appID) != nil {
		return false
	}
	return uuid.Validate(integrationID) == nil
}

type memPlatformTenantAIUsage struct {
	accountID, tenantID string
	minute              PlatformTenantAIUsageMinute
}

// SeedPlatformTenantAIUsage adds one minute of a tenant's AI gateway use, as
// outboundd's settlement does in PostgreSQL. Development and tests only.
func (m *MemStore) SeedPlatformTenantAIUsage(accountID, tenantID string, minute PlatformTenantAIUsageMinute) {
	m.mu.Lock()
	defer m.mu.Unlock()
	minute.WindowStart = minute.WindowStart.UTC().Truncate(time.Minute)
	m.platformTenantAIUsage = append(m.platformTenantAIUsage, memPlatformTenantAIUsage{accountID: accountID, tenantID: tenantID, minute: minute})
}

// planPlatformTenantAIUsageLocked mirrors planPlatformTenantAIUsage.
func (m *MemStore) planPlatformTenantAIUsageLocked(accountID, tenantID string, start, end time.Time) ([]PlatformTenantAIUsageMinute, error) {
	key := func(appID, integrationID string, at time.Time) string {
		return appID + "\x00" + integrationID + "\x00" + at.UTC().Format(time.RFC3339)
	}
	delta := map[string]PlatformTenantAIUsageMinute{}
	add := func(minute PlatformTenantAIUsageMinute, sign int64) {
		k := key(minute.AppID, minute.IntegrationID, minute.WindowStart)
		sum := delta[k]
		sum.AppID, sum.IntegrationID, sum.WindowStart = minute.AppID, minute.IntegrationID, minute.WindowStart.UTC()
		sum.Tokens += sign * minute.Tokens
		sum.CostMillicents += sign * minute.CostMillicents
		delta[k] = sum
	}
	for _, row := range m.platformTenantAIUsage {
		if row.accountID == accountID && row.tenantID == tenantID && !row.minute.WindowStart.Before(start) && row.minute.WindowStart.Before(end) {
			add(row.minute, 1)
		}
	}
	for _, statement := range m.platformTenantStatements {
		if statement.AccountID != accountID || statement.TenantID != tenantID || statement.Status != APIConsumerUsageStatementFinalized ||
			!statement.PeriodStart.Equal(start) || !statement.PeriodEnd.Equal(end) {
			continue
		}
		for _, covered := range statement.AICoverage {
			add(covered.PlatformTenantAIUsageMinute, -1)
		}
	}
	out := make([]PlatformTenantAIUsageMinute, 0, len(delta))
	for _, minute := range delta {
		if minute.Tokens < 0 || minute.CostMillicents < 0 {
			return nil, ErrPlatformTenantUsageRegressed
		}
		if minute.Tokens != 0 || minute.CostMillicents != 0 {
			out = append(out, minute)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return key(out[i].AppID, out[i].IntegrationID, out[i].WindowStart) < key(out[j].AppID, out[j].IntegrationID, out[j].WindowStart)
	})
	return out, nil
}

// tenantRequestCardAtLocked is the tenant's request card in force at minute.
func (m *MemStore) tenantRequestCardAtLocked(tenantID string, minute time.Time) (PlatformTenantRateCard, bool) {
	var current PlatformTenantRateCard
	found := false
	for _, card := range m.platformTenantRateCards {
		if card.TenantID != tenantID || !card.PricesRequests() || card.EffectiveFrom.After(minute) {
			continue
		}
		if !found || card.EffectiveFrom.After(current.EffectiveFrom) {
			current, found = card, true
		}
	}
	return current, found
}
