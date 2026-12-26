package state

import (
	"context"
	"slices"
	"sort"
	"time"
)

// memAnalyticsArchive is MemStore's analytics cold tier (ADR 20261208165344).
type memAnalyticsArchive struct {
	days   map[memArchiveDayKey]AnalyticsArchivedDay
	claims map[memArchiveDayKey]memArchiveClaim
	daily  map[memArchiveDayKey]map[string]AnalyticsDailyRow // name -> row
}

type memArchiveClaim struct {
	id string
	at time.Time
}

type memArchiveDayKey struct {
	environmentID string
	day           time.Time
}

func (m *MemStore) analyticsArchiveLocked() *memAnalyticsArchive {
	fe := m.flagEventsLocked()
	if fe.archive == nil {
		fe.archive = &memAnalyticsArchive{days: map[memArchiveDayKey]AnalyticsArchivedDay{},
			claims: map[memArchiveDayKey]memArchiveClaim{}, daily: map[memArchiveDayKey]map[string]AnalyticsDailyRow{}}
	}
	return fe.archive
}

// AnalyticsArchiveCandidates implements AnalyticsArchiveStore.
func (m *MemStore) AnalyticsArchiveCandidates(_ context.Context, from, until, graceBefore time.Time, plans []string, limit int) ([]AnalyticsArchiveCandidate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.analyticsArchiveLocked()
	seen := map[memArchiveDayKey]AnalyticsArchiveCandidate{}
	for _, e := range m.flagEventsLocked().analytics {
		acct, ok := m.accounts[e.accountID]
		if !ok || acct.DeletionRequestedAt != nil || e.at.Before(from) || !e.at.Before(until) || !slices.Contains(plans, string(acct.Plan)) {
			continue
		}
		k := memArchiveDayKey{e.environmentID, AnalyticsDay(e.at)}
		if d, ok := a.days[k]; ok && d.Done && !d.ArchivedAt.Before(graceBefore) {
			continue
		}
		seen[k] = AnalyticsArchiveCandidate{AccountID: e.accountID, EnvironmentID: e.environmentID, Day: k.day}
	}
	out := make([]AnalyticsArchiveCandidate, 0, len(seen))
	for _, c := range seen {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Day.Equal(out[j].Day) {
			return out[i].Day.Before(out[j].Day)
		}
		return out[i].EnvironmentID < out[j].EnvironmentID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// OldestAnalyticsEventBefore implements AnalyticsArchiveStore.
func (m *MemStore) OldestAnalyticsEventBefore(_ context.Context, before time.Time) (time.Time, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var oldest time.Time
	for _, e := range m.flagEventsLocked().analytics {
		if e.at.Before(before) && (oldest.IsZero() || e.at.Before(oldest)) {
			oldest = e.at
		}
	}
	return oldest, !oldest.IsZero(), nil
}

// AnalyticsArchiveDay implements AnalyticsArchiveStore.
func (m *MemStore) AnalyticsArchiveDay(_ context.Context, environmentID string, day time.Time) (AnalyticsArchivedDay, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.analyticsArchiveLocked().days[memArchiveDayKey{environmentID, AnalyticsDay(day)}]
	return d, ok, nil
}

// ClaimAnalyticsArchiveDay implements AnalyticsArchiveStore.
func (m *MemStore) ClaimAnalyticsArchiveDay(_ context.Context, d AnalyticsArchivedDay, claimID string, now, staleBefore time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.analyticsArchiveLocked()
	d.Day = AnalyticsDay(d.Day)
	k := memArchiveDayKey{d.EnvironmentID, d.Day}
	if cur, ok := a.days[k]; ok {
		if cur.Done || !a.claims[k].at.Before(staleBefore) {
			return false, nil
		}
	} else {
		d.Done, d.Parts, d.Events, d.Bytes = false, 0, 0, 0
		a.days[k] = d
	}
	a.claims[k] = memArchiveClaim{id: claimID, at: now}
	return true, nil
}

// CompleteAnalyticsArchiveDay implements AnalyticsArchiveStore.
func (m *MemStore) CompleteAnalyticsArchiveDay(_ context.Context, c AnalyticsArchiveCompletion) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.analyticsArchiveLocked()
	day := AnalyticsDay(c.Day)
	k := memArchiveDayKey{c.EnvironmentID, day}
	d, ok := a.days[k]
	if acct, found := m.accounts[d.AccountID]; !ok || !found || acct.DeletionRequestedAt != nil || d.Done || a.claims[k].id != c.ClaimID {
		return false, nil
	}
	d.Done, d.Parts, d.Events, d.Bytes, d.ArchivedAt = true, c.Parts, c.Events, c.Bytes, c.At.UTC()
	a.days[k] = d
	rows := map[string]AnalyticsDailyRow{}
	customers, subjects := map[string]map[string]bool{}, map[string]map[string]bool{}
	for _, e := range m.flagEventsLocked().analytics {
		if e.environmentID != c.EnvironmentID || !AnalyticsDay(e.at).Equal(day) {
			continue
		}
		r := rows[e.name]
		r.Day = day
		if customers[e.name] == nil {
			customers[e.name], subjects[e.name] = map[string]bool{}, map[string]bool{}
		}
		if e.customerID != "" {
			customers[e.name][e.customerID] = true
			r.Events, r.Values = r.Events+1, r.Values+e.value
		}
		if e.subjectHash != nil {
			subjects[e.name][string(e.subjectHash)] = true
			r.SubjectEvents, r.SubjectValues = r.SubjectEvents+1, r.SubjectValues+e.value
		}
		r.Customers, r.Subjects = int64(len(customers[e.name])), int64(len(subjects[e.name]))
		rows[e.name] = r
	}
	a.daily[k] = rows
	return true, nil
}

// DeleteAnalyticsEventsOfDay implements AnalyticsArchiveStore.
func (m *MemStore) DeleteAnalyticsEventsOfDay(_ context.Context, environmentID string, day time.Time, batch int) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	day = AnalyticsDay(day)
	kept := fe.analytics[:0]
	var deleted int64
	for _, e := range fe.analytics {
		if deleted < int64(batch) && e.environmentID == environmentID && AnalyticsDay(e.at).Equal(day) {
			deleted++
			continue
		}
		kept = append(kept, e)
	}
	fe.analytics = kept
	return deleted, nil
}

// AnalyticsArchiveDays implements AnalyticsArchiveStore.
func (m *MemStore) AnalyticsArchiveDays(_ context.Context, environmentID string, from, until, archivedBefore time.Time) ([]AnalyticsArchivedDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	from, until = AnalyticsDay(from), AnalyticsDay(until)
	out := []AnalyticsArchivedDay{}
	for k, d := range m.analyticsArchiveLocked().days {
		if d.Done && d.ArchivedAt.Before(archivedBefore) && k.environmentID == environmentID && !k.day.Before(from) && k.day.Before(until) {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day.Before(out[j].Day) })
	return out, nil
}

// AnalyticsDailySeries implements AnalyticsArchiveStore.
func (m *MemStore) AnalyticsDailySeries(_ context.Context, environmentID, name string, from, until time.Time) ([]AnalyticsDailyRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	from, until = AnalyticsDay(from), AnalyticsDay(until)
	out := []AnalyticsDailyRow{}
	for k, rows := range m.analyticsArchiveLocked().daily {
		if r, ok := rows[name]; ok && k.environmentID == environmentID && !k.day.Before(from) && k.day.Before(until) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day.Before(out[j].Day) })
	return out, nil
}

// ExpiredAnalyticsArchiveDays implements AnalyticsArchiveStore.
func (m *MemStore) ExpiredAnalyticsArchiveDays(_ context.Context, now time.Time, retentionDays map[string]int, coldPlans []string, limit int) ([]AnalyticsArchivedDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []AnalyticsArchivedDay{}
	for k, d := range m.analyticsArchiveLocked().days {
		acct, ok := m.accounts[d.AccountID]
		if !ok {
			continue
		}
		_, envOK := m.projectEnvironments[k.environmentID]
		plan := string(acct.Plan)
		cold := slices.Contains(coldPlans, plan)
		if !envOK || !cold || k.day.Before(AnalyticsDay(now.UTC().AddDate(0, 0, -retentionDays[plan]))) {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Day.Before(out[j].Day) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ForgetAnalyticsArchiveDay implements AnalyticsArchiveStore.
func (m *MemStore) ForgetAnalyticsArchiveDay(_ context.Context, environmentID string, day time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.analyticsArchiveLocked()
	k := memArchiveDayKey{environmentID, AnalyticsDay(day)}
	delete(a.days, k)
	delete(a.claims, k)
	delete(a.daily, k)
	return nil
}

var _ AnalyticsArchiveStore = (*MemStore)(nil)
