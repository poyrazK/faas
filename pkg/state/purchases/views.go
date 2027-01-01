package purchases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/purchase"
	"github.com/onebox-faas/faas/pkg/state/purchases/sqlc"
)

// What people read and webhooks carry (ADR-20261231203032 §9).

// ErrTooMany means the organization is at a cap of api/limits.go.
var ErrTooMany = errors.New("purchases: too many")

// Policy is a stored purchase policy.
type Policy = sqlc.AgentPurchasePolicy

// View is a purchase as the API and webhooks show it. The signed payment and
// its nonce are left out.
func View(p Purchase) api.AgentPurchase {
	out := api.AgentPurchase{ID: p.ID.String(), State: p.State, RunID: p.RunID.String(), AgentID: p.AgentID.String(), Tenant: text(p.PlatformTenantID),
		ConnectionID: p.ConnectionID.String(), Livemode: p.Livemode, Seller: p.Seller, Method: p.Method, URL: p.Url, Recipient: p.Recipient, Network: p.Network,
		PriceMicroUSD: p.PriceMicrousd, Purpose: p.Purpose, Reason: p.Reason, ApprovalID: text(p.ApprovalID), Transaction: p.Transaction.String,
		CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC()}
	if p.DecidedAt.Valid {
		at := p.DecidedAt.Time.UTC()
		out.DecidedAt = &at
	}
	if p.SettledAt.Valid {
		at := p.SettledAt.Time.UTC()
		out.SettledAt = &at
	}
	if p.Delivered.Valid {
		out.Delivered = &p.Delivered.Bool
	}
	return out
}

func text(id uuid.NullUUID) string {
	if !id.Valid {
		return ""
	}
	return id.UUID.String()
}

// announce queues the event of the state a purchase just entered, in the
// transaction that moved it.
func (s *Store) announce(ctx context.Context, tx pgx.Tx, p Purchase) error {
	var event string
	switch purchase.State(p.State) {
	case purchase.Paid:
		event = api.AgentPurchasePaidWebhookEvent
	case purchase.Refused:
		event = api.AgentPurchaseRefusedWebhookEvent
	case purchase.Unknown:
		event = api.AgentPurchaseUnknownWebhookEvent
	case purchase.NotPaid:
		event = api.AgentPurchaseNotPaidWebhookEvent
	default:
		return nil
	}
	payload, err := json.Marshal(View(p))
	if err != nil {
		return fmt.Errorf("encode purchase webhook: %w", err)
	}
	return wrap(s.q.QueueWebhook(ctx, tx, sqlc.QueueWebhookParams{AccountID: p.AccountID, PurchaseID: p.ID, Event: event, Payload: payload}), "queue purchase webhook")
}

// Limit is one total that covers a purchase, and what is used of it.
type Limit struct {
	// Reason is purchase.ReasonDay or purchase.ReasonMonth.
	Reason        string
	Agent, Tenant bool
	Max, Used     int64
}

// Limits returns the totals that a purchase has to fit in, as they are now.
func (s *Store) Limits(ctx context.Context, p Purchase, now time.Time) ([]Limit, error) {
	var out []Limit
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := s.q.PoliciesFor(ctx, tx, sqlc.PoliciesForParams{OrgID: p.OrgID, AgentID: uuid.NullUUID{UUID: p.AgentID, Valid: true}, PlatformTenantID: p.PlatformTenantID})
		if err != nil {
			return fmt.Errorf("read purchase policies: %w", err)
		}
		used, err := s.used(ctx, tx, rows, p.Livemode, now)
		if err != nil {
			return err
		}
		for _, r := range rows {
			add := func(reason string, limit, used int64) {
				if limit > 0 {
					out = append(out, Limit{Reason: reason, Agent: r.AgentID.Valid, Tenant: r.PlatformTenantID.Valid, Max: limit, Used: used})
				}
			}
			add(purchase.ReasonDay, r.MaxPerDayMicrousd, used[r.ID].DayMicroUSD)
			add(purchase.ReasonMonth, r.MaxPerMonthMicrousd, used[r.ID].MonthMicroUSD)
		}
		return nil
	})
	return out, err
}

func (s *Store) used(ctx context.Context, db sqlc.DBTX, policies []Policy, livemode bool, now time.Time) (map[uuid.UUID]api.PurchaseUse, error) {
	ids := make([]uuid.UUID, 0, len(policies))
	for _, p := range policies {
		ids = append(ids, p.ID)
	}
	rows, err := s.q.TotalsNow(ctx, db, sqlc.TotalsNowParams{PolicyIds: ids, Livemode: livemode, Today: day(now)})
	if err != nil {
		return nil, fmt.Errorf("read purchase totals: %w", err)
	}
	out := make(map[uuid.UUID]api.PurchaseUse, len(ids))
	for _, r := range rows {
		u := out[r.PolicyID]
		if r.Period == "day" {
			u.DayMicroUSD = r.Used
		} else {
			u.MonthMicroUSD = r.Used
		}
		out[r.PolicyID] = u
	}
	return out, nil
}

// PolicyUse is a policy with what its purchases used.
type PolicyUse struct {
	Policy
	Used, UsedTest api.PurchaseUse
}

// Policies lists the organization's policies, its own first.
func (s *Store) Policies(ctx context.Context, org uuid.UUID, now time.Time) ([]PolicyUse, error) {
	rows, err := s.q.Policies(ctx, s.pool, sqlc.PoliciesParams{OrgID: org, MaxRows: api.AgentPurchasePoliciesMax})
	if err != nil {
		return nil, fmt.Errorf("list purchase policies: %w", err)
	}
	live, err := s.used(ctx, s.pool, rows, true, now)
	if err != nil {
		return nil, err
	}
	test, err := s.used(ctx, s.pool, rows, false, now)
	if err != nil {
		return nil, err
	}
	out := make([]PolicyUse, 0, len(rows))
	for _, r := range rows {
		out = append(out, PolicyUse{Policy: r, Used: live[r.ID], UsedTest: test[r.ID]})
	}
	return out, nil
}

// Connections lists the organization's wallets that were not removed.
func (s *Store) Connections(ctx context.Context, org uuid.UUID) ([]Connection, error) {
	rows, err := s.q.Connections(ctx, s.pool, sqlc.ConnectionsParams{OrgID: org, MaxRows: api.AgentPurchaseConnectionsMax})
	return rows, wrap(err, "list payment connections")
}

// Connection returns one wallet of the organization.
func (s *Store) Connection(ctx context.Context, org, id uuid.UUID) (Connection, error) {
	c, err := s.q.Connection(ctx, s.pool, sqlc.ConnectionParams{ID: id, OrgID: org})
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, wrap(err, "read payment connection")
}

// Resume lets a paused wallet pay again.
func (s *Store) Resume(ctx context.Context, org, id uuid.UUID) error {
	n, err := s.q.ResumeConnection(ctx, s.pool, sqlc.ResumeConnectionParams{ID: id, OrgID: org})
	return found(n, err, "resume payment connection")
}

// AgentInOrg resolves the name or ID of an agent whose purchases the
// organization's policies cover.
func (s *Store) AgentInOrg(ctx context.Context, account, org uuid.UUID, agent string) (uuid.UUID, error) {
	id, err := s.q.AgentInOrg(ctx, s.pool, sqlc.AgentInOrgParams{AccountID: account, OrgID: org, Agent: agent})
	if errors.Is(err, pgx.ErrNoRows) {
		return id, ErrNotFound
	}
	return id, wrap(err, "read agent")
}

// HasTenant reports whether the tenant is the account's.
func (s *Store) HasTenant(ctx context.Context, account, tenant uuid.UUID) (bool, error) {
	ok, err := s.q.TenantExists(ctx, s.pool, sqlc.TenantExistsParams{ID: tenant, AccountID: account})
	return ok, wrap(err, "read platform tenant")
}

// Filter selects purchases to list. Empty fields select all.
type Filter struct {
	Run, Agent, Tenant, Before uuid.NullUUID
	State                      string
	Limit                      int
}

// Purchases lists the organization's purchases, newest first.
func (s *Store) Purchases(ctx context.Context, org uuid.UUID, f Filter) ([]Purchase, error) {
	rows, err := s.q.Purchases(ctx, s.pool, sqlc.PurchasesParams{OrgID: org, RunID: f.Run, AgentID: f.Agent, PlatformTenantID: f.Tenant,
		State: f.State, Before: f.Before, MaxRows: int32(f.Limit)})
	return rows, wrap(err, "list purchases")
}

// Unsettled is a payment whose network may know what became of it.
type Unsettled = sqlc.ClaimUnknownRow

// ClaimUnsettled returns up to limit unknown payments on the networks that
// nobody looked up for a while, and keeps others off them meanwhile.
func (s *Store) ClaimUnsettled(ctx context.Context, networks []string, now time.Time, limit int) ([]Unsettled, error) {
	rows, err := s.q.ClaimUnknown(ctx, s.pool, sqlc.ClaimUnknownParams{Networks: networks, AsOf: now, CheckedBefore: now.Add(-api.AgentPurchaseRecheckAfter), MaxRows: int32(limit)})
	return rows, wrap(err, "claim unknown purchases")
}
