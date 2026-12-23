package state

import (
	"context"
	"slices"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Kinds of refusal counted per platform tenant (ADR-20261223120000 §1).
const (
	PlatformTenantRefusalFeature        = "feature"
	PlatformTenantRefusalRequestsMinute = "requests_minute"
	PlatformTenantRefusalRequestsDay    = "requests_day"
	PlatformTenantRefusalSpendCap       = "spend_cap"
	// AI customer limits, kept by outboundd: one refusal per limit,
	// integration and day.
	PlatformTenantRefusalAITokens = "ai_tokens"
	PlatformTenantRefusalAICost   = "ai_cost"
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

	// PlatformTenantUpgradeRefusals lists, by tenant ID and oldest day
	// first, the refusals from since's UTC day that still say a tenant wants
	// more than it has: those after its current plan started, AI limits
	// included, except of a feature it has at now. A suspended tenant has
	// none. An empty tenantID reads the whole account.
	PlatformTenantUpgradeRefusals(ctx context.Context, accountID, tenantID string, since, now time.Time) (map[string][]PlatformTenantRefusal, error)
	// PlatformTenantUpgradeSignals is when each of the account's tenants
	// last had an upgrade signal published.
	PlatformTenantUpgradeSignals(ctx context.Context, accountID string) (map[string]time.Time, error)
	// PublishPlatformTenantUpgradeSignal publishes the event on
	// api.CustomerEventSource and marks it published at at, in one
	// transaction. It is ErrNotFound when the tenant is gone.
	PublishPlatformTenantUpgradeSignal(ctx context.Context, accountID string, at time.Time, event api.CustomerUpgradeSignalEvent) error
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

// PlatformTenantUpgradeRefusals: the MemStore keeps no AI limit marks.
func (m *MemStore) PlatformTenantUpgradeRefusals(ctx context.Context, accountID, tenantID string, since, now time.Time) (map[string][]PlatformTenantRefusal, error) {
	all, err := m.AccountPlatformTenantRefusals(ctx, accountID, since)
	if err != nil {
		return nil, err
	}
	out := map[string][]PlatformTenantRefusal{}
	for id, rows := range all {
		if tenantID != "" && id != tenantID {
			continue
		}
		features, err := m.PlatformTenantFeaturesAt(ctx, id, now)
		if err != nil {
			continue // deleted since
		}
		started, suspended := m.tenantPlanStart(id, now)
		if suspended {
			continue
		}
		for _, r := range rows {
			has := !features.Restricted || slices.Contains(features.Plan, r.Feature) || slices.Contains(features.Granted, r.Feature)
			if !r.LastRefusedAt.After(started) || r.Kind == PlatformTenantRefusalFeature && has {
				continue
			}
			out[id] = append(out[id], r)
		}
	}
	return out, nil
}

// tenantPlanStart is when the tenant's current plan started, zero without
// one, and whether the tenant is suspended.
func (m *MemStore) tenantPlanStart(tenantID string, now time.Time) (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var started time.Time
	for _, a := range m.platformTenantPlanAssignments {
		if a.TenantID == tenantID && !a.EffectiveFrom.After(now) && a.EffectiveFrom.After(started) {
			started = a.EffectiveFrom
		}
	}
	return started, m.platformTenants[tenantID].Status == PlatformTenantSuspended
}

func (m *MemStore) PlatformTenantUpgradeSignals(_ context.Context, accountID string) (map[string]time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]time.Time{}
	for id, at := range m.platformTenantUpgradeSignals {
		if m.platformTenants[id].AccountID == accountID {
			out[id] = at
		}
	}
	return out, nil
}

func (m *MemStore) PublishPlatformTenantUpgradeSignal(_ context.Context, accountID string, at time.Time, event api.CustomerUpgradeSignalEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.platformTenants[event.TenantID]; !ok || t.AccountID != accountID {
		return ErrNotFound
	}
	if err := m.publishPlatformEventLocked(accountID, api.CustomerEventSource, api.CustomerEventUpgradeSignal, "", "", event, at.UTC()); err != nil {
		return err
	}
	if m.platformTenantUpgradeSignals == nil {
		m.platformTenantUpgradeSignals = map[string]time.Time{}
	}
	m.platformTenantUpgradeSignals[event.TenantID] = at.UTC()
	return nil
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
