//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261213134307 — purging an app keeps its API monetization statements,
// invoice handoffs, credit grants and applications, and credit-pack purchases,
// and drops its consumers; deleting the account erases the billing records too.
func TestPgAPIConsumerBillingSurvivesAppPurge(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	consumer, err := store.CreateAPIConsumer(ctx, accountID, appID, "retained-consumer", "Retained customer")
	if err != nil {
		t.Fatalf("CreateAPIConsumer: %v", err)
	}
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	statement, _, err := store.CreateAPIConsumerUsageStatement(ctx, state.APIConsumerUsageStatementInput{
		AccountID: accountID, AppID: appID, ConsumerID: consumer.ID, Revision: 1,
		PeriodStart: start, PeriodEnd: start.Add(time.Hour), Currency: "USD",
		BillableUnits: 4, AmountMillicents: 100, Priced: true, AsOf: time.Now().UTC(),
		Buckets: []state.APIConsumerUsageStatementBucket{{
			WindowStart: start, BillableUnits: 4, RateCardID: uuid.NewString(),
			Currency: "USD", PriceMillicentsPerUnit: 25, AmountMillicents: 100,
		}},
	})
	if err != nil {
		t.Fatalf("CreateAPIConsumerUsageStatement: %v", err)
	}
	if _, _, err := store.FinalizeAPIConsumerUsageStatement(ctx, accountID, appID, consumer.ID, statement.ID); err != nil {
		t.Fatalf("FinalizeAPIConsumerUsageStatement: %v", err)
	}
	if _, _, err := store.CreateAPIConsumerUsageStatementHandoff(ctx, state.APIConsumerUsageStatementHandoffInput{
		AccountID: accountID, AppID: appID, ConsumerID: consumer.ID,
		StatementID: statement.ID, ExternalInvoiceID: "INV-retained",
	}); err != nil {
		t.Fatalf("CreateAPIConsumerUsageStatementHandoff: %v", err)
	}
	grantID := uuid.NewString()
	for _, seed := range []struct {
		name, query string
		args        []any
	}{
		{"grant", `insert into api_consumer_credit_grants (id, account_id, app_id, consumer_id, currency, amount_millicents, remaining_millicents)
			values ($1, $2, $3, $4, 'USD', 500, 400)`, []any{grantID, accountID, appID, consumer.ID}},
		{"application", `insert into api_consumer_credit_applications (grant_id, statement_id, account_id, amount_millicents)
			values ($1, $2, $3, 100)`, []any{grantID, statement.ID, accountID}},
		{"purchase", `insert into api_consumer_credit_purchases (id, account_id, app_id, consumer_id, pack_id, label, currency,
			amount_millicents, amount_minor, return_url, stripe_customer, stripe_session, livemode, status, expires_at, next_check_at)
			values ($1, $2, $3, $4, 'small', 'Small pack', 'USD', 500, 5, 'https://example.com/back', 'cus_retained', 'cs_retained', true,
			'credited', now() + interval '1 day', now() + interval '1 day')`, []any{uuid.NewString(), accountID, appID, consumer.ID}},
	} {
		if _, err := pool.Exec(ctx, seed.query, seed.args...); err != nil {
			t.Fatalf("seed %s: %v", seed.name, err)
		}
	}

	counts := func() map[string]int {
		t.Helper()
		out := map[string]int{}
		for name, query := range map[string]string{
			"statements":   `select count(*) from api_consumer_usage_statements where app_id = $1`,
			"handoffs":     `select count(*) from api_consumer_usage_statement_handoffs where app_id = $1`,
			"grants":       `select count(*) from api_consumer_credit_grants where app_id = $1`,
			"applications": `select count(*) from api_consumer_credit_applications a join api_consumer_credit_grants g on g.id = a.grant_id where g.app_id = $1`,
			"purchases":    `select count(*) from api_consumer_credit_purchases where app_id = $1`,
			"consumers":    `select count(*) from api_consumers where app_id = $1`,
		} {
			var n int
			if err := pool.QueryRow(ctx, query, appID).Scan(&n); err != nil {
				t.Fatalf("count %s: %v", name, err)
			}
			out[name] = n
		}
		return out
	}
	before := counts()
	for name, n := range before {
		if n != 1 {
			t.Fatalf("seeded rows = %v, want one %s", before, name)
		}
	}

	if _, err := store.ScheduleAppDeletion(ctx, appID, time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := store.ClaimAppDeletion(ctx, appID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteAppPermanently(ctx, appID); err != nil {
		t.Fatalf("purge an app with API monetization billing: %v", err)
	}
	after := counts()
	for _, kept := range []string{"statements", "handoffs", "grants", "applications", "purchases"} {
		if after[kept] != before[kept] {
			t.Fatalf("app purge erased %s: %v, before %v", kept, after, before)
		}
	}
	if after["consumers"] != 0 {
		t.Fatalf("app purge kept the consumer: %v", after)
	}

	if err := store.MarkAccountDeletionPending(ctx, accountID); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteAccount(ctx, accountID); err != nil {
		t.Fatal(err)
	}
	for name, n := range counts() {
		if n != 0 {
			t.Fatalf("account deletion kept %d %s", n, name)
		}
	}
}
