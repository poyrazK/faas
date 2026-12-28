// Package market stores the service marketplace: listings, subscriptions,
// calls and an append-only ledger of test money (ADR-20261224104108). apid
// writes listings, subscriptions, credit and refunds. The gateway reserves a
// call's highest price before it runs and settles it from its outcome.
package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state/market/sqlc"
)

var (
	// ErrNotFound means there is no such record that the caller may see.
	ErrNotFound = errors.New("market: not found")
	// ErrHandleTaken means another publisher has the handle, or the account
	// already has one.
	ErrHandleTaken = errors.New("market: publisher handle taken")
	// ErrKind means a listing cannot change what kind of thing it sells.
	ErrKind = errors.New("market: a listing cannot change kind")
	// ErrSold means an agent listing cannot change its agent or skill: its
	// buyers' allowances name the agent, and the old skill would become free.
	ErrSold = errors.New("market: an agent listing cannot change its agent or skill")
	// ErrRouteApp means the app serves one route of another app, so it has no
	// address of its own that a call could reach.
	ErrRouteApp = errors.New("market: the app serves a route of another app")
	// ErrSuspended means an operator suspended the listing.
	ErrSuspended = errors.New("market: listing is suspended")
	// ErrOwnListing means a publisher cannot buy its own service.
	ErrOwnListing = errors.New("market: a publisher cannot buy its own service")
	// ErrSubscribed means the organization already uses the service.
	ErrSubscribed = errors.New("market: already enabled")
	// ErrBalance means the buyer's balance does not cover the call.
	ErrBalance = errors.New("market: balance too low")
	// ErrCallExists means the call ID was used before.
	ErrCallExists = errors.New("market: call exists")
	// ErrNotOpen means the call was settled, released or never reserved.
	ErrNotOpen = errors.New("market: call is not open")
	// ErrSkill means the agent does not offer the skill to other accounts,
	// or another listing sells it.
	ErrSkill = errors.New("market: skill cannot be sold")
	// ErrTooMany means the account or organization is at its limit.
	ErrTooMany = errors.New("market: limit reached")
	// ErrCreditReused means a credit ID was used for another grant.
	ErrCreditReused = errors.New("market: credit id used for another grant")
)

// LimitError reports that a call would pass its subscription's monthly limit.
type LimitError struct{ Limit, Used, Needed int64 }

func (e *LimitError) Error() string {
	return fmt.Sprintf("market: the call needs %d of a monthly limit of %d with %d used", e.Needed, e.Limit, e.Used)
}

// Store reads and writes the tables.
type Store struct {
	pool *pgxpool.Pool
	q    *sqlc.Queries
}

// New returns a store on pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, q: sqlc.New()} }

// Publisher is an account that may list services.
type Publisher struct {
	AccountID, Handle, DisplayName string
	CreatedAt                      time.Time
}

// CreatePublisher gives the account a handle. It cannot be changed, because
// it is part of every service's address.
func (s *Store) CreatePublisher(ctx context.Context, accountID, handle, displayName string) (Publisher, error) {
	n, err := s.q.InsertPublisher(ctx, s.pool, sqlc.InsertPublisherParams{AccountID: accountID, Handle: handle, DisplayName: displayName})
	if err != nil {
		return Publisher{}, fmt.Errorf("insert market publisher: %w", err)
	}
	if n == 0 {
		return Publisher{}, ErrHandleTaken
	}
	return s.Publisher(ctx, accountID)
}

// Publisher returns the account's publisher record.
func (s *Store) Publisher(ctx context.Context, accountID string) (Publisher, error) {
	r, err := s.q.Publisher(ctx, s.pool, accountID)
	if err != nil {
		return Publisher{}, missing(err, "read market publisher")
	}
	return Publisher{AccountID: r.AccountID, Handle: r.Handle, DisplayName: r.DisplayName, CreatedAt: r.CreatedAt.Time}, nil
}

// Publication is one version of a listing.
type Publication struct {
	AccountID, App, Name, Kind, By string
	// Content is what the listing says and where its calls go, as JSON.
	Content []byte
	Price   market.Price
	// Skill is the one an agent listing sells.
	Skill string
	// FeeBasisPoints is Gregale's fee, fixed for calls at this price.
	FeeBasisPoints int
}

// Published tells what a publication changed. ExistingFrom is when buyers
// who already use the service start to pay its price.
type Published struct {
	ListingID               string
	Revision, PriceRevision int
	ExistingFrom            time.Time
}

// Publish creates the listing or adds a revision to it.
func (s *Store) Publish(ctx context.Context, p Publication, now time.Time) (Published, error) {
	if err := p.Price.Validate(p.Kind); err != nil {
		return Published{}, err
	}
	out := Published{Revision: 1, PriceRevision: 1, ExistingFrom: now}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The publisher row orders two first publications of one name.
		if _, err := s.q.LockPublisher(ctx, tx, p.AccountID); err != nil {
			return missing(err, "lock market publisher")
		}
		app, err := s.q.OwnedApp(ctx, tx, sqlc.OwnedAppParams{Slug: p.App, AccountID: p.AccountID})
		if err != nil {
			return missing(err, "find market app")
		}
		if app.RouteOnly {
			return ErrRouteApp
		}
		appID := app.ID
		if p.Kind == market.KindAgent {
			if err := s.checkSkill(ctx, tx, appID, p); err != nil {
				return err
			}
		}
		old, err := s.q.LockListingByName(ctx, tx, sqlc.LockListingByNameParams{AccountID: p.AccountID, Name: p.Name})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			n, err := s.q.CountListings(ctx, tx, p.AccountID)
			if err != nil {
				return fmt.Errorf("count market listings: %w", err)
			}
			if n >= api.MarketListingsPerAccount {
				return ErrTooMany
			}
			if out.ListingID, err = s.q.InsertListing(ctx, tx, sqlc.InsertListingParams{AccountID: p.AccountID, AppID: appID, Name: p.Name, Kind: p.Kind}); err != nil {
				return fmt.Errorf("insert market listing: %w", err)
			}
			return s.addRevision(ctx, tx, out, p)
		case err != nil:
			return fmt.Errorf("lock market listing: %w", err)
		case old.Kind != p.Kind:
			return ErrKind
		case old.State == "suspended":
			return ErrSuspended
		case p.Kind == market.KindAgent && (old.AppID != appID || old.Skill != p.Skill):
			return ErrSold
		}
		out.ListingID, out.Revision, out.PriceRevision = old.ID, int(old.Revision)+1, int(old.PriceRevision)+1
		if out.ExistingFrom, err = s.replacePrice(ctx, tx, old.ID, p.Price, now); err != nil {
			return err
		}
		if err := s.addRevision(ctx, tx, out, p); err != nil {
			return err
		}
		if err := s.q.UpdateListing(ctx, tx, sqlc.UpdateListingParams{ID: old.ID, AppID: appID, Revision: int32(out.Revision), PriceRevision: int32(out.PriceRevision)}); err != nil {
			return fmt.Errorf("update market listing: %w", err)
		}
		return nil
	})
	if err != nil {
		return Published{}, err
	}
	return out, nil
}

// replacePrice drops rises that wait for their notice and returns when next
// applies to buyers who already use the listing. A price that is a rise for
// one of them waits for all: a price revision has one date.
func (s *Store) replacePrice(ctx context.Context, tx pgx.Tx, listingID string, next market.Price, now time.Time) (time.Time, error) {
	paid, err := s.q.PricesPaid(ctx, tx, sqlc.PricesPaidParams{ListingID: listingID, AsOf: ts(now)})
	if err != nil {
		return time.Time{}, fmt.Errorf("read market prices paid: %w", err)
	}
	from := now
	for _, raw := range paid {
		current, err := decodePrice(raw)
		if err != nil {
			return time.Time{}, err
		}
		if at := current.ExistingFrom(next, now); at.After(from) {
			from = at
		}
	}
	if err := s.q.DropPendingPrices(ctx, tx, sqlc.DropPendingPricesParams{ListingID: listingID, AsOf: ts(now)}); err != nil {
		return time.Time{}, fmt.Errorf("drop pending market prices: %w", err)
	}
	return from, nil
}

func (s *Store) addRevision(ctx context.Context, tx pgx.Tx, out Published, p Publication) error {
	price, err := json.Marshal(p.Price)
	if err != nil {
		return fmt.Errorf("encode market price: %w", err)
	}
	if err := s.q.InsertListingRevision(ctx, tx, sqlc.InsertListingRevisionParams{ListingID: out.ListingID, Revision: int32(out.Revision), Content: p.Content, CreatedBy: text(p.By)}); err != nil {
		return fmt.Errorf("insert market listing revision: %w", err)
	}
	if err := s.q.InsertPriceRevision(ctx, tx, sqlc.InsertPriceRevisionParams{ListingID: out.ListingID, Revision: int32(out.PriceRevision), Price: price,
		FeeBasisPoints: int32(p.FeeBasisPoints), ExistingFrom: ts(out.ExistingFrom), CreatedBy: text(p.By)}); err != nil {
		return fmt.Errorf("insert market price revision: %w", err)
	}
	return nil
}

// Unpublish stops new calls of the account's listing.
func (s *Store) Unpublish(ctx context.Context, accountID, name string) error {
	n, err := s.q.SetListingState(ctx, s.pool, sqlc.SetListingStateParams{AccountID: accountID, Name: name, State: "unpublished"})
	return found(n, err, "unpublish market listing")
}

// Suspend stops new calls until an operator lifts it.
func (s *Store) Suspend(ctx context.Context, listingID, reason string) error {
	n, err := s.q.SuspendListing(ctx, s.pool, sqlc.SuspendListingParams{ID: listingID, Reason: reason})
	return found(n, err, "suspend market listing")
}

// LiftSuspension leaves the listing unpublished; its publisher publishes it.
func (s *Store) LiftSuspension(ctx context.Context, listingID string) error {
	n, err := s.q.LiftSuspension(ctx, s.pool, listingID)
	return found(n, err, "lift market listing suspension")
}

// Listing is a published service with its newest content and price.
type Listing struct {
	ID, AccountID, AppID, App, Handle, DisplayName, Name, Kind string
	Revision, PriceRevision, FeeBasisPoints                    int
	Content                                                    []byte
	Price                                                      market.Price
}

// Listing finds a published service by its address.
func (s *Store) Listing(ctx context.Context, handle, name string) (Listing, error) {
	r, err := s.q.ListingByAddress(ctx, s.pool, sqlc.ListingByAddressParams{Handle: handle, Name: name})
	if err != nil {
		return Listing{}, missing(err, "read market listing")
	}
	price, err := decodePrice(r.Price)
	if err != nil {
		return Listing{}, err
	}
	return Listing{ID: r.ID, AccountID: r.AccountID, AppID: r.AppID, App: r.App, Handle: r.Handle, DisplayName: r.DisplayName, Name: r.Name, Kind: r.Kind,
		Revision: int(r.Revision), PriceRevision: int(r.PriceRevision), FeeBasisPoints: int(r.FeeBasisPoints), Content: r.Content, Price: price}, nil
}

// OwnListing is a listing as its publisher sees it.
type OwnListing struct {
	ID, App, Name, Kind, State, StateReason string
	Revision, PriceRevision, FeeBasisPoints int
	Content                                 []byte
	Price                                   market.Price
	Buyers                                  int64
	UpdatedAt                               time.Time
}

// OwnListings returns the account's listings in every state.
func (s *Store) OwnListings(ctx context.Context, accountID string) ([]OwnListing, error) {
	rows, err := s.q.OwnListings(ctx, s.pool, accountID)
	if err != nil {
		return nil, fmt.Errorf("list market listings: %w", err)
	}
	out := make([]OwnListing, 0, len(rows))
	for _, r := range rows {
		price, err := decodePrice(r.Price)
		if err != nil {
			return nil, err
		}
		out = append(out, OwnListing{ID: r.ID, App: r.App, Name: r.Name, Kind: r.Kind, State: r.State, StateReason: r.StateReason, Revision: int(r.Revision),
			PriceRevision: int(r.PriceRevision), FeeBasisPoints: int(r.FeeBasisPoints), Content: r.Content, Price: price, Buyers: r.Buyers, UpdatedAt: r.UpdatedAt.Time})
	}
	return out, nil
}

// Subscription is a service an organization uses, with this month's spend.
// Available is false while the service takes no calls, and once the account
// that enabled it, and pays, has left the organization.
type Subscription struct {
	ID, ListingID, Handle, Name, Kind string
	Available                         bool
	MonthlyLimit, Reserved, Charged   int64
	Price                             market.Price
	CreatedAt                         time.Time
}

// Subscriptions returns the services the organization uses.
func (s *Store) Subscriptions(ctx context.Context, orgID string, now time.Time) ([]Subscription, error) {
	rows, err := s.q.Subscriptions(ctx, s.pool, sqlc.SubscriptionsParams{OrgID: orgID, Month: monthOf(now), AsOf: ts(now)})
	if err != nil {
		return nil, fmt.Errorf("list market subscriptions: %w", err)
	}
	out := make([]Subscription, 0, len(rows))
	for _, r := range rows {
		price, err := decodePrice(r.Price)
		if err != nil {
			return nil, err
		}
		out = append(out, Subscription{ID: r.ID, ListingID: r.ListingID, Handle: r.Handle, Name: r.Name, Kind: r.Kind, Available: r.Available,
			MonthlyLimit: r.MonthlyLimitMillicents, Reserved: r.ReservedMillicents, Charged: r.ChargedMillicents, Price: price, CreatedAt: r.CreatedAt.Time})
	}
	return out, nil
}

// Subscribe lets an organization call the listing, up to monthlyLimit.
func (s *Store) Subscribe(ctx context.Context, listingID, accountID, orgID, by string, monthlyLimit int64) (string, error) {
	var id string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		l, err := s.q.LockListingForSubscribe(ctx, tx, listingID)
		if err != nil {
			return missing(err, "lock market listing")
		}
		if l.AccountID == accountID {
			return ErrOwnListing
		}
		n, err := s.q.CountSubscriptions(ctx, tx, orgID)
		if err != nil {
			return fmt.Errorf("count market subscriptions: %w", err)
		}
		if n >= api.MarketSubscriptionsPerOrg {
			return ErrTooMany
		}
		id, err = s.q.InsertSubscription(ctx, tx, sqlc.InsertSubscriptionParams{ListingID: listingID, AccountID: accountID, OrgID: orgID,
			PriceRevision: l.PriceRevision, MonthlyLimit: monthlyLimit, CreatedBy: text(by)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSubscribed
		}
		if err != nil {
			return fmt.Errorf("insert market subscription: %w", err)
		}
		if l.Kind == market.KindAgent {
			return s.allowAgent(ctx, tx, id, l.AppID, accountID, orgID, by)
		}
		return nil
	})
	return id, err
}

// SetMonthlyLimit changes a live subscription's limit. A limit below what is
// already used stops further calls.
func (s *Store) SetMonthlyLimit(ctx context.Context, orgID, id string, monthlyLimit int64) error {
	n, err := s.q.SetMonthlyLimit(ctx, s.pool, sqlc.SetMonthlyLimitParams{ID: id, OrgID: orgID, MonthlyLimit: monthlyLimit})
	return found(n, err, "set market monthly limit")
}

// Unsubscribe stops new calls. Calls that already run still settle, except
// open handoffs to an agent, which are cancelled and cost nothing.
func (s *Store) Unsubscribe(ctx context.Context, orgID, id string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		allowance, err := s.q.EndSubscription(ctx, tx, sqlc.EndSubscriptionParams{ID: id, OrgID: orgID})
		if err != nil {
			return missing(err, "end market subscription")
		}
		if allowance == "" {
			return nil
		}
		if err := s.q.EndServiceAllowance(ctx, tx, allowance); err != nil {
			return fmt.Errorf("end agent allowance: %w", err)
		}
		return nil
	})
}

// PersonalOrg is the organization a personal API key acts for.
func (s *Store) PersonalOrg(ctx context.Context, accountID string) (string, error) {
	id, err := s.q.PersonalOrg(ctx, s.pool, accountID)
	if err != nil {
		return "", missing(err, "read personal organization")
	}
	return id, nil
}

// PaidRoute is an app route that answers only marketplace calls.
type PaidRoute struct{ AppID, Method, Path string }

// PaidRoutes returns every such route.
func (s *Store) PaidRoutes(ctx context.Context) ([]PaidRoute, error) {
	rows, err := s.q.PaidRoutes(ctx, s.pool)
	if err != nil {
		return nil, fmt.Errorf("read paid market routes: %w", err)
	}
	out := make([]PaidRoute, len(rows))
	for i, r := range rows {
		out[i] = PaidRoute{AppID: r.AppID, Method: r.Method, Path: r.Path}
	}
	return out, nil
}

// AnyListed reports whether a service of any kind was ever listed.
func (s *Store) AnyListed(ctx context.Context) (bool, error) {
	listed, err := s.q.AnyListed(ctx, s.pool)
	if err != nil {
		return false, fmt.Errorf("read whether a market service was listed: %w", err)
	}
	return listed, nil
}

// HostInUse reports whether any service was ever listed on the market host.
func (s *Store) HostInUse(ctx context.Context) (bool, error) {
	used, err := s.q.HostInUse(ctx, s.pool)
	if err != nil {
		return false, fmt.Errorf("read market host use: %w", err)
	}
	return used, nil
}

// Terms is what a call by one organization costs now.
type Terms struct {
	SubscriptionID, ListingID, BuyerAccountID, PublisherAccountID string
	ListingRevision, PriceRevision, FeeBasisPoints                int
	Price                                                         market.Price
}

// Terms returns the terms of the organization's live subscription.
func (s *Store) Terms(ctx context.Context, orgID, listingID string, now time.Time) (Terms, error) {
	return s.terms(ctx, s.pool, orgID, listingID, now)
}

func (s *Store) terms(ctx context.Context, db sqlc.DBTX, orgID, listingID string, now time.Time) (Terms, error) {
	r, err := s.q.SubscriptionTerms(ctx, db, sqlc.SubscriptionTermsParams{OrgID: orgID, ListingID: listingID, AsOf: ts(now)})
	if err != nil {
		return Terms{}, missing(err, "read market terms")
	}
	price, err := decodePrice(r.Price)
	if err != nil {
		return Terms{}, err
	}
	return Terms{SubscriptionID: r.ID, ListingID: r.ListingID, BuyerAccountID: r.BuyerAccountID, PublisherAccountID: r.PublisherAccountID,
		ListingRevision: int(r.ListingRevision), PriceRevision: int(r.PriceRevision), FeeBasisPoints: int(r.FeeBasisPoints), Price: price}, nil
}

// Reserve admits a call and holds the highest price it can have. Until it is
// settled, or released after ttl, the amount counts against the
// subscription's limit and the buyer's balance.
//
// Every writer locks call, then month, then balance. Reserve inserts its
// call last, but nobody else can hold a call that does not exist yet.
func (s *Store) Reserve(ctx context.Context, callID string, t Terms, tool string, now time.Time, ttl time.Duration) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.reserve(ctx, tx, callID, t, tool, now, ttl)
	})
}

func (s *Store) reserve(ctx context.Context, tx pgx.Tx, callID string, t Terms, tool string, now time.Time, ttl time.Duration) error {
	amount, month := t.Price.Most(tool), monthOf(now)
	n, err := s.q.ReserveMonth(ctx, tx, sqlc.ReserveMonthParams{SubscriptionID: t.SubscriptionID, Month: month, Amount: amount})
	if err != nil {
		return fmt.Errorf("reserve market month: %w", err)
	}
	if n == 0 {
		return s.whyRefused(ctx, tx, t.SubscriptionID, month, amount)
	}
	if amount > 0 {
		if n, err = s.q.ReserveBalance(ctx, tx, sqlc.ReserveBalanceParams{AccountID: t.BuyerAccountID, Amount: amount}); err != nil {
			return fmt.Errorf("reserve market balance: %w", err)
		} else if n == 0 {
			return ErrBalance
		}
	}
	n, err = s.q.InsertCall(ctx, tx, sqlc.InsertCallParams{ID: callID, SubscriptionID: t.SubscriptionID, ListingID: t.ListingID,
		BuyerAccountID: t.BuyerAccountID, PublisherAccountID: t.PublisherAccountID, ListingRevision: int32(t.ListingRevision),
		PriceRevision: int32(t.PriceRevision), FeeBasisPoints: int32(t.FeeBasisPoints), Tool: tool, Month: month, Amount: amount,
		CreatedAt: ts(now), ExpiresAt: ts(now.Add(ttl))})
	if err != nil {
		return fmt.Errorf("insert market call: %w", err)
	}
	if n == 0 {
		return ErrCallExists
	}
	return nil
}

func (s *Store) whyRefused(ctx context.Context, tx pgx.Tx, subscriptionID string, month pgtype.Date, amount int64) error {
	m, err := s.q.MonthState(ctx, tx, sqlc.MonthStateParams{SubscriptionID: subscriptionID, Month: month})
	if err != nil {
		return missing(err, "read market month")
	}
	if !m.Live {
		return ErrNotFound
	}
	return &LimitError{Limit: m.MonthlyLimitMillicents, Used: m.Used, Needed: amount}
}

// Result is how a call ended. Units is the app's own count, and Metered
// tells whether it sent one.
type Result struct {
	Outcome market.Outcome
	Units   int64
	Metered bool
}

// Receipt is what a settled call cost.
type Receipt struct{ Charged, Fee, Units int64 }

// Settle charges a call once and releases the rest of its reservation.
// ErrNotOpen means it was settled before or its reservation ran out; the
// call then costs nothing more.
func (s *Store) Settle(ctx context.Context, callID string, res Result, now time.Time) (Receipt, error) {
	return s.settle(ctx, callID, string(res.Outcome), res, now)
}

func (s *Store) settle(ctx context.Context, callID, outcome string, res Result, now time.Time) (Receipt, error) {
	var out Receipt
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, err := s.q.LockOpenCall(ctx, tx, callID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotOpen
		}
		if err != nil {
			return fmt.Errorf("lock market call: %w", err)
		}
		// Without its price, because the publisher's account is gone, the
		// call is free.
		if len(c.Price) > 0 {
			price, err := decodePrice(c.Price)
			if err != nil {
				return err
			}
			out.Charged, out.Units = price.Charge(res.Outcome, c.Tool, res.Units, res.Metered)
		}
		if out.Charged > c.ReservedMillicents {
			return fmt.Errorf("market call %s would cost %d of a reserved %d", callID, out.Charged, c.ReservedMillicents)
		}
		out.Fee = market.Fee(out.Charged, int64(c.FeeBasisPoints))
		return s.record(ctx, tx, c, outcome, res.Metered, out, now)
	})
	if err != nil {
		return Receipt{}, err
	}
	return out, nil
}

func (s *Store) record(ctx context.Context, tx pgx.Tx, c sqlc.LockOpenCallRow, outcome string, metered bool, r Receipt, now time.Time) error {
	state := "free"
	if r.Charged > 0 {
		state = "charged"
	}
	if err := s.q.SettleCall(ctx, tx, sqlc.SettleCallParams{ID: c.ID, State: state, Outcome: outcome, Charged: r.Charged, Units: r.Units, Metered: metered, SettledAt: ts(now)}); err != nil {
		return fmt.Errorf("settle market call: %w", err)
	}
	if err := s.q.SettleMonth(ctx, tx, sqlc.SettleMonthParams{SubscriptionID: c.SubscriptionID, Month: c.Month, Reserved: c.ReservedMillicents, Charged: r.Charged}); err != nil {
		return fmt.Errorf("settle market month: %w", err)
	}
	if err := s.q.SettleBalance(ctx, tx, sqlc.SettleBalanceParams{AccountID: c.BuyerAccountID, Reserved: c.ReservedMillicents, Charged: r.Charged}); err != nil {
		return fmt.Errorf("settle market balance: %w", err)
	}
	if r.Charged == 0 {
		return nil
	}
	if err := s.q.InsertCharge(ctx, tx, sqlc.InsertChargeParams{CallID: c.ID, ListingID: c.ListingID, BuyerAccountID: c.BuyerAccountID,
		PublisherAccountID: c.PublisherAccountID, Amount: r.Charged, Fee: r.Fee, CreatedAt: ts(now)}); err != nil {
		return fmt.Errorf("insert market charge: %w", err)
	}
	return nil
}

// ReleaseExpired frees up to limit reservations nobody settled in time, such
// as those of a gateway that died, and returns how many.
func (s *Store) ReleaseExpired(ctx context.Context, now time.Time, limit int) (int, error) {
	ids, err := s.q.ExpiredCalls(ctx, s.pool, sqlc.ExpiredCallsParams{AsOf: ts(now), MaxCalls: int32(limit)})
	if err != nil {
		return 0, fmt.Errorf("list expired market calls: %w", err)
	}
	released := 0
	for _, id := range ids {
		_, err := s.settle(ctx, id, "expired", Result{Outcome: market.Platform}, now)
		if errors.Is(err, ErrNotOpen) {
			continue
		}
		if err != nil {
			return released, err
		}
		released++
	}
	return released, nil
}

// Refund returns a charged call's whole price. The publisher's earnings and
// Gregale's fee are reversed too.
func (s *Store) Refund(ctx context.Context, publisherAccountID, callID, by, reason string) (int64, error) {
	var amount int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		c, err := s.q.LockChargedCall(ctx, tx, sqlc.LockChargedCallParams{ID: callID, PublisherAccountID: publisherAccountID})
		if err != nil {
			return missing(err, "lock charged market call")
		}
		amount = c.ChargedMillicents
		if err := s.q.RefundCall(ctx, tx, callID); err != nil {
			return fmt.Errorf("refund market call: %w", err)
		}
		if err := s.q.SettleMonth(ctx, tx, sqlc.SettleMonthParams{SubscriptionID: c.SubscriptionID, Month: c.Month, Charged: -amount}); err != nil {
			return fmt.Errorf("refund market month: %w", err)
		}
		if err := s.q.SettleBalance(ctx, tx, sqlc.SettleBalanceParams{AccountID: c.BuyerAccountID, Charged: -amount}); err != nil {
			return fmt.Errorf("refund market balance: %w", err)
		}
		n, err := s.q.InsertRefund(ctx, tx, sqlc.InsertRefundParams{CallID: callID, Reason: reason, CreatedBy: text(by)})
		return found(n, err, "insert market refund")
	})
	return amount, err
}

// Balance is a buyer's prepaid test money.
type Balance struct{ Balance, Reserved int64 }

// GrantCredit adds test money. The ID makes a retry safe: the same grant is
// applied once.
func (s *Store) GrantCredit(ctx context.Context, id, accountID, by, reason string, amount int64) (Balance, error) {
	var out Balance
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.InsertCredit(ctx, tx, sqlc.InsertCreditParams{ID: id, AccountID: accountID, Amount: amount, Reason: reason, CreatedBy: text(by)})
		if err != nil {
			return fmt.Errorf("insert market credit: %w", err)
		}
		if n == 0 {
			same, err := s.q.CreditMatches(ctx, tx, sqlc.CreditMatchesParams{ID: id, AccountID: accountID, Amount: amount})
			if err != nil {
				return fmt.Errorf("read market credit: %w", err)
			}
			if !same {
				return ErrCreditReused
			}
			amount = 0
		}
		b, err := s.q.AddBalance(ctx, tx, sqlc.AddBalanceParams{AccountID: accountID, Amount: amount})
		if err != nil {
			return fmt.Errorf("add market balance: %w", err)
		}
		out = Balance{Balance: b.BalanceMillicents, Reserved: b.ReservedMillicents}
		return nil
	})
	return out, err
}

// Balance returns the account's balance, zero before its first credit.
func (s *Store) Balance(ctx context.Context, accountID string) (Balance, error) {
	b, err := s.q.Balance(ctx, s.pool, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Balance{}, nil
	}
	if err != nil {
		return Balance{}, fmt.Errorf("read market balance: %w", err)
	}
	return Balance{Balance: b.BalanceMillicents, Reserved: b.ReservedMillicents}, nil
}

// Earnings sums a publisher's ledger rows. Earned and Fees are net of refunds.
type Earnings struct{ Earned, Fees, Charges, Refunds int64 }

// Earnings returns what the publisher earned in [since, until).
func (s *Store) Earnings(ctx context.Context, accountID string, since, until time.Time) (Earnings, error) {
	r, err := s.q.Earnings(ctx, s.pool, sqlc.EarningsParams{AccountID: accountID, Since: ts(since), Until: ts(until)})
	if err != nil {
		return Earnings{}, fmt.Errorf("read market earnings: %w", err)
	}
	return Earnings{Earned: r.Earned, Fees: r.Fees, Charges: r.Charges, Refunds: r.Refunds}, nil
}

// Drift is a balance that does not match the ledger or the open calls.
type Drift struct {
	AccountID                       string
	Balance, Ledger, Reserved, Open int64
}

// Drift returns up to limit balances that do not add up. It should be empty.
func (s *Store) Drift(ctx context.Context, limit int) ([]Drift, error) {
	rows, err := s.q.BalanceDrift(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("compare market balances: %w", err)
	}
	out := make([]Drift, 0, len(rows))
	for _, r := range rows {
		out = append(out, Drift{AccountID: r.AccountID, Balance: r.BalanceMillicents, Ledger: r.LedgerMillicents, Reserved: r.ReservedMillicents, Open: r.OpenMillicents})
	}
	return out, nil
}

func decodePrice(raw []byte) (market.Price, error) {
	var p market.Price
	if err := json.Unmarshal(raw, &p); err != nil {
		return market.Price{}, fmt.Errorf("decode market price: %w", err)
	}
	return p, nil
}

func missing(err error, what string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}

func found(n int64, err error, what string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func monthOf(t time.Time) pgtype.Date {
	t = t.UTC()
	return pgtype.Date{Time: time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC), Valid: true}
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func text(s string) pgtype.Text { return pgtype.Text{String: s, Valid: s != ""} }
