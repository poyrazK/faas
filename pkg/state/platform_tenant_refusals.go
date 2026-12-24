package state

import (
	"context"
	"slices"
	"sort"
	"strings"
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
// day. Features is every key the request lacked, sorted, when Kind is
// PlatformTenantRefusalFeature, else empty.
type PlatformTenantRefusal struct {
	AccountID     string
	TenantID      string
	Day           time.Time
	Kind          string
	Features      []string
	Refusals      int64
	LastRefusedAt time.Time
	// Limit is the request budget or spend cap (millicents) that refused;
	// PlatformTenantUpgradeRefusals gives the limit now in force instead.
	// It is 0 for a feature.
	Limit int64
	// OwnLimit is set on an AI limit given to this customer, which outranks
	// its plan's. DefaultLimit is the lowest AI limit its integrations give
	// a customer whose plan sets none; 0 is no limit.
	OwnLimit     bool
	DefaultLimit int64
}

// PlatformTenantUpgradeMark is a tenant's last published upgrade signal.
type PlatformTenantUpgradeMark struct {
	PublishedAt time.Time
	// RefusedThrough is the last refusal the signal counted.
	RefusedThrough time.Time
}

// PlatformTenantRefusalStore keeps the daily refusal counts.
type PlatformTenantRefusalStore interface {
	// AddPlatformTenantRefusals adds a batch to the stored counts, each
	// row under its Limit and the plan the tenant had at LastRefusedAt. A row must not
	// span a plan change, which is always on the minute. Rows of a deleted
	// tenant are skipped.
	AddPlatformTenantRefusals(ctx context.Context, rows []PlatformTenantRefusal) error
	// AccountPlatformTenantRefusals lists the account's counts from since's
	// UTC day by tenant ID, oldest day first; a day has a row per plan
	// and limit.
	AccountPlatformTenantRefusals(ctx context.Context, accountID string, since time.Time) (map[string][]PlatformTenantRefusal, error)
	// PrunePlatformTenantRefusals deletes counts before before's UTC day.
	PrunePlatformTenantRefusals(ctx context.Context, before time.Time) (int64, error)

	// PlatformTenantUpgradeRefusals lists, by tenant ID and oldest day
	// first, the refusals from since's UTC day that still say a tenant wants
	// more than it has: those under its current plan, AI limits included,
	// by a limit not raised since, with only the features it lacks at now
	// and a route needs. A tenant that is suspended or about to change plan
	// has none. An empty tenantID reads the whole account.
	PlatformTenantUpgradeRefusals(ctx context.Context, accountID, tenantID string, since, now time.Time) (map[string][]PlatformTenantRefusal, error)
	// PlatformTenantUpgradeSignals is the last upgrade signal published for
	// each of the account's tenants.
	PlatformTenantUpgradeSignals(ctx context.Context, accountID string) (map[string]PlatformTenantUpgradeMark, error)
	// PublishPlatformTenantUpgradeSignal publishes the event on
	// api.CustomerEventSource and stores mark, in one transaction. It is ErrNotFound when the tenant is gone.
	PublishPlatformTenantUpgradeSignal(ctx context.Context, accountID string, mark PlatformTenantUpgradeMark, event api.CustomerUpgradeSignalEvent) error
}

var (
	_ PlatformTenantRefusalStore = (*PgStore)(nil)
	_ PlatformTenantRefusalStore = (*MemStore)(nil)
)

type memTenantRefusalKey struct {
	tenantID       string
	day, planFrom  time.Time
	kind, features string
	limit          int64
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
		r.Features = slices.Clone(r.Features)
		planFrom, _ := m.tenantPlanStartLocked(r.TenantID, r.LastRefusedAt)
		key := memTenantRefusalKey{r.TenantID, r.Day, planFrom, r.Kind, strings.Join(r.Features, ","), r.Limit}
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
			if c := slices.Compare(a.Features, b.Features); c != 0 {
				return c < 0
			}
			if a.Limit != b.Limit {
				return a.Limit < b.Limit
			}
			return a.LastRefusedAt.Before(b.LastRefusedAt)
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
		started, wants := m.tenantWantsMore(id, now)
		if !wants {
			continue
		}
		needed, limits := m.tenantLimitsNow(accountID, id)
		for _, r := range rows {
			r.Features = slices.DeleteFunc(slices.Clone(r.Features), func(f string) bool {
				return !features.Restricted || slices.Contains(features.Plan, f) || slices.Contains(features.Granted, f) || !needed[f]
			})
			limit, limited := limits[r.Kind]
			lifted := !limited || limit > r.Limit
			if r.Kind == PlatformTenantRefusalFeature {
				lifted = len(r.Features) == 0
			}
			if lifted || r.LastRefusedAt.Before(started) {
				continue
			}
			r.Limit = limit
			// Rows that lacked different features may now lack the same ones.
			same := slices.IndexFunc(out[id], func(o PlatformTenantRefusal) bool {
				return o.Day.Equal(r.Day) && o.Kind == r.Kind && slices.Equal(o.Features, r.Features)
			})
			if same < 0 {
				out[id] = append(out[id], r)
				continue
			}
			merged := &out[id][same]
			merged.Refusals += r.Refusals
			if r.LastRefusedAt.After(merged.LastRefusedAt) {
				merged.LastRefusedAt = r.LastRefusedAt
			}
		}
	}
	return out, nil
}

// tenantWantsMore is when the tenant's plan at now started, zero without
// one, and false when the tenant is suspended or about to change plan.
func (m *MemStore) tenantWantsMore(tenantID string, now time.Time) (time.Time, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	started, next := m.tenantPlanStartLocked(tenantID, now)
	for _, c := range m.platformTenantPlanChanges {
		next = next || c.TenantID == tenantID && c.Status == PlatformTenantPlanChangePending
	}
	return started, !next && m.platformTenants[tenantID].Status != PlatformTenantSuspended
}

// tenantLimitsNow is the features the account's routes need, and the
// tenant's request budgets and spend cap by refusal kind; an unlimited one is
// absent.
func (m *MemStore) tenantLimitsNow(accountID, tenantID string) (needed map[string]bool, limits map[string]int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	needed, limits = map[string]bool{}, map[string]int64{}
	for _, r := range m.platformTenantFeatureRoutes {
		if r.AccountID == accountID && m.apps[r.AppID].Status != AppDeleted {
			needed[r.FeatureKey] = true
		}
	}
	budget := m.platformTenantBudgets[tenantID]
	if budget.MaxRequestsPerMinute > 0 {
		limits[PlatformTenantRefusalRequestsMinute] = budget.MaxRequestsPerMinute
	}
	if budget.MaxRequestsPerDay > 0 {
		limits[PlatformTenantRefusalRequestsDay] = budget.MaxRequestsPerDay
	}
	if spendCap, ok := m.platformTenantSpendCaps[tenantID]; ok {
		limits[PlatformTenantRefusalSpendCap] = spendCap.MonthlyCapMillicents
	}
	return needed, limits
}

// tenantPlanStartLocked is when the tenant's plan at at started, zero
// without one, and whether another plan starts later.
func (m *MemStore) tenantPlanStartLocked(tenantID string, at time.Time) (started time.Time, next bool) {
	for _, a := range m.platformTenantPlanAssignments {
		switch {
		case a.TenantID != tenantID:
		case a.EffectiveFrom.After(at):
			next = true
		case a.EffectiveFrom.After(started):
			started = a.EffectiveFrom
		}
	}
	return started, next
}

func (m *MemStore) PlatformTenantUpgradeSignals(_ context.Context, accountID string) (map[string]PlatformTenantUpgradeMark, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]PlatformTenantUpgradeMark{}
	for id, mark := range m.platformTenantUpgradeSignals {
		if m.platformTenants[id].AccountID == accountID {
			out[id] = mark
		}
	}
	return out, nil
}

func (m *MemStore) PublishPlatformTenantUpgradeSignal(_ context.Context, accountID string, mark PlatformTenantUpgradeMark, event api.CustomerUpgradeSignalEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.platformTenants[event.TenantID]; !ok || t.AccountID != accountID {
		return ErrNotFound
	}
	if err := m.publishPlatformEventLocked(accountID, api.CustomerEventSource, api.CustomerEventUpgradeSignal, "", "", event, mark.PublishedAt.UTC()); err != nil {
		return err
	}
	if m.platformTenantUpgradeSignals == nil {
		m.platformTenantUpgradeSignals = map[string]PlatformTenantUpgradeMark{}
	}
	m.platformTenantUpgradeSignals[event.TenantID] = PlatformTenantUpgradeMark{PublishedAt: mark.PublishedAt.UTC(), RefusedThrough: mark.RefusedThrough.UTC()}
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
