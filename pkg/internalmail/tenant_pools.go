package internalmail

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	q "github.com/onebox-faas/faas/pkg/internalmail/sqlc"
)

// Customer email sending pools and IP warm-up (ADR-20261209094951 §4).
//
// Each tenant message is admitted into the new or established pool. The
// pool decides which local Postfix listener receives it, and so which IPs
// send it. A warming pool submits at most its customer_email_policy cap a
// UTC day across all tenants; recipients past the cap wait, queued, for the
// next day and expire with their message as usual.

// TenantAccountCreatedHeader carries the account's creation time (RFC 3339)
// on a tenant send, for the trust rule's minimum age.
const TenantAccountCreatedHeader = "X-Gregale-Account-Created"

// poolWarmupCode settles a recipient held by its pool's warm-up cap.
const poolWarmupCode = "pool_warmup"

// trustCacheTTL is how long a tenant's pool decision is reused.
const trustCacheTTL = 10 * time.Minute

type accountCreatedKey struct{}

func withAccountCreated(ctx context.Context, created time.Time) context.Context {
	return context.WithValue(ctx, accountCreatedKey{}, created)
}

// PolicyValue holds the live customer_email_policy. The zero value serves
// the defaults.
type PolicyValue struct {
	mu     sync.RWMutex
	policy *api.CustomerEmailPolicy
}

// Apply parses and installs a customer_email_policy value.
func (v *PolicyValue) Apply(raw json.RawMessage) error {
	p, err := api.ParseCustomerEmailPolicy(raw)
	if err != nil {
		return err
	}
	v.mu.Lock()
	v.policy = &p
	v.mu.Unlock()
	return nil
}

// Load returns the live policy.
func (v *PolicyValue) Load() api.CustomerEmailPolicy {
	if v == nil {
		return api.DefaultCustomerEmailPolicy()
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.policy == nil {
		return api.DefaultCustomerEmailPolicy()
	}
	return *v.policy
}

// trustCache remembers one tenant's last pool decision.
type trustCache struct {
	mu      sync.Mutex
	pool    string
	created time.Time
	at      time.Time
}

// tenantPool chooses the pool of a tenant message from domain d. Test
// domain mail, accounts without a creation time and accounts that do not
// meet the trust rule use the new pool.
func (s *Service) tenantPool(ctx context.Context, d Domain) (string, error) {
	created, _ := ctx.Value(accountCreatedKey{}).(time.Time)
	if s.isTestDomain(d) || created.IsZero() {
		return api.CustomerEmailPoolNew, nil
	}
	trust := s.Policy.Load().Trust
	if s.now().Sub(created) < time.Duration(trust.MinAgeDays)*24*time.Hour {
		return api.CustomerEmailPoolNew, nil
	}
	c := s.trust
	if c == nil {
		c = &trustCache{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pool != "" && c.created.Equal(created) && s.now().Sub(c.at) < trustCacheTTL {
		return c.pool, nil
	}
	store, ok := s.Store.(*PGStore)
	if !ok {
		return api.CustomerEmailPoolNew, nil
	}
	stats, err := store.queries.TenantTrustStats(ctx, store.pool, q.TenantTrustStatsParams{Namespace: store.namespace, WindowDays: api.CustomerEmailTrustWindowDays})
	if err != nil {
		return "", err
	}
	pool := api.CustomerEmailPoolNew
	if trust.Established(s.now().Sub(created), stats.Sent, stats.Bounced, stats.Complained) {
		pool = api.CustomerEmailPoolEstablished
	}
	c.pool, c.created, c.at = pool, created, s.now()
	return pool, nil
}

// poolWarmupHeld reserves one submission from m's pool for today and
// reports whether the pool's warm-up cap holds it back instead. release,
// when not nil, returns the reservation; the caller calls it when the
// attempt did not reach the relay, so only real submissions count.
func (s *Service) poolWarmupHeld(ctx context.Context, m Message) (held bool, release func(), err error) {
	if m.Pool == "" {
		return false, nil, nil
	}
	limit, capped := s.Policy.Load().PoolDailyCap(m.Pool, s.now())
	if !capped {
		return false, nil, nil
	}
	store, ok := s.Store.(*PGStore)
	if !ok {
		return false, nil, ErrInvalid
	}
	day, err := store.queries.ReservePoolDay(ctx, store.pool, q.ReservePoolDayParams{Pool: m.Pool, Cap: limit})
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	release = func() {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := store.queries.ReleasePoolDay(releaseCtx, store.pool, q.ReleasePoolDayParams{Pool: m.Pool, Day: day}); err != nil {
			slog.WarnContext(ctx, "internal mail pool reservation not released", "pool", m.Pool, "err", err)
		}
	}
	return false, release, nil
}

// poolAttemptSubmitted reports whether an attempt that ended in state may
// have reached the relay, and so keeps its pool reservation.
func poolAttemptSubmitted(state string) bool {
	return state == "submitted" || state == "uncertain"
}

// transportFor is the transport of m's pool, or the default transport.
func (s *Service) transportFor(m Message) Transport {
	if t, ok := s.PoolTransports[m.Pool]; ok && m.Pool != "" {
		return t
	}
	return s.Transport
}

// RoundRobin spreads submissions over a pool's relay listeners, one per
// sending IP.
type RoundRobin struct {
	Transports []Transport
	next       atomic.Uint64
}

// Submit hands e to the next listener.
func (r *RoundRobin) Submit(ctx context.Context, e Envelope) (string, string) {
	if len(r.Transports) == 0 {
		return "deferred", "relay_unconfigured"
	}
	i := (r.next.Add(1) - 1) % uint64(len(r.Transports))
	return r.Transports[i].Submit(ctx, e)
}

// nextUTCDay is the start of the UTC day after t.
func nextUTCDay(t time.Time) time.Time {
	return t.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
}
