package market

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state/market/sqlc"
)

// ServiceSales is one of a publisher's services over a period. Money is net
// of refunds, except Refunded. AppID is empty once the app is gone.
type ServiceSales struct {
	Name, Kind, State, AppID, App       string
	Price                               market.Price
	Sales, Refunded, Fees, Earned       int64
	Calls, Succeeded, Failed, Unmetered int64
	// Charged and Units count the calls that are still charged.
	Charged, Units int64
	// Busy is how long the calls ran, and FailedBusy the failed ones' part.
	Busy, FailedBusy time.Duration
}

// ServiceSales returns what each of the publisher's services did in
// [since, until).
func (s *Store) ServiceSales(ctx context.Context, accountID string, since, until time.Time) ([]ServiceSales, error) {
	rows, err := s.q.ServiceSales(ctx, s.pool, sqlc.ServiceSalesParams{AccountID: accountID, Since: ts(since), Until: ts(until)})
	if err != nil {
		return nil, fmt.Errorf("read market service sales: %w", err)
	}
	out := make([]ServiceSales, 0, len(rows))
	for _, r := range rows {
		price, err := decodePrice(r.Price)
		if err != nil {
			return nil, err
		}
		out = append(out, ServiceSales{Name: r.Name, Kind: r.Kind, State: r.State, AppID: r.AppID, App: r.App, Price: price,
			Sales: r.Sales, Refunded: r.Refunded, Fees: r.Fees, Earned: r.Earned,
			Calls: r.Calls, Succeeded: r.Succeeded, Failed: r.Failed, Unmetered: r.Unmetered, Charged: r.Charged, Units: r.Units,
			Busy: time.Duration(r.BusyMs) * time.Millisecond, FailedBusy: time.Duration(r.FailedMs) * time.Millisecond})
	}
	return out, nil
}

// AISpend returns what the account's AI gateway calls cost on the UTC days of
// [since, until), by calling app and by usage tag. An app or tag without
// spend is left out.
func (s *Store) AISpend(ctx context.Context, accountID string, appIDs, tags []string, since, until time.Time) (byApp, byTag map[string]int64, err error) {
	from, to := day(since), day(until)
	apps, err := s.q.AppAISpend(ctx, s.pool, sqlc.AppAISpendParams{AccountID: accountID, AppIds: appIDs, Since: from, Until: to})
	if err != nil {
		return nil, nil, fmt.Errorf("read AI spend by app: %w", err)
	}
	tagged, err := s.q.TaggedAISpend(ctx, s.pool, sqlc.TaggedAISpendParams{AccountID: accountID, Tags: tags, Since: from, Until: to})
	if err != nil {
		return nil, nil, fmt.Errorf("read AI spend by tag: %w", err)
	}
	byApp, byTag = make(map[string]int64, len(apps)), make(map[string]int64, len(tagged))
	for _, r := range apps {
		byApp[r.AppID] = r.Millicents
	}
	for _, r := range tagged {
		byTag[r.Tag] = r.Millicents
	}
	return byApp, byTag, nil
}

func day(t time.Time) pgtype.Date { return pgtype.Date{Time: t.UTC(), Valid: true} }
