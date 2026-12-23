package insights

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func SavedRetentionAlertAccounts(ctx context.Context, store state.SavedRetentionAlertStore, reportID string, alert api.RetentionAlertSnapshot, segment int, cursor string) (api.RetentionAlertAccountsPage, error) {
	if !hasSavedRetentionSegment(alert, segment) {
		return api.RetentionAlertAccountsPage{}, state.ErrNotFound
	}
	after, err := accountCursor(cursor)
	if err != nil {
		return api.RetentionAlertAccountsPage{}, err
	}
	ids, total, err := store.ListSavedRetentionMissedAccounts(ctx, reportID, alert.ID, segment, after, analyticsAccountsPageSize+1)
	if err != nil {
		return api.RetentionAlertAccountsPage{}, err
	}
	days := 1
	if alert.Period == "week" {
		days = 7
	}
	from := alert.Current.From.AddDate(0, 0, alert.Checkpoint*days)
	counts := alert.Segments.Rows[segment].Current
	page := api.RetentionAlertAccountsPage{From: from, Until: from.AddDate(0, 0, days), Missed: counts.Eligible - counts.Returned,
		Total: total, Accounts: make([]api.RetentionAlertAccount, 0, min(len(ids), analyticsAccountsPageSize))}
	for _, id := range ids[:min(len(ids), analyticsAccountsPageSize)] {
		page.Accounts = append(page.Accounts, api.RetentionAlertAccount{CustomerID: id})
	}
	if len(ids) > analyticsAccountsPageSize {
		page.NextCursor = page.Accounts[len(page.Accounts)-1].CustomerID
	}
	return page, nil
}

func hasSavedRetentionSegment(alert api.RetentionAlertSnapshot, segment int) bool {
	return alert.MissedAccountsCaptured && alert.Unit == state.AnalyticsUnitCustomer && alert.Segments != nil &&
		segment >= 0 && segment < len(alert.Segments.Rows)
}
