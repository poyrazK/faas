package outbound

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
)

// AccountPlans reads an account's plan for platform flag subjects, so a flag
// targeted by plan decides the same way in outboundd as in apid. Plans change
// rarely; a short cache keeps the per-call settlement path off the database.
type AccountPlans struct {
	pool *pgxpool.Pool
	ttl  time.Duration
	now  func() time.Time

	mu    sync.Mutex
	cache map[string]cachedAccountPlan
}

type cachedAccountPlan struct {
	plan    api.Plan
	expires time.Time
}

// accountPlanCacheMax bounds the cache; entries are dropped wholesale when
// it fills, which only costs a lookup per account on the next call.
const accountPlanCacheMax = 10_000

func NewAccountPlans(pool *pgxpool.Pool) *AccountPlans {
	return &AccountPlans{pool: pool, ttl: 30 * time.Second, now: time.Now, cache: map[string]cachedAccountPlan{}}
}

// Plan returns the account's plan, or "" when it cannot be read; an empty
// plan never matches a plan-targeted flag rule.
func (p *AccountPlans) Plan(ctx context.Context, accountID string) api.Plan {
	if p == nil || p.pool == nil || accountID == "" {
		return ""
	}
	now := p.now()
	p.mu.Lock()
	if c, ok := p.cache[accountID]; ok && now.Before(c.expires) {
		p.mu.Unlock()
		return c.plan
	}
	p.mu.Unlock()
	lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var plan string
	if err := p.pool.QueryRow(lookup, `SELECT plan FROM accounts WHERE id=$1::uuid`, accountID).Scan(&plan); err != nil {
		return ""
	}
	p.mu.Lock()
	if len(p.cache) >= accountPlanCacheMax {
		p.cache = map[string]cachedAccountPlan{}
	}
	p.cache[accountID] = cachedAccountPlan{plan: api.Plan(plan), expires: now.Add(p.ttl)}
	p.mu.Unlock()
	return api.Plan(plan)
}
