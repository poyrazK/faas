package state

import (
	"github.com/onebox-faas/faas/pkg/flags"

	"context"
	"time"
)

// memFlagEvents mirrors flag_event_usage, flag_event_names and
// flag_conversion_daily for MemStore (ADR 20261115163113).
type memFlagEvents struct {
	usage map[string][3]int64        // account|month -> accepted, dropped, accepted anonymous
	names map[string]map[string]bool // environment -> names
	daily map[flagConversionKeyMem]*FlagConversionDay
	// experiments by ID, and units by experiment ID then customer.
	experiments map[string]*FlagExperiment
	units       map[string]map[string]*memFlagExperimentUnit
	// latency histograms by experiment, variant and bucket.
	latency map[string]map[string]map[int]int64
	// analytics events and property keys by environment (ADR 20261117084505).
	analytics    []memAnalyticsEvent
	analyticsSeq int64
	propertyKeys map[string]map[string]bool
	// subjectLinks by environment, then anonymous hash (hex)
	// (ADR-20261220100138 §1).
	subjectLinks map[string]map[string]memSubjectLink
	// subjectProfiles by environment, then subject hash (hex), and the
	// environment's profile keys (ADR-20261220100138 §4).
	subjectProfiles map[string]map[string]*memSubjectProfile
	profileKeys     map[string]map[string]bool
	// cohorts by ID and their members (ADR 20261119102741 §3).
	cohorts             map[string]*AnalyticsCohort
	cohortMembers       map[string][]string
	savedAccountCohorts map[string]memSavedAccountCohort
	recoveryCloseouts   map[recoveryCloseoutKey]*memReleaseRecoveryCloseout
	retentionCaptures   map[releaseRetentionCaptureKey]*memReleaseRetentionCapture
	// rolloutArms are test-set metric-driven rollout arms by flag NUL rule.
	rolloutArms map[string][2]flags.Arm
	// Event sources and export (ADR 20261205221000).
	sources *memAnalyticsSources
	// archive is the analytics cold tier (ADR 20261208165344).
	archive *memAnalyticsArchive
	// imports are event history imports (ADR-20270101182500).
	imports *memAnalyticsImports
}

type flagConversionKeyMem struct {
	environment, name, customer string
	day                         time.Time
}

// FlagConversionDay is one folded flag_conversion_daily row.
type FlagConversionDay struct {
	AccountID, EnvironmentID, EventName, CustomerID string
	Day                                             time.Time
	Count, ValueSum                                 int64
	FirstAt, LastAt                                 time.Time
}

func (m *MemStore) flagEventsLocked() *memFlagEvents {
	if m.flagEvents == nil {
		m.flagEvents = &memFlagEvents{usage: map[string][3]int64{}, names: map[string]map[string]bool{}, daily: map[flagConversionKeyMem]*FlagConversionDay{}}
	}
	return m.flagEvents
}

func (m *MemStore) memTenantEventsLocked(in FlagEventIngest, res *FlagEventIngestResult) []FlagConversionEvent {
	kept := make([]FlagConversionEvent, 0, len(in.Events))
	for _, e := range in.Events {
		if in.keepsAnonymous(e) {
			kept = append(kept, e)
			continue
		}
		t, ok := m.platformTenants[e.CustomerID]
		if !ok || t.AccountID != in.Scope.AccountID || t.Status != "active" {
			if e, ok := in.withoutCustomer(e); ok {
				kept = append(kept, e)
				continue
			}
			res.DroppedUnknownCustomer++
			continue
		}
		kept = append(kept, e)
	}
	return kept
}

func (m *MemStore) memNamedEventsLocked(in FlagEventIngest, kept []FlagConversionEvent, res *FlagEventIngestResult) []FlagConversionEvent {
	fe := m.flagEventsLocked()
	names := fe.names[in.Scope.EnvironmentID]
	if names == nil {
		names = map[string]bool{}
		fe.names[in.Scope.EnvironmentID] = names
	}
	for _, e := range kept {
		if !in.keepsAnonymous(e) && !names[e.Name] && len(names) < in.MaxNames {
			names[e.Name] = true
		}
	}
	named := kept[:0:0]
	for _, e := range kept {
		if names[e.Name] {
			named = append(named, e)
			continue
		}
		res.DroppedNameLimit++
	}
	return named
}

// IngestFlagEvents implements FlagEventStore.
func (m *MemStore) IngestFlagEvents(_ context.Context, in FlagEventIngest) (FlagEventIngestResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	var res FlagEventIngestResult
	named := m.memNamedEventsLocked(in, m.memTenantEventsLocked(in, &res), &res)
	now := in.Now.UTC()
	usageKey := in.Scope.AccountID + "|" + time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Format("2006-01")
	usage := fe.usage[usageKey]
	granted, anonymous := in.withinQuota(named, usage[0], usage[2])
	res.DroppedQuota = len(named) - len(granted)
	usage[0] += int64(len(granted))
	usage[1] += int64(res.DroppedQuota)
	usage[2] += anonymous
	fe.usage[usageKey] = usage
	res.MonthAccepted, res.MonthDropped = usage[0], usage[1]
	res.Accepted = len(granted)
	for _, e := range granted {
		if !in.foldsConversions() {
			break
		}
		at := e.At.UTC()
		k := flagConversionKeyMem{environment: in.Scope.EnvironmentID, name: e.Name, customer: e.CustomerID, day: time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)}
		row := fe.daily[k]
		if row == nil {
			row = &FlagConversionDay{AccountID: in.Scope.AccountID, EnvironmentID: k.environment, EventName: k.name, CustomerID: k.customer, Day: k.day, FirstAt: at, LastAt: at}
			fe.daily[k] = row
		}
		row.Count++
		row.ValueSum += e.Value
		if at.Before(row.FirstAt) {
			row.FirstAt = at
		}
		if at.After(row.LastAt) {
			row.LastAt = at
		}
	}
	if in.Analytics {
		m.memAddAnalyticsLocked(in, granted)
	}
	return res, nil
}

// SweepFlagConversions implements FlagEventStore.
func (m *MemStore) SweepFlagConversions(_ context.Context, now time.Time, retentionDays func(plan string) int, _ int) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	var deleted int64
	for k, row := range fe.daily {
		acct, ok := m.accounts[row.AccountID]
		if !ok {
			continue
		}
		if row.Day.Before(today.AddDate(0, 0, -retentionDays(string(acct.Plan)))) {
			delete(fe.daily, k)
			deleted++
		}
	}
	return deleted, nil
}
