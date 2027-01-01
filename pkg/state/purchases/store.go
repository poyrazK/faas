// Package purchases stores what agents buy from outside sellers with the
// customer's own wallet (ADR-20261231203032): wallet connections, purchase
// policies with their daily and monthly totals, and one row per purchase.
//
// A purchase holds its price against every total before anything is signed,
// and gives it back only when the payment can never be settled. Totals belong
// to policies, never to runs, so no rewind or retry resets them.
//
// Every writer locks in this order: purchase, connection, policies, totals.
package purchases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/purchase"
	"github.com/onebox-faas/faas/pkg/state/purchases/sqlc"
)

var (
	// ErrNotFound means there is no such record that the caller may see.
	ErrNotFound = errors.New("purchases: not found")
	// ErrConnection means the wallet cannot pay for this: it is not active,
	// is another tenant's, or is on another network.
	ErrConnection = errors.New("purchases: the wallet cannot be used")
	// ErrState means the purchase is not at the step the call needs. After
	// it, a payment that was just signed must not be sent.
	ErrState = errors.New("purchases: the purchase is at another step")
	// ErrApproval means a person has to approve the purchase first.
	ErrApproval = errors.New("purchases: a person has to approve this")
	// ErrStillPayable means a signed payment has not expired, so the seller
	// can still settle it, whatever it says.
	ErrStillPayable = errors.New("purchases: the payment can still be settled")
	errBusy         = errors.New("purchases: the purchase kept changing")
)

// RefusedError reports that a policy refuses a purchase. For a total, Limit
// and Used say how full it is; Used counts what other purchases hold.
type RefusedError struct {
	Reason      string
	Limit, Used int64
}

func (e *RefusedError) Error() string {
	if e.Limit == 0 {
		return "purchases: refused: " + e.Reason
	}
	return fmt.Sprintf("purchases: refused: %s of %d with %d used", e.Reason, e.Limit, e.Used)
}

type (
	// Connection is a wallet at the customer's provider.
	Connection = sqlc.AgentPaymentConnection
	// Purchase is one purchase as stored.
	Purchase = sqlc.AgentPurchase
)

// Store reads and writes the tables.
type Store struct {
	pool *pgxpool.Pool
	q    *sqlc.Queries
}

// New returns a store on pool.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, q: sqlc.New()} }

// NewConnection is a wallet to connect. Tenant is set for a wallet that
// belongs to one of the account's customers.
type NewConnection struct {
	Account, Org              uuid.UUID
	Tenant, By                uuid.NullUUID
	Provider, Wallet, Network string
	Livemode                  bool
}

// Connect records a wallet. It pays for nothing until it is activated.
func (s *Store) Connect(ctx context.Context, c NewConnection) (Connection, error) {
	// The caps keep lists short; a few past one in a race do no harm.
	if n, err := s.q.CountConnections(ctx, s.pool, c.Org); err != nil || n >= api.AgentPurchaseConnectionsMax {
		return Connection{}, tooMany(err, "count payment connections")
	}
	out, err := s.q.InsertConnection(ctx, s.pool, sqlc.InsertConnectionParams{AccountID: c.Account, OrgID: c.Org, PlatformTenantID: c.Tenant,
		Provider: c.Provider, WalletAddress: c.Wallet, Network: c.Network, Livemode: c.Livemode, CreatedBy: c.By})
	if err != nil {
		return Connection{}, fmt.Errorf("insert payment connection: %w", err)
	}
	return out, nil
}

// Connection states a caller may set.
const (
	ConnectionActive  = "active"
	ConnectionPaused  = "paused"
	ConnectionRemoved = "removed"
)

// SetConnectionState activates, pauses or removes a wallet. Once it returns
// for a pause, nothing new is reserved; payments already signed can still be
// settled until they expire.
func (s *Store) SetConnectionState(ctx context.Context, org, id uuid.UUID, state string) error {
	n, err := s.q.SetConnectionState(ctx, s.pool, sqlc.SetConnectionStateParams{ID: id, OrgID: org, State: state})
	return found(n, err, "set payment connection state")
}

// Scope is whose purchases a policy covers. Without an agent and a tenant it
// is the organization's own policy, which every purchase needs.
type Scope struct {
	Org           uuid.UUID
	Agent, Tenant uuid.NullUUID
}

func (s Scope) narrows() bool { return s.Agent.Valid || s.Tenant.Valid }

// SetPolicy sets the policy of a scope. Totals already held or spent stay.
func (s *Store) SetPolicy(ctx context.Context, account uuid.UUID, scope Scope, p purchase.Policy, by uuid.NullUUID, now time.Time) (uuid.UUID, error) {
	if err := p.Validate(scope.narrows(), now); err != nil {
		return uuid.Nil, err
	}
	if n, err := s.q.CountPolicies(ctx, s.pool, scope.Org); err != nil || n >= api.AgentPurchasePoliciesMax {
		return uuid.Nil, tooMany(err, "count purchase policies")
	}
	sellers := p.Sellers
	if sellers == nil {
		sellers = []string{}
	}
	id, err := s.q.SetPolicy(ctx, s.pool, sqlc.SetPolicyParams{AccountID: account, OrgID: scope.Org, AgentID: scope.Agent, PlatformTenantID: scope.Tenant,
		MaxPerPurchase: p.MaxPerPurchase, MaxPerDay: p.MaxPerDay, MaxPerMonth: p.MaxPerMonth, AskAbove: p.AskAbove, Sellers: sellers,
		TrustListedSellers: p.TrustListedSellers, ExpiresAt: p.ExpiresAt, SetBy: by})
	if err != nil {
		return uuid.Nil, fmt.Errorf("set purchase policy: %w", err)
	}
	return id, nil
}

// ClearPolicy ends the policy of a scope. Clearing the organization's own
// policy stops every purchase.
func (s *Store) ClearPolicy(ctx context.Context, scope Scope) error {
	n, err := s.q.ClearPolicy(ctx, s.pool, sqlc.ClearPolicyParams{OrgID: scope.Org, AgentID: scope.Agent, PlatformTenantID: scope.Tenant})
	return found(n, err, "clear purchase policy")
}

// ClearPolicyByID ends one policy of the organization.
func (s *Store) ClearPolicyByID(ctx context.Context, org, id uuid.UUID) error {
	n, err := s.q.ClearPolicyByID(ctx, s.pool, sqlc.ClearPolicyByIDParams{ID: id, OrgID: org})
	return found(n, err, "clear purchase policy")
}

// Buyer is a live run as its purchases see it.
type Buyer struct {
	Org, Agent, Lineage uuid.UUID
	Tenant              uuid.NullUUID
	// OutsideContent: the run has read content somebody else may have written.
	OutsideContent bool
	// TestOnly: the run is a test or a development run, so it has no wallet
	// that holds real money.
	TestOnly bool
	// Policies cover the run's purchases, and are empty without the
	// organization's own.
	Policies []purchase.Policy
	Wallets  []Connection
}

// Buyer reads what a run can buy with while it runs under the lease;
// otherwise it returns ErrNotFound.
func (s *Store) Buyer(ctx context.Context, account, run uuid.UUID, lease string) (Buyer, error) {
	var out Buyer
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		row, err := s.q.Buyer(ctx, tx, sqlc.BuyerParams{RunID: run, AccountID: account, LeaseToken: lease})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read buyer: %w", err)
		}
		policies, err := s.policies(ctx, tx, row.OrgID, row.AgentID, row.TenantID)
		if err != nil {
			return err
		}
		wallets, err := s.q.Wallets(ctx, tx, sqlc.WalletsParams{OrgID: row.OrgID, TestOnly: row.TestOnly, PlatformTenantID: row.TenantID})
		if err != nil {
			return fmt.Errorf("list wallets: %w", err)
		}
		out = Buyer{Org: row.OrgID, Agent: row.AgentID, Lineage: row.LineageID, Tenant: row.TenantID, OutsideContent: row.OutsideContent,
			TestOnly: row.TestOnly, Policies: policies.rules, Wallets: wallets}
		return nil
	})
	return out, err
}

// Request is what a run wants to buy.
type Request struct {
	Account, Org, Agent, Connection, Run uuid.UUID
	// Lineage is the first run of the line of rewinds and continuations that
	// Run belongs to.
	Lineage uuid.UUID
	Tenant  uuid.NullUUID
	Offer   purchase.Offer
	Purpose string
	// Circumstances.Again asks to buy the same thing once more.
	Circumstances purchase.Circumstances
}

// Request records what a run wants to buy and what its policies say. The
// answer is approved, awaiting a person or refused. If the same line of runs
// already asked for the same thing, it returns that purchase and true, unless
// the request says again. What a person denied stays denied for that line. A changed price or recipient, or outside content
// read since, drops an earlier approval if nothing is reserved yet.
func (s *Store) Request(ctx context.Context, r Request, now time.Time) (Purchase, bool, error) {
	var out Purchase
	var repeated bool
	// The purchase found by a conflict can end before it is locked.
	for range 3 {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			var err error
			out, repeated, err = s.request(ctx, tx, r, now)
			return err
		})
		if !errors.Is(err, errBusy) {
			return out, repeated, err
		}
	}
	return Purchase{}, false, errBusy
}

func (s *Store) request(ctx context.Context, tx pgx.Tx, r Request, now time.Time) (Purchase, bool, error) {
	fingerprint := r.Offer.Fingerprint()
	live := sqlc.LockLivePurchaseParams{LineageID: r.Lineage, Fingerprint: fingerprint}
	old, err := s.q.LockLivePurchase(ctx, tx, live)
	have := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Purchase{}, false, fmt.Errorf("lock earlier purchase: %w", err)
	}
	// Again means nothing if there was no first time.
	when := r.Circumstances
	when.Again = when.Again && have
	change := have && !when.Again
	if when.Again {
		// The lock on the first purchase lets one call at a time get here.
		second, err := s.q.LockOpenAgain(ctx, tx, sqlc.LockOpenAgainParams(live))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Purchase{}, false, fmt.Errorf("lock second purchase: %w", err)
		}
		if err == nil {
			old, change = second, true
		}
	}
	if change && answered(old, r, now) {
		return old, true, nil
	}
	if !change {
		denied, err := s.q.DeniedPurchase(ctx, tx, sqlc.DeniedPurchaseParams(live))
		if err == nil {
			return denied, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Purchase{}, false, fmt.Errorf("read denied purchase: %w", err)
		}
	}
	conn, err := s.connection(ctx, tx, r.Org, r.Connection, r.Tenant, r.Offer.Network)
	if err != nil {
		return Purchase{}, false, err
	}
	policies, err := s.policies(ctx, tx, r.Org, r.Agent, r.Tenant)
	if err != nil {
		return Purchase{}, false, err
	}
	state, reason, until := opening(purchase.Decide(policies.rules, r.Offer, when, now))
	if change {
		p, err := s.q.ChangeOffer(ctx, tx, sqlc.ChangeOfferParams{ID: old.ID, ConnectionID: r.Connection, Livemode: conn.Livemode, Recipient: r.Offer.Recipient,
			Network: r.Offer.Network, Asset: r.Offer.Asset, Price: r.Offer.MicroUSD, OutsideContent: old.OutsideContent || when.OutsideContent, RunID: r.Run,
			State: string(state), Reason: reason, ExpiresAt: now.Add(until), AsOf: now})
		if err != nil {
			return p, false, fmt.Errorf("change purchase offer: %w", err)
		}
		return p, false, s.announce(ctx, tx, p)
	}
	p, err := s.q.InsertPurchase(ctx, tx, sqlc.InsertPurchaseParams{AccountID: r.Account, OrgID: r.Org, AgentID: r.Agent, PlatformTenantID: r.Tenant,
		ConnectionID: r.Connection, Livemode: conn.Livemode, RunID: r.Run, LineageID: r.Lineage, Fingerprint: fingerprint, Again: when.Again,
		OutsideContent: when.OutsideContent, Seller: r.Offer.Seller, Method: r.Offer.Method, Url: r.Offer.URL, BodySha256: r.Offer.BodySHA256,
		Recipient: r.Offer.Recipient, Network: r.Offer.Network, Asset: r.Offer.Asset, Price: r.Offer.MicroUSD, Purpose: r.Purpose,
		State: string(state), Reason: reason, ExpiresAt: now.Add(until), AsOf: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return Purchase{}, false, errBusy
	}
	if err != nil {
		return p, false, fmt.Errorf("insert purchase: %w", err)
	}
	return p, false, s.announce(ctx, tx, p)
}

// answered reports whether an earlier purchase answers the request as it is.
// One that nothing was held for yet does only for the same terms, while its
// step lasts, and with a person's approval if the request needs one.
func answered(p Purchase, r Request, now time.Time) bool {
	switch purchase.State(p.State) {
	case purchase.Awaiting:
		return sameTerms(p, r)
	case purchase.Approved:
		return sameTerms(p, r) && now.Before(p.ExpiresAt) && (p.DecidedBy.Valid || !r.Circumstances.Approve)
	default:
		return true
	}
}

// sameTerms reports whether an earlier answer still fits the request. One
// given before the run read outside content does not fit after it.
func sameTerms(p Purchase, r Request) bool {
	return (p.OutsideContent || !r.Circumstances.OutsideContent) && p.ConnectionID == r.Connection && p.Recipient == r.Offer.Recipient && p.Network == r.Offer.Network && p.Asset == r.Offer.Asset && p.PriceMicrousd == r.Offer.MicroUSD
}

func opening(v purchase.Verdict, reason string) (purchase.State, string, time.Duration) {
	switch v {
	case purchase.Allow:
		return purchase.Approved, "", api.AgentPurchaseReserveWait
	case purchase.Ask:
		return purchase.Awaiting, reason, api.AgentPurchaseApprovalWait
	default:
		return purchase.Refused, reason, 0
	}
}

func (s *Store) connection(ctx context.Context, tx pgx.Tx, org, id uuid.UUID, tenant uuid.NullUUID, network string) (sqlc.UsableConnectionRow, error) {
	c, err := s.q.UsableConnection(ctx, tx, sqlc.UsableConnectionParams{ID: id, OrgID: org, PlatformTenantID: tenant})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && c.Network != network {
		return c, ErrConnection
	}
	return c, wrap(err, "read payment connection")
}

type policySet struct {
	rules []purchase.Policy
	ids   []uuid.UUID
}

// policies returns what covers a purchase, or nothing without the
// organization's own policy: a narrower one cannot stand alone.
func (s *Store) policies(ctx context.Context, tx pgx.Tx, org, agent uuid.UUID, tenant uuid.NullUUID) (policySet, error) {
	rows, err := s.q.PoliciesFor(ctx, tx, sqlc.PoliciesForParams{OrgID: org, AgentID: uuid.NullUUID{UUID: agent, Valid: true}, PlatformTenantID: tenant})
	if err != nil {
		return policySet{}, fmt.Errorf("read purchase policies: %w", err)
	}
	var out policySet
	own := false
	for _, r := range rows {
		own = own || !r.AgentID.Valid && !r.PlatformTenantID.Valid
		out.ids = append(out.ids, r.ID)
		out.rules = append(out.rules, purchase.Policy{MaxPerPurchase: r.MaxPerPurchaseMicrousd, MaxPerDay: r.MaxPerDayMicrousd, MaxPerMonth: r.MaxPerMonthMicrousd,
			Sellers: r.Sellers, AskAbove: r.AskAboveMicrousd, TrustListedSellers: r.TrustListedSellers, ExpiresAt: r.ExpiresAt})
	}
	if !own {
		return policySet{}, nil
	}
	return out, nil
}

// LinkApproval ties a purchase that waits for a person to the run approval
// that asks about it, and makes it wait as long. It returns ErrState if the
// purchase is no longer what p says, so nobody answers about other terms.
func (s *Store) LinkApproval(ctx context.Context, p Purchase, approval uuid.UUID, until, now time.Time) error {
	_, err := s.q.LinkApproval(ctx, s.pool, sqlc.LinkApprovalParams{ID: p.ID, ApprovalID: approval, ExpiresAt: until, AsOf: now, Seen: p.UpdatedAt})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrState
	}
	return wrap(err, "link purchase approval")
}

// ApplyAnswer moves on a purchase whose approval a person has decided. Open
// reports that the approval still waits for one.
func (s *Store) ApplyAnswer(ctx context.Context, id uuid.UUID, now time.Time) (out Purchase, open bool, err error) {
	out, err = s.step(ctx, id, func(tx pgx.Tx, p Purchase) (Purchase, error) {
		if p.State != string(purchase.Awaiting) {
			return p, nil
		}
		answer, err := s.answer(ctx, tx, p)
		if err != nil {
			return p, err
		}
		open = answer.Open && answer.Decision == ""
		if answer.Decision == "" {
			return p, nil
		}
		return s.decide(ctx, tx, p, answer, now)
	})
	return out, open, err
}

// answer reads what became of the purchase's approval. None was asked for, or
// it went with its run: no decision, and not open.
func (s *Store) answer(ctx context.Context, tx pgx.Tx, p Purchase) (sqlc.ApprovalAnswerRow, error) {
	if !p.ApprovalID.Valid {
		return sqlc.ApprovalAnswerRow{}, nil
	}
	a, err := s.q.ApprovalAnswer(ctx, tx, p.ApprovalID.UUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return sqlc.ApprovalAnswerRow{}, nil
	}
	return a, wrap(err, "read purchase approval")
}

func (s *Store) decide(ctx context.Context, tx pgx.Tx, p Purchase, answer sqlc.ApprovalAnswerRow, now time.Time) (Purchase, error) {
	state, until := purchase.Denied, now
	if answer.Decision == api.AgentRunApprovalDecisionApprove {
		state, until = purchase.Approved, now.Add(api.AgentPurchaseReserveWait)
	}
	out, err := s.q.DecidePurchase(ctx, tx, sqlc.DecidePurchaseParams{ID: p.ID, State: string(state), DecidedBy: answer.DecidedBy, ExpiresAt: until, AsOf: now})
	return out, wrap(err, "decide purchase")
}

// Reserve holds the price against every total that covers the purchase, by
// the policies in force now. A refusal is stored and returned as a
// *RefusedError; ErrApproval means a stricter policy now asks a person.
func (s *Store) Reserve(ctx context.Context, id uuid.UUID, now time.Time) (Purchase, error) {
	var why error
	out, err := s.step(ctx, id, func(tx pgx.Tx, p Purchase) (Purchase, error) {
		if p.State != string(purchase.Approved) || !now.Before(p.ExpiresAt) {
			return p, ErrState
		}
		if _, err := s.connection(ctx, tx, p.OrgID, p.ConnectionID, p.PlatformTenantID, p.Network); err != nil {
			return p, err
		}
		policies, err := s.policies(ctx, tx, p.OrgID, p.AgentID, p.PlatformTenantID)
		if err != nil {
			return p, err
		}
		verdict, reason := purchase.Decide(policies.rules, purchase.Offer{Seller: p.Seller, MicroUSD: p.PriceMicrousd},
			purchase.Circumstances{OutsideContent: p.OutsideContent, Again: p.Again}, now)
		switch {
		case verdict == purchase.Refuse:
			why = &RefusedError{Reason: reason}
		case verdict == purchase.Ask && !p.DecidedBy.Valid:
			why = ErrApproval
			q, err := s.q.SetState(ctx, tx, sqlc.SetStateParams{ID: id, State: string(purchase.Awaiting), Reason: reason, ExpiresAt: now.Add(api.AgentPurchaseApprovalWait), AsOf: now})
			return q, wrap(err, "ask for purchase approval")
		default:
			// A total that is full undoes the ones already counted.
			err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error { return s.hold(ctx, tx, p, policies, now) })
			var full *RefusedError
			if !errors.As(err, &full) {
				if err != nil {
					return p, err
				}
				q, err := s.q.ReservePurchase(ctx, tx, sqlc.ReservePurchaseParams{ID: id, PolicyIds: policies.ids, ReservedOn: day(now), ExpiresAt: now.Add(api.AgentPurchaseReserveWait), AsOf: now})
				return q, wrap(err, "reserve purchase")
			}
			why, reason = full, full.Reason
		}
		q, err := s.q.SetState(ctx, tx, sqlc.SetStateParams{ID: id, State: string(purchase.Refused), Reason: reason, ExpiresAt: now, AsOf: now})
		return q, wrap(err, "refuse purchase")
	})
	if err != nil {
		return out, err
	}
	return out, why
}

func (s *Store) hold(ctx context.Context, tx pgx.Tx, p Purchase, policies policySet, now time.Time) error {
	for i, id := range policies.ids {
		rule := policies.rules[i]
		for _, total := range []struct {
			period, reason string
			start          pgtype.Date
			limit          int64
		}{{"day", purchase.ReasonDay, day(now), rule.MaxPerDay}, {"month", purchase.ReasonMonth, month(now), rule.MaxPerMonth}} {
			n, err := s.q.ReserveTotal(ctx, tx, sqlc.ReserveTotalParams{PolicyID: id, Period: total.period, StartsOn: total.start, Livemode: p.Livemode,
				Amount: p.PriceMicrousd, MaxTotal: total.limit})
			if err != nil {
				return fmt.Errorf("reserve purchase total: %w", err)
			}
			if n > 0 {
				continue
			}
			used, err := s.q.Total(ctx, tx, sqlc.TotalParams{PolicyID: id, Period: total.period, StartsOn: total.start, Livemode: p.Livemode})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("read purchase total: %w", err)
			}
			return &RefusedError{Reason: total.reason, Limit: total.limit, Used: used.ReservedMicrousd + used.SpentMicrousd}
		}
	}
	return nil
}

// Signed is a payment that the provider signed, sealed by the caller.
type Signed struct {
	Sealed []byte
	Nonce  string
	// ValidUntil is when the seller can no longer settle it.
	ValidUntil time.Time
}

// RecordSigned stores a signed payment. Send it only after this succeeds:
// what was never stored was never sent, so its price can be given back.
func (s *Store) RecordSigned(ctx context.Context, id uuid.UUID, sig Signed, now time.Time) (Purchase, error) {
	if len(sig.Sealed) == 0 || len(sig.Sealed) > api.AgentPurchaseSignedMaxBytes || sig.Nonce == "" || !sig.ValidUntil.After(now) ||
		sig.ValidUntil.After(now.Add(api.AgentPurchaseValiditySeconds*time.Second)) {
		return Purchase{}, errors.New("purchases: the signed payment is empty, too large or valid for too long")
	}
	return s.step(ctx, id, func(tx pgx.Tx, p Purchase) (Purchase, error) {
		if p.State != string(purchase.Reserved) || !now.Before(p.ExpiresAt) {
			return p, ErrState
		}
		out, err := s.q.SignPurchase(ctx, tx, sqlc.SignPurchaseParams{ID: id, SignedPayment: sig.Sealed, Nonce: sig.Nonce, ExpiresAt: sig.ValidUntil, AsOf: now})
		return out, wrap(err, "store signed payment")
	})
}

// Release gives back the price of a purchase whose payment was not stored,
// and so not sent, such as when the wallet's provider refuses to sign.
func (s *Store) Release(ctx context.Context, id uuid.UUID, now time.Time) (Purchase, error) {
	return s.step(ctx, id, func(tx pgx.Tx, p Purchase) (Purchase, error) {
		if p.State != string(purchase.Reserved) {
			return p, ErrState
		}
		return s.settle(ctx, tx, p, purchase.NotPaid, sqlc.SettlePurchaseParams{}, now)
	})
}

// RecordPaid settles a purchase that was paid. Delivered says whether the
// seller answered with success. A second call returns the first result.
func (s *Store) RecordPaid(ctx context.Context, id uuid.UUID, transaction string, delivered bool, now time.Time) (Purchase, error) {
	return s.step(ctx, id, func(tx pgx.Tx, p Purchase) (Purchase, error) {
		switch purchase.State(p.State) {
		case purchase.Paid:
			return p, nil
		case purchase.Signed, purchase.Unknown:
			return s.settle(ctx, tx, p, purchase.Paid, sqlc.SettlePurchaseParams{Delivered: pgtype.Bool{Bool: delivered, Valid: true},
				Transaction: pgtype.Text{String: transaction, Valid: transaction != ""}}, now)
		default:
			return p, ErrState
		}
	})
}

// RecordTaken settles a purchase whose payment was found settled on its
// network. Nobody knows whether the seller delivered.
func (s *Store) RecordTaken(ctx context.Context, id uuid.UUID, now time.Time) (Purchase, error) {
	return s.step(ctx, id, func(tx pgx.Tx, p Purchase) (Purchase, error) {
		switch purchase.State(p.State) {
		case purchase.Paid:
			return p, nil
		case purchase.Signed, purchase.Unknown:
			return s.settle(ctx, tx, p, purchase.Paid, sqlc.SettlePurchaseParams{}, now)
		default:
			return p, ErrState
		}
	})
}

// RecordNotPaid gives the price back once a signed payment has expired and
// was found not to be settled. A seller's word is not enough before that,
// because it holds the signed payment.
func (s *Store) RecordNotPaid(ctx context.Context, id uuid.UUID, now time.Time) (Purchase, error) {
	return s.step(ctx, id, func(tx pgx.Tx, p Purchase) (Purchase, error) {
		switch purchase.State(p.State) {
		case purchase.NotPaid:
			return p, nil
		case purchase.Signed, purchase.Unknown:
			if !now.After(p.ExpiresAt) {
				return p, ErrStillPayable
			}
			return s.settle(ctx, tx, p, purchase.NotPaid, sqlc.SettlePurchaseParams{}, now)
		default:
			return p, ErrState
		}
	})
}

func (s *Store) settle(ctx context.Context, tx pgx.Tx, p Purchase, to purchase.State, set sqlc.SettlePurchaseParams, now time.Time) (Purchase, error) {
	totals, err := s.q.LockTotals(ctx, tx, sqlc.LockTotalsParams{PolicyIds: p.PolicyIds, Livemode: p.Livemode, ReservedOn: p.ReservedOn})
	if err != nil {
		return p, fmt.Errorf("lock purchase totals: %w", err)
	}
	var spent int64
	if to == purchase.Paid {
		spent = p.PriceMicrousd
	}
	for _, t := range totals {
		if err := s.q.SettleTotal(ctx, tx, sqlc.SettleTotalParams{PolicyID: t.PolicyID, Period: t.Period, StartsOn: t.StartsOn, Livemode: p.Livemode, Held: p.PriceMicrousd, Spent: spent}); err != nil {
			return p, fmt.Errorf("settle purchase total: %w", err)
		}
	}
	set.ID, set.State, set.AsOf = p.ID, string(to), now
	out, err := s.q.SettlePurchase(ctx, tx, set)
	return out, wrap(err, "settle purchase")
}

// Sweep moves on up to limit purchases whose step ran out, such as those of a
// process that died, and returns how many. Nobody answered: expired, but a
// person's no stays a no. Reserved
// but never signed: the price is given back. Signed: unknown, and the price
// stays held until somebody finds out.
func (s *Store) Sweep(ctx context.Context, now time.Time, limit int) (int, error) {
	ids, err := s.q.DuePurchases(ctx, s.pool, sqlc.DuePurchasesParams{AsOf: now, MaxRows: int32(limit)})
	if err != nil {
		return 0, fmt.Errorf("list due purchases: %w", err)
	}
	moved := 0
	for _, id := range ids {
		_, err := s.step(ctx, id, func(tx pgx.Tx, p Purchase) (Purchase, error) {
			if now.Before(p.ExpiresAt) {
				return p, ErrState
			}
			next := purchase.Expired
			switch purchase.State(p.State) {
			case purchase.Awaiting:
				answer, err := s.answer(ctx, tx, p)
				if err != nil {
					return p, err
				}
				if answer.Decision == api.AgentRunApprovalDecisionDeny {
					return s.decide(ctx, tx, p, answer, now)
				}
			case purchase.Approved:
			case purchase.Signed:
				next = purchase.Unknown
			case purchase.Reserved:
				return s.settle(ctx, tx, p, purchase.NotPaid, sqlc.SettlePurchaseParams{}, now)
			default:
				return p, ErrState
			}
			out, err := s.q.SetState(ctx, tx, sqlc.SetStateParams{ID: id, State: string(next), Reason: p.Reason, ExpiresAt: p.ExpiresAt, AsOf: now})
			return out, wrap(err, "expire purchase")
		})
		switch {
		case err == nil:
			moved++
		case !errors.Is(err, ErrState) && !errors.Is(err, ErrNotFound):
			return moved, err
		}
	}
	return moved, nil
}

// Purchase returns one purchase of the organization.
func (s *Store) Purchase(ctx context.Context, org, id uuid.UUID) (Purchase, error) {
	p, err := s.q.Purchase(ctx, s.pool, sqlc.PurchaseParams{ID: id, OrgID: org})
	if errors.Is(err, pgx.ErrNoRows) {
		return Purchase{}, ErrNotFound
	}
	return p, wrap(err, "read purchase")
}

// Drift is a total that does not match the purchases it counts.
type Drift = sqlc.TotalDriftRow

// Drift returns up to limit totals that do not add up. It should be empty.
func (s *Store) Drift(ctx context.Context, limit int) ([]Drift, error) {
	rows, err := s.q.TotalDrift(ctx, s.pool, int32(limit))
	return rows, wrap(err, "compare purchase totals")
}

// step locks a purchase and moves it on. The database keeps nothing that
// move did if it fails.
func (s *Store) step(ctx context.Context, id uuid.UUID, move func(pgx.Tx, Purchase) (Purchase, error)) (Purchase, error) {
	var out Purchase
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.q.LockPurchase(ctx, tx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock purchase: %w", err)
		}
		if out, err = move(tx, p); err != nil || out.State == p.State {
			return err
		}
		return s.announce(ctx, tx, out)
	})
	if err != nil {
		return Purchase{}, err
	}
	return out, nil
}

func wrap(err error, what string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func tooMany(err error, what string) error {
	if err == nil {
		return ErrTooMany
	}
	return wrap(err, what)
}

func found(n int64, err error, what string) error {
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return wrap(err, what)
}

func day(t time.Time) pgtype.Date {
	t = t.UTC()
	return pgtype.Date{Time: time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), Valid: true}
}

func month(t time.Time) pgtype.Date {
	t = t.UTC()
	return pgtype.Date{Time: time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC), Valid: true}
}
