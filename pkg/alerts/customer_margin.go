package alerts

// ADR-20261209093623 amendment 1: negative_margin_customers counts the
// account's customers whose month-to-date USD margin is below zero, from the
// check apid records hourly. A firing notification names the worst of them.

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (e *Evaluator) observeNegativeMargins(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	check, _, ok := e.readCustomerMargins(ctx, rule, 1)
	if !ok {
		return 0, false, skipDegraded
	}
	value := float64(check.NegativeCustomers)
	return value, compareFloat(value, rule.Comparison, rule.Threshold), ""
}

// negativeMarginNotes names the customers with the lowest margins. A read
// failure leaves the notification without notes.
func (e *Evaluator) negativeMarginNotes(ctx context.Context, rule state.AlertRule) []string {
	_, negatives, ok := e.readCustomerMargins(ctx, rule, api.CustomerMarginAlertMaxListed)
	if !ok {
		return nil
	}
	notes := make([]string, 0, len(negatives))
	for _, n := range negatives {
		notes = append(notes, routeAlertNote(negativeMarginNote(n)))
	}
	return notes
}

// readCustomerMargins reads the account's latest margin check. It is false
// when there is none, it is older than two check intervals (apid's pass
// stalled, so the count would be stale) or it ranked another month.
func (e *Evaluator) readCustomerMargins(ctx context.Context, rule state.AlertRule, limit int) (state.CustomerMarginCheck, []state.CustomerMarginNegative, bool) {
	store, ok := e.store.(state.CustomerMarginStore)
	if !ok {
		return state.CustomerMarginCheck{}, nil, false
	}
	check, negatives, found, err := store.CustomerMarginCheck(ctx, rule.AccountID, limit)
	if err != nil {
		e.log.Warn("alerts: read customer margins", "rule", rule.ID, "err", err)
		return check, nil, false
	}
	now := e.now().UTC()
	month := now.AddDate(0, 0, 1-now.Day()).Truncate(24 * time.Hour)
	if !found || now.Sub(check.CheckedAt) > 2*api.CustomerMarginCheckInterval || !check.PeriodStart.Equal(month) {
		return check, nil, false
	}
	return check, negatives, true
}

// negativeMarginNote names one customer and its month: margin, cost and
// revenue in USD.
func negativeMarginNote(n state.CustomerMarginNegative) string {
	name := n.Name
	if n.ExternalRef != "" {
		name += " (ref:" + n.ExternalRef + ")"
	}
	return fmt.Sprintf("%s margin %s: cost %s, revenue %s", name, usdMillicents(n.MarginMillicents),
		usdMillicents(n.CostMillicents), usdMillicents(n.RevenueMillicents))
}

// usdMillicents formats millicents of USD to the cent, rounded toward zero.
func usdMillicents(v int64) string {
	sign := ""
	if v < 0 {
		sign, v = "-", -v
	}
	cents := v / 1_000
	return fmt.Sprintf("%sUSD %d.%02d", sign, cents/100, cents%100)
}
