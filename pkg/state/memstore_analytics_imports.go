package state

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
)

// Event history imports in MemStore (ADR-20270101182500).

type memAnalyticsImports struct {
	byID  map[string]*AnalyticsImport
	usage map[string]int64 // account|month
	// months is what each import took, by usage key; names are the event
	// names only imports added, by environment.
	months map[string]map[string]int64
	names  map[string]map[string]bool
}

func (m *MemStore) analyticsImportsLocked() *memAnalyticsImports {
	fe := m.flagEventsLocked()
	if fe.imports == nil {
		fe.imports = &memAnalyticsImports{byID: map[string]*AnalyticsImport{}, usage: map[string]int64{},
			months: map[string]map[string]int64{}, names: map[string]map[string]bool{}}
	}
	return fe.imports
}

func memAnalyticsImportUsageKey(accountID string, t time.Time) string {
	return accountID + "|" + analyticsImportMonth(t).Format("2006-01")
}

// StartAnalyticsImport implements AnalyticsImportStore.
func (m *MemStore) StartAnalyticsImport(_ context.Context, in AnalyticsImportStart) (AnalyticsImport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	imports, held := m.analyticsImportsLocked(), 0
	for id, i := range imports.byID {
		if i.EnvironmentID != in.Scope.EnvironmentID {
			continue
		}
		if i.CreatedAt.Before(in.ForgetBefore) {
			delete(imports.byID, id)
			continue
		}
		if i.Fingerprint == in.Fingerprint {
			return i.resumable(in)
		}
		held++
	}
	if held >= in.MaxImports {
		return AnalyticsImport{}, ErrAnalyticsImportLimit
	}
	i := &AnalyticsImport{ID: uuid.NewString(), AccountID: in.Scope.AccountID, EnvironmentID: in.Scope.EnvironmentID, Fingerprint: in.Fingerprint,
		Settings: in.Settings, Name: in.Name, Status: AnalyticsImportRunning, From: in.From.UTC(), Until: in.Until.UTC(), CreatedAt: in.Now.UTC()}
	imports.byID[i.ID] = i
	return *i, nil
}

// ListAnalyticsImports implements AnalyticsImportStore.
func (m *MemStore) ListAnalyticsImports(_ context.Context, environmentID string) ([]AnalyticsImport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []AnalyticsImport{}
	for _, i := range m.analyticsImportsLocked().byID {
		if i.EnvironmentID == environmentID {
			out = append(out, *i)
		}
	}
	slices.SortFunc(out, func(a, b AnalyticsImport) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

// AnalyticsImportUsage implements AnalyticsImportStore.
func (m *MemStore) AnalyticsImportUsage(_ context.Context, accountID string, now time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.analyticsImportsLocked().usage[memAnalyticsImportUsageKey(accountID, now)], nil
}

// AnalyticsRegisteredNames implements AnalyticsImportStore.
func (m *MemStore) AnalyticsRegisteredNames(_ context.Context, environmentID string) (events, properties []string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	return slices.Sorted(maps.Keys(fe.names[environmentID])), slices.Sorted(maps.Keys(fe.propertyKeys[environmentID])), nil
}

// memNoteImportedNamesLocked remembers the names a batch added to those the
// environment held before it.
func (m *MemStore) memNoteImportedNamesLocked(environmentID string, before map[string]bool) {
	imported := m.analyticsImportsLocked().names
	for name := range m.flagEventsLocked().names[environmentID] {
		if before[name] {
			continue
		}
		if imported[environmentID] == nil {
			imported[environmentID] = map[string]bool{}
		}
		imported[environmentID][name] = true
	}
}

// memFreeImportedNamesLocked forgets names only imports added once nothing
// holds an event of theirs.
func (m *MemStore) memFreeImportedNamesLocked(environmentID string) {
	fe := m.flagEventsLocked()
	used := map[string]bool{}
	for _, e := range fe.analytics {
		used[e.name] = used[e.name] || e.environmentID == environmentID
	}
	for k := range fe.daily {
		used[k.name] = used[k.name] || k.environment == environmentID
	}
	imported := m.analyticsImportsLocked().names[environmentID]
	for name := range imported {
		if !used[name] {
			delete(imported, name)
			delete(fe.names[environmentID], name)
		}
	}
}

// AddAnalyticsImportBatch implements AnalyticsImportStore.
func (m *MemStore) AddAnalyticsImportBatch(_ context.Context, in AnalyticsImportBatch) (AnalyticsImportBatchResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	imports := m.analyticsImportsLocked()
	i := imports.byID[in.ImportID]
	if i == nil || i.EnvironmentID != in.Scope.EnvironmentID {
		return AnalyticsImportBatchResult{}, ErrNotFound
	}
	if replayed, err := i.next(in.Seq); err != nil {
		return AnalyticsImportBatchResult{}, err
	} else if replayed {
		return AnalyticsImportBatchResult{Import: *i, Replayed: true}, nil
	}
	var res FlagEventIngestResult
	ingest, before := in.ingest(), maps.Clone(m.flagEventsLocked().names[in.Scope.EnvironmentID])
	events := m.memNamedEventsLocked(ingest, m.memTenantEventsLocked(ingest, &res), &res)
	key := memAnalyticsImportUsageKey(in.Scope.AccountID, in.Now)
	if len(events) > 0 && imports.usage[key]+int64(len(events)) > in.Quota {
		return AnalyticsImportBatchResult{}, ErrAnalyticsImportQuota
	}
	m.memNoteImportedNamesLocked(in.Scope.EnvironmentID, before)
	imports.usage[key] += int64(len(events))
	if imports.months[i.ID] == nil {
		imports.months[i.ID] = map[string]int64{}
	}
	imports.months[i.ID][key] += int64(len(events))
	m.memAddAnalyticsLocked(ingest, events)
	i.NextSeq++
	i.Accepted += int64(len(events))
	i.Dropped += int64(in.Invalid + res.DroppedUnknownCustomer + res.DroppedNameLimit)
	if in.Last {
		now := in.Now.UTC()
		i.Status, i.CompletedAt = AnalyticsImportComplete, &now
	}
	return AnalyticsImportBatchResult{Import: *i, Accepted: len(events), DroppedUnknownCustomer: res.DroppedUnknownCustomer, DroppedNameLimit: res.DroppedNameLimit}, nil
}

// DeleteAnalyticsImport implements AnalyticsImportStore.
func (m *MemStore) DeleteAnalyticsImport(_ context.Context, environmentID, id string, batch int) (int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	imports := m.analyticsImportsLocked()
	i := imports.byID[id]
	if i == nil || i.EnvironmentID != environmentID {
		return 0, false, ErrNotFound
	}
	i.Status = AnalyticsImportDeleting
	deleted, fe := 0, m.flagEventsLocked()
	fe.analytics = slices.DeleteFunc(fe.analytics, func(e memAnalyticsEvent) bool {
		if e.importID != id || deleted == batch {
			return false
		}
		deleted++
		return true
	})
	if deleted == batch {
		return int64(deleted), false, nil
	}
	for key, n := range imports.months[id] {
		imports.usage[key] = max(imports.usage[key]-n, 0)
	}
	m.memFreeImportedNamesLocked(environmentID)
	delete(imports.months, id)
	delete(imports.byID, id)
	return int64(deleted), true, nil
}
