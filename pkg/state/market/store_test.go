package market_test

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/market"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

const (
	seller   = "11111111-1111-1111-1111-111111111111"
	buyer    = "22222222-2222-2222-2222-222222222222"
	app      = "33333333-3333-3333-3333-333333333333"
	buyerApp = "44444444-4444-4444-4444-444444444444"
	org      = "55555555-5555-5555-5555-555555555555"
	other    = "66666666-6666-6666-6666-666666666666"
)

var now = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func open(t *testing.T) (*marketstore.Store, *pgxpool.Pool) {
	t.Helper()
	pool := pgtest.Open(t)
	names, err := migrations.FS.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var up string
	for _, n := range names {
		if strings.HasSuffix(n.Name(), "_service_marketplace.sql") {
			raw, err := migrations.FS.ReadFile(n.Name())
			if err != nil {
				t.Fatal(err)
			}
			up, _, _ = strings.Cut(string(raw), "-- +goose Down")
		}
	}
	for _, q := range []string{`CREATE TABLE accounts (id uuid PRIMARY KEY);
		CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE, slug text NOT NULL, status text NOT NULL DEFAULT 'active', route_of_app_id uuid);
		CREATE TABLE invocations (id uuid PRIMARY KEY, state text NOT NULL, result jsonb, completed_at timestamptz);
		CREATE TABLE agent_handoffs (id uuid PRIMARY KEY, state text NOT NULL, finished_at timestamptz);
		CREATE TABLE orgs (id uuid PRIMARY KEY, personal_org boolean NOT NULL DEFAULT false, personal_owner_account_id uuid);
		CREATE TABLE org_memberships (org_id uuid NOT NULL, account_id uuid NOT NULL, removed_at timestamptz);`, up, up, // the second run proves replay
		`INSERT INTO accounts VALUES ('` + seller + `'),('` + buyer + `');
		INSERT INTO apps (id,account_id,slug) VALUES ('` + app + `','` + seller + `','docs'),('` + buyerApp + `','` + buyer + `','web');
		INSERT INTO orgs VALUES ('` + org + `',true,'` + buyer + `'),('` + other + `',false,NULL);`} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return marketstore.New(pool), pool
}

func publication(price market.Price) marketstore.Publication {
	return marketstore.Publication{AccountID: seller, App: "docs", Name: "doc-summary", Kind: market.KindRoute, Content: []byte(`{"title":"Summary"}`), Price: price, FeeBasisPoints: 1500}
}

func perCall(millicents int64) market.Price {
	return market.Price{Model: market.PerCall, Millicents: millicents}
}

// shop publishes a service at price and enables it for org.
func shop(t *testing.T, s *marketstore.Store, price market.Price, limit, credit int64) marketstore.Terms {
	t.Helper()
	ctx := t.Context()
	if _, err := s.CreatePublisher(ctx, seller, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	p, err := s.Publish(ctx, publication(price), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Subscribe(ctx, p.ListingID, buyer, org, "", limit); err != nil {
		t.Fatal(err)
	}
	if credit > 0 {
		if _, err := s.GrantCredit(ctx, uuid.NewString(), buyer, "", "test", credit); err != nil {
			t.Fatal(err)
		}
	}
	return terms(t, s, p.ListingID, now)
}

func terms(t *testing.T, s *marketstore.Store, listingID string, at time.Time) marketstore.Terms {
	t.Helper()
	out, err := s.Terms(t.Context(), org, listingID, at)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func wantBalance(t *testing.T, s *marketstore.Store, balance, reserved int64) {
	t.Helper()
	b, err := s.Balance(t.Context(), buyer)
	if err != nil || b.Balance != balance || b.Reserved != reserved {
		t.Fatalf("balance %+v, %v; want %d with %d reserved", b, err, balance, reserved)
	}
	if d, err := s.Drift(t.Context(), 10); err != nil || len(d) != 0 {
		t.Fatalf("drift %+v, %v", d, err)
	}
}

func TestCallIsChargedOnceAndRefundedOnce(t *testing.T) {
	s, _ := open(t)
	ctx := t.Context()
	tm := shop(t, s, perCall(2000), 10_000, 5000)
	id := uuid.NewString()
	if err := s.Reserve(ctx, id, tm, "", now, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.Reserve(ctx, id, tm, "", now, time.Minute); !errors.Is(err, marketstore.ErrCallExists) {
		t.Fatalf("a second reservation of one call: %v", err)
	}
	wantBalance(t, s, 5000, 2000)
	got, err := s.Settle(ctx, id, marketstore.Result{Outcome: market.Succeeded}, now)
	if err != nil || got != (marketstore.Receipt{Charged: 2000, Fee: 300, Units: 1}) {
		t.Fatalf("receipt %+v, %v", got, err)
	}
	if _, err := s.Settle(ctx, id, marketstore.Result{Outcome: market.Succeeded}, now); !errors.Is(err, marketstore.ErrNotOpen) {
		t.Fatalf("a second settlement: %v", err)
	}
	wantBalance(t, s, 3000, 0)
	if _, err := s.Refund(ctx, buyer, id, "", "no"); !errors.Is(err, marketstore.ErrNotFound) {
		t.Fatalf("a refund by someone else: %v", err)
	}
	if n, err := s.Refund(ctx, seller, id, "", "bad answer"); err != nil || n != 2000 {
		t.Fatalf("refund %d, %v", n, err)
	}
	if _, err := s.Refund(ctx, seller, id, "", "again"); !errors.Is(err, marketstore.ErrNotFound) {
		t.Fatalf("a second refund: %v", err)
	}
	wantBalance(t, s, 5000, 0)
	e, err := s.Earnings(ctx, seller, now.Add(-time.Hour), time.Now().Add(time.Hour))
	if err != nil || e != (marketstore.Earnings{Charges: 1, Refunds: 1}) {
		t.Fatalf("earnings %+v, %v", e, err)
	}
}

func TestFailedCallIsFree(t *testing.T) {
	s, _ := open(t)
	tm := shop(t, s, perCall(2000), 2000, 2000)
	for _, o := range []market.Outcome{market.Failed, market.Platform} {
		id := uuid.NewString()
		if err := s.Reserve(t.Context(), id, tm, "", now, time.Minute); err != nil {
			t.Fatalf("after a free call: %v", err)
		}
		if got, err := s.Settle(t.Context(), id, marketstore.Result{Outcome: o}, now); err != nil || got.Charged != 0 {
			t.Fatalf("%s: %+v, %v", o, got, err)
		}
	}
	wantBalance(t, s, 2000, 0)
}

func TestUnitsNeverPassTheReservation(t *testing.T) {
	s, _ := open(t)
	tm := shop(t, s, market.Price{Model: market.PerUnit, Millicents: 10, Unit: "pages", MaxUnitsPerCall: 100}, 5000, 5000)
	id := uuid.NewString()
	if err := s.Reserve(t.Context(), id, tm, "", now, time.Minute); err != nil {
		t.Fatal(err)
	}
	got, err := s.Settle(t.Context(), id, marketstore.Result{Outcome: market.Succeeded, Units: 1 << 40, Metered: true}, now)
	if err != nil || got != (marketstore.Receipt{Charged: 1000, Fee: 150, Units: 100}) {
		t.Fatalf("receipt %+v, %v", got, err)
	}
	wantBalance(t, s, 4000, 0)
}

// Many calls race for a limit, then for a balance, that has room for ten.
func TestParallelCallsCannotPassALimit(t *testing.T) {
	for name, tc := range map[string]struct{ limit, credit int64 }{
		"monthly limit": {10_000, 1_000_000}, "balance": {1_000_000, 10_000},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := open(t)
			tm := shop(t, s, perCall(1000), tc.limit, tc.credit)
			var admitted atomic.Int64
			var wg sync.WaitGroup
			for range 200 {
				wg.Go(func() {
					id := uuid.NewString()
					err := s.Reserve(t.Context(), id, tm, "", now, time.Minute)
					var limit *marketstore.LimitError
					switch {
					case err == nil:
						admitted.Add(1)
						if _, err := s.Settle(t.Context(), id, marketstore.Result{Outcome: market.Succeeded}, now); err != nil {
							t.Error(err)
						}
					case !errors.As(err, &limit) && !errors.Is(err, marketstore.ErrBalance):
						t.Error(err)
					}
				})
			}
			wg.Wait()
			if admitted.Load() != 10 {
				t.Fatalf("%d calls were admitted, want 10", admitted.Load())
			}
			wantBalance(t, s, tc.credit-10_000, 0)
		})
	}
}

func TestLostCallsAreReleased(t *testing.T) {
	s, _ := open(t)
	ctx := t.Context()
	tm := shop(t, s, perCall(1000), 1000, 1000)
	id := uuid.NewString()
	if err := s.Reserve(ctx, id, tm, "", now, time.Minute); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ReleaseExpired(ctx, now.Add(59*time.Second), 10); err != nil || n != 0 {
		t.Fatalf("released %d early, %v", n, err)
	}
	if n, err := s.ReleaseExpired(ctx, now.Add(time.Minute), 10); err != nil || n != 1 {
		t.Fatalf("released %d, %v", n, err)
	}
	if _, err := s.Settle(ctx, id, marketstore.Result{Outcome: market.Succeeded}, now); !errors.Is(err, marketstore.ErrNotOpen) {
		t.Fatalf("a late settlement: %v", err)
	}
	wantBalance(t, s, 1000, 0)
}

func TestPriceRiseWaitsForBuyers(t *testing.T) {
	s, pool := open(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO org_memberships VALUES ($1,$2,NULL)`, other, buyer); err != nil {
		t.Fatal(err)
	}
	id := shop(t, s, perCall(1000), 1, 0).ListingID
	publish := func(price int64, at time.Time) marketstore.Published {
		t.Helper()
		p, err := s.Publish(ctx, publication(perCall(price)), at)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	want := func(price int64, at time.Time) {
		t.Helper()
		if got := terms(t, s, id, at).Price.Millicents; got != price {
			t.Fatalf("at %s the buyer pays %d, want %d", at, got, price)
		}
	}
	due := now.Add(api.MarketPriceRiseNotice)
	if p := publish(3000, now); !p.ExistingFrom.Equal(due) {
		t.Fatalf("a rise applies from %s, want %s", p.ExistingFrom, due)
	}
	want(1000, due.Add(-time.Second))
	want(3000, due)
	// A buyer who joins after the rise pays it at once.
	if _, err := s.Subscribe(ctx, id, buyer, other, "", 1); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Terms(ctx, other, id, now); err != nil || got.Price.Millicents != 3000 {
		t.Fatalf("a new buyer pays %+v, %v", got.Price, err)
	}
	// A second, smaller rise replaces the first and starts its own notice.
	publish(2000, now.Add(24*time.Hour))
	want(1000, due)
	want(2000, due.Add(24*time.Hour))
	publish(500, now.Add(48*time.Hour))
	want(500, now.Add(48*time.Hour))
	want(500, due.Add(48*time.Hour))
}

func TestListingRules(t *testing.T) {
	s, pool := open(t)
	ctx := t.Context()
	id := shop(t, s, perCall(1000), 5000, 5000).ListingID
	if _, err := s.CreatePublisher(ctx, buyer, "acme", "Other"); !errors.Is(err, marketstore.ErrHandleTaken) {
		t.Errorf("a taken handle: %v", err)
	}
	foreign := publication(perCall(1))
	foreign.App = "web"
	if _, err := s.Publish(ctx, foreign, now); !errors.Is(err, marketstore.ErrNotFound) {
		t.Errorf("someone else's app: %v", err)
	}
	changed := publication(perCall(1))
	changed.Kind = market.KindMCP
	if _, err := s.Publish(ctx, changed, now); !errors.Is(err, marketstore.ErrKind) {
		t.Errorf("another kind: %v", err)
	}
	if _, err := s.Subscribe(ctx, id, seller, other, "", 1); !errors.Is(err, marketstore.ErrOwnListing) {
		t.Errorf("its own service: %v", err)
	}
	if _, err := s.Subscribe(ctx, id, buyer, org, "", 1); !errors.Is(err, marketstore.ErrSubscribed) {
		t.Errorf("a second subscription: %v", err)
	}
	if l, err := s.Listing(ctx, "acme", "doc-summary"); err != nil || l.ID != id || l.App != "docs" {
		t.Errorf("listing %+v, %v", l, err)
	}
	if own, err := s.OwnListings(ctx, seller); err != nil || len(own) != 1 || own[0].Buyers != 1 || own[0].App != "docs" {
		t.Errorf("own listings %+v, %v", own, err)
	}
	if subs, err := s.Subscriptions(ctx, org, now); err != nil || len(subs) != 1 || subs[0].Handle != "acme" || !subs[0].Available || subs[0].MonthlyLimit != 5000 {
		t.Errorf("subscriptions %+v, %v", subs, err)
	}
	tm := terms(t, s, id, now)
	if err := s.Suspend(ctx, id, "abuse"); err != nil {
		t.Fatal(err)
	}
	// A gateway with cached terms is still refused.
	if err := s.Reserve(ctx, uuid.NewString(), tm, "", now, time.Minute); !errors.Is(err, marketstore.ErrNotFound) {
		t.Errorf("a call to a suspended service: %v", err)
	}
	if _, err := s.Publish(ctx, publication(perCall(1)), now); !errors.Is(err, marketstore.ErrSuspended) {
		t.Errorf("publishing around a suspension: %v", err)
	}
	if err := s.Unpublish(ctx, seller, "doc-summary"); !errors.Is(err, marketstore.ErrNotFound) {
		t.Errorf("unpublishing a suspended service: %v", err)
	}
	if err := s.LiftSuspension(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(ctx, publication(perCall(1000)), now); err != nil {
		t.Fatal(err)
	}
	open := uuid.NewString()
	if err := s.Reserve(ctx, open, tm, "", now, time.Minute); err != nil {
		t.Fatal(err)
	}
	// The running call still settles after its app and subscription are gone.
	if err := s.Unsubscribe(ctx, org, tm.SubscriptionID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM apps WHERE id='`+app+`'`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Settle(ctx, open, marketstore.Result{Outcome: market.Succeeded}, now); err != nil || got.Charged != 1000 {
		t.Errorf("settling after the app is gone: %+v, %v", got, err)
	}
	if _, err := s.Listing(ctx, "acme", "doc-summary"); !errors.Is(err, marketstore.ErrNotFound) {
		t.Errorf("a listing without an app: %v", err)
	}
	wantBalance(t, s, 4000, 0)
}

func TestCreditIsGrantedOnce(t *testing.T) {
	s, _ := open(t)
	ctx, id := t.Context(), uuid.NewString()
	for range 2 {
		if b, err := s.GrantCredit(ctx, id, buyer, "", "pilot", 700); err != nil || b.Balance != 700 {
			t.Fatalf("balance %+v, %v", b, err)
		}
	}
	if _, err := s.GrantCredit(ctx, id, buyer, "", "pilot", 701); !errors.Is(err, marketstore.ErrCreditReused) {
		t.Fatalf("one ID for two grants: %v", err)
	}
	wantBalance(t, s, 700, 0)
}

func TestLedgerRefusesEditsAndRealMoney(t *testing.T) {
	s, pool := open(t)
	if _, err := s.GrantCredit(t.Context(), uuid.NewString(), buyer, "", "pilot", 700); err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"edit":       `UPDATE market_ledger_entries SET reason='x'`,
		"delete":     `DELETE FROM market_ledger_entries`,
		"real money": `INSERT INTO market_ledger_entries (kind,buyer_account_id,buyer_millicents,credit_millicents,livemode) VALUES ('credit','` + buyer + `',1,-1,true)`,
		"not zero":   `INSERT INTO market_ledger_entries (kind,buyer_account_id,buyer_millicents,credit_millicents) VALUES ('credit','` + buyer + `',2,-1)`,
	} {
		if _, err := pool.Exec(t.Context(), q); err == nil {
			t.Errorf("%s: the ledger took it", name)
		}
	}
}

func publish(t *testing.T, s *marketstore.Store, p marketstore.Publication, at time.Time) marketstore.Published {
	t.Helper()
	out, err := s.Publish(t.Context(), p, at)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A buyer that joined while a price waited for its notice keeps that price for
// its own notice: a later price can be a rise for it and not for the others.
func TestAPriceRiseGivesNoticeToEveryBuyer(t *testing.T) {
	s, pool := open(t)
	tools := func(a, b int64) market.Price {
		return market.Price{Model: market.PerCall, Millicents: 10, Tools: map[string]int64{"a": a, "b": b}}
	}
	if _, err := s.CreatePublisher(t.Context(), seller, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	p := publication(tools(10, 1))
	p.Kind = market.KindMCP
	listing := publish(t, s, p, now).ListingID
	p.Price = tools(1, 2) // a rise for tool b, so it waits
	publish(t, s, p, now)
	if _, err := s.Subscribe(t.Context(), listing, buyer, org, "", 1000); err != nil {
		t.Fatal(err)
	}
	p.Price = tools(10, 1)
	notice := now.Add(api.MarketPriceRiseNotice)
	if got := publish(t, s, p, now); !got.ExistingFrom.Equal(notice) {
		t.Fatalf("the rise from 1 to 10 applies from %s, want %s", got.ExistingFrom, notice)
	}
	if got := terms(t, s, listing, now).Price.Most("a"); got != 1 {
		t.Fatalf("pays %d without notice", got)
	}
	// Without that buyer the price is the one already in force.
	if _, err := pool.Exec(t.Context(), `UPDATE market_subscriptions SET ended_at=now()`); err != nil {
		t.Fatal(err)
	}
	if got := publish(t, s, p, now); !got.ExistingFrom.Equal(now) {
		t.Fatalf("an unchanged price waits until %s", got.ExistingFrom)
	}
}

// The account that enabled a service pays for it, and only while it belongs to
// the organization.
func TestARemovedMemberStopsPaying(t *testing.T) {
	s, pool := open(t)
	ctx := t.Context()
	listing := shop(t, s, perCall(1000), 5000, 5000).ListingID
	if _, err := s.Subscribe(ctx, listing, buyer, other, "", 5000); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		change string
		pays   bool
	}{
		{`SELECT 1`, false},
		{`INSERT INTO org_memberships VALUES ('` + other + `','` + buyer + `',NULL)`, true},
		{`UPDATE org_memberships SET removed_at=now()`, false},
	} {
		if _, err := pool.Exec(ctx, step.change); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Terms(ctx, other, listing, now); (err == nil) != step.pays || err != nil && !errors.Is(err, marketstore.ErrNotFound) {
			t.Fatalf("after %s: %v, want pays=%v", step.change, err, step.pays)
		}
		if subs, err := s.Subscriptions(ctx, other, now); err != nil || len(subs) != 1 || subs[0].Available != step.pays {
			t.Fatalf("after %s: %+v, %v", step.change, subs, err)
		}
	}
	terms(t, s, listing, now) // the owner of a personal organization needs no membership
}

func TestARouteSplitsAppCannotBeListed(t *testing.T) {
	s, pool := open(t)
	if _, err := s.CreatePublisher(t.Context(), seller, "acme", "Acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE apps SET route_of_app_id=$1 WHERE id=$2`, buyerApp, app); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(t.Context(), publication(perCall(1)), now); !errors.Is(err, marketstore.ErrRouteApp) {
		t.Fatalf("listed an app without its own address: %v", err)
	}
}
