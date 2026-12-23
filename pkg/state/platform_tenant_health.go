package state

import (
	"context"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// PlatformTenantHealth is one platform tenant's stored health score
// (ADR-20261220191127 §2): the owner's view (every signal) and the tenant's
// own view (without negative margin), the UTC day each event kind last
// published, and the band the last band event announced (PublishedBand,
// empty before any; empty on save keeps the stored one).
type PlatformTenantHealth struct {
	AccountID     string
	TenantID      string
	Owner         api.CustomerHealth
	Tenant        api.CustomerHealth
	ComputedAt    time.Time
	BandEventDay  *time.Time
	DropEventDay  *time.Time
	PublishedBand string
	// Events are published on api.CustomerEventSource in the transaction
	// that saves h (§3); they are not stored with it.
	Events []PlatformTenantHealthEvent
}

// PlatformTenantHealthEvent is one gregale.customers event: Data is
// api.CustomerHealthBandChangedEvent or api.CustomerHealthDroppedEvent.
type PlatformTenantHealthEvent struct {
	Type string
	Data any
}

// PlatformTenantTrialEnding is a tenant trial that ends soon. PlanAfter: a
// plan was assigned to the tenant since its trial started.
type PlatformTenantTrialEnding struct {
	EndsAt    time.Time
	PlanAfter bool
}

// PlatformTenantHealthSignals are an account's billing and limit signals by
// tenant ID, read once per pass.
type PlatformTenantHealthSignals struct {
	// OverdueStatements counts exported statements unpaid past their due date.
	OverdueStatements map[string]int
	// AILimitRefusals counts UTC days on which an AI customer limit refused
	// one of the tenant's calls.
	AILimitRefusals map[string]int64
	// BudgetRefusalDays counts UTC days on which the tenant's request budget
	// refused a request (ADR-20261223120000 §6).
	BudgetRefusalDays map[string]int64
	TrialsEnding      map[string]PlatformTenantTrialEnding
}

// PlatformTenantHealthDay is a tenant's owner score on one UTC day.
type PlatformTenantHealthDay struct {
	Day   time.Time
	Score int
	Band  string
}

// PlatformTenantHealthStore keeps tenants' health scores.
type PlatformTenantHealthStore interface {
	// PlatformTenantHealth is ErrNotFound before the first score.
	PlatformTenantHealth(ctx context.Context, accountID, tenantID string) (PlatformTenantHealth, error)
	// SavePlatformTenantHealth stores h as the tenant's current score and as
	// its point for h.ComputedAt's UTC day, in one transaction. Event days
	// left nil keep their stored value.
	SavePlatformTenantHealth(ctx context.Context, h PlatformTenantHealth) error
	// PlatformTenantHealthDays lists the tenant's daily points from since's
	// UTC day, oldest first.
	PlatformTenantHealthDays(ctx context.Context, accountID, tenantID string, since time.Time) ([]PlatformTenantHealthDay, error)
	// PrunePlatformTenantHealthDays deletes points before before's UTC day.
	PrunePlatformTenantHealthDays(ctx context.Context, before time.Time) (int64, error)

	// PlatformTenantHealthAccounts lists accounts with platform tenants after
	// after, in ID order.
	PlatformTenantHealthAccounts(ctx context.Context, after string, limit int) ([]string, error)
	// AccountPlatformTenantHealth is every stored score of the account by
	// tenant ID; the tenant's own view is left out.
	AccountPlatformTenantHealth(ctx context.Context, accountID string) (map[string]PlatformTenantHealth, error)
	// AccountPlatformTenantHealthDays is the account's daily points from
	// since's UTC day by tenant ID, oldest first.
	AccountPlatformTenantHealthDays(ctx context.Context, accountID string, since time.Time) (map[string][]PlatformTenantHealthDay, error)
	// PlatformTenantHealthSignals reads the account's overdue statements, AI
	// limit and request budget refusals since since and trials ending in (now, now+ahead].
	PlatformTenantHealthSignals(ctx context.Context, accountID string, now, since time.Time, ahead time.Duration) (PlatformTenantHealthSignals, error)
	// TryAcquireCustomerHealthLock makes one non-blocking attempt at the
	// pass's lock, so one apid replica scores at a time and events are not
	// published twice; release frees it.
	TryAcquireCustomerHealthLock(ctx context.Context) (release func(context.Context), acquired bool, err error)
}

// healthDay is t's UTC day at midnight.
func healthDay(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

type memTenantHealthDayKey struct {
	tenantID string
	day      time.Time
}

type memTenantHealthDay struct {
	accountID string
	point     PlatformTenantHealthDay
}

func (m *MemStore) PlatformTenantHealth(_ context.Context, accountID, tenantID string) (PlatformTenantHealth, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.platformTenantHealth[tenantID]
	if !ok || h.AccountID != accountID {
		return PlatformTenantHealth{}, ErrNotFound
	}
	return h, nil
}

func (m *MemStore) SavePlatformTenantHealth(_ context.Context, h PlatformTenantHealth) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.platformTenantHealth == nil {
		m.platformTenantHealth = map[string]PlatformTenantHealth{}
		m.platformTenantHealthDays = map[memTenantHealthDayKey]memTenantHealthDay{}
	}
	if old, ok := m.platformTenantHealth[h.TenantID]; ok {
		if old.AccountID != h.AccountID {
			return ErrNotFound
		}
		if h.BandEventDay == nil {
			h.BandEventDay = old.BandEventDay
		}
		if h.DropEventDay == nil {
			h.DropEventDay = old.DropEventDay
		}
		if h.PublishedBand == "" {
			h.PublishedBand = old.PublishedBand
		}
	}
	h.ComputedAt = h.ComputedAt.UTC()
	for _, e := range h.Events {
		if err := m.publishPlatformEventLocked(h.AccountID, api.CustomerEventSource, e.Type, "", "", e.Data, h.ComputedAt); err != nil {
			return err
		}
	}
	h.Events = nil
	m.platformTenantHealth[h.TenantID] = h
	day := healthDay(h.ComputedAt)
	m.platformTenantHealthDays[memTenantHealthDayKey{h.TenantID, day}] = memTenantHealthDay{
		accountID: h.AccountID, point: PlatformTenantHealthDay{Day: day, Score: h.Owner.Score, Band: h.Owner.Band}}
	return nil
}

func (m *MemStore) PlatformTenantHealthDays(_ context.Context, accountID, tenantID string, since time.Time) ([]PlatformTenantHealthDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	from := healthDay(since)
	out := []PlatformTenantHealthDay{}
	for k, v := range m.platformTenantHealthDays {
		if k.tenantID == tenantID && v.accountID == accountID && !k.day.Before(from) {
			out = append(out, v.point)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day.Before(out[j].Day) })
	return out, nil
}

func (m *MemStore) PrunePlatformTenantHealthDays(_ context.Context, before time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cut := healthDay(before)
	var n int64
	for k := range m.platformTenantHealthDays {
		if k.day.Before(cut) {
			delete(m.platformTenantHealthDays, k)
			n++
		}
	}
	return n, nil
}

func (m *MemStore) PlatformTenantHealthAccounts(_ context.Context, after string, limit int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for _, t := range m.platformTenants {
		if t.AccountID > after {
			seen[t.AccountID] = true
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) AccountPlatformTenantHealth(_ context.Context, accountID string) (map[string]PlatformTenantHealth, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]PlatformTenantHealth{}
	for id, h := range m.platformTenantHealth {
		if h.AccountID == accountID {
			h.Tenant = api.CustomerHealth{}
			out[id] = h
		}
	}
	return out, nil
}

func (m *MemStore) AccountPlatformTenantHealthDays(_ context.Context, accountID string, since time.Time) (map[string][]PlatformTenantHealthDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	from := healthDay(since)
	out := map[string][]PlatformTenantHealthDay{}
	for k, v := range m.platformTenantHealthDays {
		if v.accountID == accountID && !k.day.Before(from) {
			out[k.tenantID] = append(out[k.tenantID], v.point)
		}
	}
	for _, days := range out {
		sort.Slice(days, func(i, j int) bool { return days[i].Day.Before(days[j].Day) })
	}
	return out, nil
}

// PlatformTenantHealthSignals: the MemStore keeps no AI limit markers
// (outboundd writes them in Postgres), so AILimitRefusals is empty.
func (m *MemStore) PlatformTenantHealthSignals(_ context.Context, accountID string, now, since time.Time, ahead time.Duration) (PlatformTenantHealthSignals, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := PlatformTenantHealthSignals{OverdueStatements: map[string]int{}, AILimitRefusals: map[string]int64{},
		BudgetRefusalDays: m.budgetRefusalDaysLocked(accountID, since), TrialsEnding: map[string]PlatformTenantTrialEnding{}}
	for _, e := range m.statementInvoiceExports {
		if e.SourceKind != StatementSourcePlatformTenant || e.AccountID != accountID || !overdueExport(e, 0, now) {
			continue
		}
		if statement, ok := m.platformTenantStatements[e.StatementID]; ok && statement.AccountID == accountID {
			out.OverdueStatements[statement.TenantID]++
		}
	}
	for tenantID, t := range m.platformTenantTrials {
		if t.AccountID != accountID || !t.EndsAt.After(now) || t.EndsAt.After(now.Add(ahead)) {
			continue
		}
		ending := PlatformTenantTrialEnding{EndsAt: t.EndsAt.UTC()}
		for _, a := range m.platformTenantPlanAssignments {
			if a.AccountID == accountID && a.TenantID == tenantID && !a.CreatedAt.Before(t.StartsAt) {
				ending.PlanAfter = true
			}
		}
		out.TrialsEnding[tenantID] = ending
	}
	return out, nil
}

func (m *MemStore) TryAcquireCustomerHealthLock(context.Context) (func(context.Context), bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.customerHealthLocked {
		return nil, false, nil
	}
	m.customerHealthLocked = true
	return func(context.Context) {
		m.mu.Lock()
		m.customerHealthLocked = false
		m.mu.Unlock()
	}, true, nil
}

var (
	_ PlatformTenantHealthStore = (*MemStore)(nil)
	_ PlatformTenantHealthStore = (*PgStore)(nil)
)
