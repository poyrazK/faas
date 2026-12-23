package state

import (
	"context"
	"sort"
	"time"
)

// Kinds of refusal counted per platform tenant (ADR-20261223120000 §1).
const (
	PlatformTenantRefusalFeature        = "feature"
	PlatformTenantRefusalRequestsMinute = "requests_minute"
	PlatformTenantRefusalRequestsDay    = "requests_day"
	PlatformTenantRefusalSpendCap       = "spend_cap"
)

// PlatformTenantRefusal counts a tenant's refusals of one kind on one UTC
// day. Feature is the feature's key when Kind is
// PlatformTenantRefusalFeature, else empty.
type PlatformTenantRefusal struct {
	AccountID     string
	TenantID      string
	Day           time.Time
	Kind          string
	Feature       string
	Refusals      int64
	LastRefusedAt time.Time
}

// PlatformTenantRefusalStore keeps the daily refusal counts.
type PlatformTenantRefusalStore interface {
	// AddPlatformTenantRefusals adds a batch to the stored counts. No two
	// rows of a batch share tenant, day, kind and feature. Rows of a deleted
	// tenant are skipped.
	AddPlatformTenantRefusals(ctx context.Context, rows []PlatformTenantRefusal) error
	// AccountPlatformTenantRefusals lists the account's counts from since's
	// UTC day by tenant ID, oldest day first.
	AccountPlatformTenantRefusals(ctx context.Context, accountID string, since time.Time) (map[string][]PlatformTenantRefusal, error)
	// PrunePlatformTenantRefusals deletes counts before before's UTC day.
	PrunePlatformTenantRefusals(ctx context.Context, before time.Time) (int64, error)
}

var (
	_ PlatformTenantRefusalStore = (*PgStore)(nil)
	_ PlatformTenantRefusalStore = (*MemStore)(nil)
)

type memTenantRefusalKey struct {
	tenantID      string
	day           time.Time
	kind, feature string
}

func (m *MemStore) AddPlatformTenantRefusals(_ context.Context, rows []PlatformTenantRefusal) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.platformTenantRefusals == nil {
		m.platformTenantRefusals = map[memTenantRefusalKey]PlatformTenantRefusal{}
	}
	for _, r := range rows {
		if t, ok := m.platformTenants[r.TenantID]; !ok || t.AccountID != r.AccountID {
			continue
		}
		r.Day, r.LastRefusedAt = healthDay(r.Day), r.LastRefusedAt.UTC()
		key := memTenantRefusalKey{r.TenantID, r.Day, r.Kind, r.Feature}
		if old, ok := m.platformTenantRefusals[key]; ok {
			r.Refusals += old.Refusals
			if old.LastRefusedAt.After(r.LastRefusedAt) {
				r.LastRefusedAt = old.LastRefusedAt
			}
		}
		m.platformTenantRefusals[key] = r
	}
	return nil
}

func (m *MemStore) AccountPlatformTenantRefusals(_ context.Context, accountID string, since time.Time) (map[string][]PlatformTenantRefusal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string][]PlatformTenantRefusal{}
	for _, r := range m.platformTenantRefusals {
		if r.AccountID == accountID && !r.Day.Before(healthDay(since)) {
			out[r.TenantID] = append(out[r.TenantID], r)
		}
	}
	for _, rows := range out {
		sort.Slice(rows, func(i, j int) bool {
			a, b := rows[i], rows[j]
			if !a.Day.Equal(b.Day) {
				return a.Day.Before(b.Day)
			}
			if a.Kind != b.Kind {
				return a.Kind < b.Kind
			}
			return a.Feature < b.Feature
		})
	}
	return out, nil
}

func (m *MemStore) PrunePlatformTenantRefusals(_ context.Context, before time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for key := range m.platformTenantRefusals {
		if key.day.Before(healthDay(before)) {
			delete(m.platformTenantRefusals, key)
			n++
		}
	}
	return n, nil
}

// budgetRefusalDaysLocked counts each tenant's UTC days since since on which
// its request budget refused a request.
func (m *MemStore) budgetRefusalDaysLocked(accountID string, since time.Time) map[string]int64 {
	days := map[string]map[time.Time]bool{}
	for key, r := range m.platformTenantRefusals {
		if r.AccountID != accountID || key.day.Before(healthDay(since)) ||
			key.kind != PlatformTenantRefusalRequestsMinute && key.kind != PlatformTenantRefusalRequestsDay {
			continue
		}
		if days[key.tenantID] == nil {
			days[key.tenantID] = map[time.Time]bool{}
		}
		days[key.tenantID][key.day] = true
	}
	out := map[string]int64{}
	for id, d := range days {
		out[id] = int64(len(d))
	}
	return out
}
