package state

import (
	"context"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// PlatformTenantHealth is one platform tenant's stored health score
// (ADR-20261220191127 §2): the owner's view (every signal) and the tenant's
// own view (without negative margin), and the UTC day each event kind last
// published.
type PlatformTenantHealth struct {
	AccountID    string
	TenantID     string
	Owner        api.CustomerHealth
	Tenant       api.CustomerHealth
	ComputedAt   time.Time
	BandEventDay *time.Time
	DropEventDay *time.Time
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
	}
	h.ComputedAt = h.ComputedAt.UTC()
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

var (
	_ PlatformTenantHealthStore = (*MemStore)(nil)
	_ PlatformTenantHealthStore = (*PgStore)(nil)
)
