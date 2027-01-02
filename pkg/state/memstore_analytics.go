package state

import (
	"bytes"
	"context"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// MemStore keeps product analytics events in memory for apid tests
// (ADR 20261117084505). It has no request telemetry, so
// AnalyticsRequestsByFlag reports errMemStoreRequestTelemetry.

type memAnalyticsEvent struct {
	id                                   int64
	accountID, environmentID, customerID string
	subjectHash                          []byte
	name                                 string
	at                                   time.Time
	value                                int64
	properties, flags                    map[string]string
	source, importID                     string
}

// reportsOnly: browser and imported events never feed experiments or cohorts.
func (e memAnalyticsEvent) reportsOnly() bool {
	return e.source == AnalyticsSourceBrowser || e.source == AnalyticsSourceImport
}

func (e memAnalyticsEvent) unit(kind string) (AnalyticsUnitRef, bool) {
	if e.reportsOnly() && (kind == AnalyticsUnitExposureSubject || kind == AnalyticsUnitExposureCustomer) {
		return AnalyticsUnitRef{}, false
	}
	if subject, _ := analyticsSubjectUnit(kind); subject {
		return AnalyticsUnitRef{SubjectHash: e.subjectHash}, e.subjectHash != nil
	}
	return AnalyticsUnitRef{CustomerID: e.customerID}, e.customerID != ""
}

// unitEventsLocked returns events with each subject replaced by the user
// it links to when unit resolves links (ADR-20261220100138 §2), and with
// that user's profile added to the event's properties under
// AnalyticsProfilePrefix keys (§4), so matches and breakdowns read it.
func (m *MemStore) unitEventsLocked(events []memAnalyticsEvent, unit string) []memAnalyticsEvent {
	fe := m.flagEventsLocked()
	if _, resolve := analyticsSubjectUnit(unit); !resolve || len(fe.subjectLinks)+len(fe.subjectProfiles) == 0 {
		return events
	}
	out := make([]memAnalyticsEvent, len(events))
	for i, e := range events {
		if e.subjectHash != nil {
			e.subjectHash = m.resolvedSubjectLocked(e.environmentID, e.subjectHash)
			if p := fe.subjectProfiles[e.environmentID][hex.EncodeToString(e.subjectHash)]; p != nil && len(p.properties) > 0 {
				props := maps.Clone(e.properties)
				if props == nil {
					props = map[string]string{}
				}
				for k, v := range p.properties {
					props[AnalyticsProfilePrefix+k] = v
				}
				e.properties = props
			}
		}
		out[i] = e
	}
	return out
}

func (e memAnalyticsEvent) hasProperties(want map[string]string) bool {
	for k, v := range want {
		if value, found := e.properties[k]; !found || value != v {
			return false
		}
	}
	return true
}

func (e memAnalyticsEvent) matches(m AnalyticsMatch, ignoreRange bool) bool {
	return e.environmentID == m.EnvironmentID && e.name == m.Name && e.hasProperties(m.Properties) &&
		(ignoreRange || (!e.at.Before(m.From) && e.at.Before(m.Until)))
}

func (m *MemStore) memAddAnalyticsLocked(in FlagEventIngest, events []FlagConversionEvent) {
	fe := m.flagEventsLocked()
	if fe.propertyKeys == nil {
		fe.propertyKeys = map[string]map[string]bool{}
	}
	keys := fe.propertyKeys[in.Scope.EnvironmentID]
	if keys == nil {
		keys = map[string]bool{}
		fe.propertyKeys[in.Scope.EnvironmentID] = keys
	}
	for _, e := range events {
		for _, k := range slices.Sorted(maps.Keys(e.Properties)) {
			if !in.keepsAnonymous(e) && !keys[k] && len(keys) < in.MaxPropertyKeys {
				keys[k] = true
			}
		}
	}
	for _, e := range events {
		props := map[string]string{}
		for k, v := range e.Properties {
			if keys[k] {
				props[k] = v
			}
		}
		var subject []byte
		if e.Subject != "" {
			subject = AnalyticsSubjectHash(in.Scope.EnvironmentID, e.Subject)
		}
		flags := maps.Clone(e.Flags)
		if flags == nil {
			flags = map[string]string{}
		}
		fe.analyticsSeq++
		fe.analytics = append(fe.analytics, memAnalyticsEvent{id: fe.analyticsSeq, accountID: in.Scope.AccountID, environmentID: in.Scope.EnvironmentID,
			customerID: e.CustomerID, subjectHash: subject, name: e.Name, at: e.At.UTC(), value: e.Value, properties: props, flags: flags,
			source: in.analyticsSource(), importID: in.ImportID})
	}
}

func (m *MemStore) AnalyticsEventCatalog(_ context.Context, environmentID string, from, until time.Time) ([]api.InsightEventName, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	latest := map[string]time.Time{}
	for _, event := range m.flagEventsLocked().analytics {
		if event.environmentID == environmentID && !event.at.Before(from) && event.at.Before(until) && event.at.After(latest[event.name]) {
			latest[event.name] = event.at
		}
	}
	events := make([]api.InsightEventName, 0, len(latest))
	for name, at := range latest {
		events = append(events, api.InsightEventName{Name: name, LastSeen: at.UTC()})
	}
	slices.SortFunc(events, func(a, b api.InsightEventName) int {
		if order := b.LastSeen.Compare(a.LastSeen); order != 0 {
			return order
		}
		return strings.Compare(a.Name, b.Name)
	})
	return events, nil
}

// AnalyticsEventSeries implements AnalyticsStore.
func (m *MemStore) AnalyticsEventSeries(_ context.Context, q AnalyticsSeriesQuery) ([]AnalyticsSeriesRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return memAnalyticsSeries(q, m.unitEventsLocked(m.analyticsTrendEventsLocked(q.LiveCohortID), q.Unit)), nil
}

func (m *MemStore) analyticsTrendEventsLocked(cohortID string) []memAnalyticsEvent {
	events := m.flagEventsLocked()
	if cohortID == "" {
		return events.analytics
	}
	members := events.cohortMembers[cohortID]
	var selected []memAnalyticsEvent
	for _, event := range events.analytics {
		if _, found := slices.BinarySearch(members, event.customerID); found {
			selected = append(selected, event)
		}
	}
	return selected
}

func memAnalyticsSeries(q AnalyticsSeriesQuery, events []memAnalyticsEvent) []AnalyticsSeriesRow {
	type key struct {
		bucket    time.Time
		breakdown string
	}
	rows := map[key]*AnalyticsSeriesRow{}
	units := map[key]map[string]bool{}
	origin := q.bucketOrigin()
	for _, e := range events {
		u, ok := e.unit(q.Unit)
		if !ok || !e.matches(q.AnalyticsMatch, false) {
			continue
		}
		elapsed := e.at.Sub(origin)
		offset := elapsed.Truncate(q.Bucket)
		if offset > elapsed {
			offset -= q.Bucket // date_bin rounds down even before the origin.
		}
		start := origin.Add(offset).UTC()
		breakdown := ""
		switch q.ByKind {
		case "property":
			breakdown = valueOrNone(e.properties, q.ByKey)
		case "flag":
			breakdown = valueOrNone(e.flags, q.ByKey)
		case "profile":
			breakdown = valueOrNone(e.properties, AnalyticsProfilePrefix+q.ByKey)
		}
		k := key{start, breakdown}
		if rows[k] == nil {
			rows[k] = &AnalyticsSeriesRow{BucketStart: start, Breakdown: breakdown}
			units[k] = map[string]bool{}
		}
		rows[k].Events++
		rows[k].ValueSum += e.value
		units[k][u.Key()] = true
	}
	out := make([]AnalyticsSeriesRow, 0, len(rows))
	for k, r := range rows {
		r.Units = int64(len(units[k]))
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b AnalyticsSeriesRow) int {
		if c := a.BucketStart.Compare(b.BucketStart); c != 0 {
			return c
		}
		return compareStrings(a.Breakdown, b.Breakdown)
	})
	return out
}

func valueOrNone(m map[string]string, key string) string {
	if v, ok := m[key]; ok {
		return v
	}
	return "(none)"
}

// AnalyticsEntries implements AnalyticsStore.
func (m *MemStore) AnalyticsEntries(_ context.Context, match AnalyticsMatch, unit string, maxUnits int) ([]AnalyticsEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.analyticsEntriesLocked(match, unit, maxUnits, nil), nil
}

func (m *MemStore) analyticsEntriesLocked(match AnalyticsMatch, unit string, maxUnits int, members map[string]struct{}) []AnalyticsEntry {
	first := map[string]AnalyticsEntry{}
	for _, e := range m.unitEventsLocked(m.flagEventsLocked().analytics, unit) {
		if members != nil {
			_, member := members[e.customerID]
			_, exists := m.platformTenants[e.customerID]
			if !member || !exists {
				continue
			}
		}
		u, ok := e.unit(unit)
		if !ok || !e.matches(match, false) {
			continue
		}
		if cur, ok := first[u.Key()]; !ok || e.at.Before(cur.At) {
			first[u.Key()] = AnalyticsEntry{Unit: u, At: e.at, Properties: maps.Clone(e.properties), Flags: maps.Clone(e.flags)}
		}
	}
	out := slices.SortedFunc(maps.Values(first), func(a, b AnalyticsEntry) int { return compareStrings(a.Unit.Key(), b.Unit.Key()) })
	if len(out) > maxUnits {
		out = out[:maxUnits]
	}
	return out
}

// AnalyticsNextSteps implements AnalyticsStore.
func (m *MemStore) AnalyticsNextSteps(_ context.Context, match AnalyticsMatch, unit string, steps []AnalyticsStep) (map[string]time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	byKey := map[string]AnalyticsStep{}
	for _, st := range steps {
		byKey[st.Unit.Key()] = st
	}
	out := map[string]time.Time{}
	for _, e := range m.unitEventsLocked(m.flagEventsLocked().analytics, unit) {
		u, ok := e.unit(unit)
		if !ok || !e.matches(match, true) {
			continue
		}
		st, ok := byKey[u.Key()]
		if !ok || !e.at.After(st.After) || e.at.After(st.Deadline) {
			continue
		}
		if cur, ok := out[u.Key()]; !ok || e.at.Before(cur) {
			out[u.Key()] = e.at
		}
	}
	return out, nil
}

// AnalyticsUnitFlags implements AnalyticsStore.
func (m *MemStore) AnalyticsUnitFlags(_ context.Context, environmentID, unit, flag string, units []AnalyticsUnitRef, from, until time.Time) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	want := map[string]bool{}
	for _, u := range units {
		want[u.Key()] = true
	}
	out := map[string]string{}
	earliest := map[string]time.Time{}
	for _, e := range m.unitEventsLocked(m.flagEventsLocked().analytics, unit) {
		u, ok := e.unit(unit)
		v, has := e.flags[flag]
		if !ok || !has || e.environmentID != environmentID || !want[u.Key()] || e.at.Before(from) || !e.at.Before(until) {
			continue
		}
		if cur, ok := earliest[u.Key()]; !ok || e.at.Before(cur) {
			earliest[u.Key()], out[u.Key()] = e.at, v
		}
	}
	return out, nil
}

// AnalyticsReturns implements AnalyticsStore.
func (m *MemStore) AnalyticsReturns(_ context.Context, match AnalyticsMatch, unit string, units []AnalyticsCohortUnit, period time.Duration, periods int) ([]AnalyticsReturnRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type key struct {
		cohort    time.Time
		breakdown string
		period    int
	}
	seen := map[key]map[string]bool{}
	events := m.unitEventsLocked(m.flagEventsLocked().analytics, unit)
	subjectUnit, _ := analyticsSubjectUnit(unit)
	for _, cu := range units {
		for _, e := range events {
			u, ok := e.unit(unit)
			if !ok || u.Key() != cu.Unit.Key() || !e.matches(match, true) || !e.at.After(cu.FirstAt) {
				continue
			}
			if subjectUnit && !bytes.Equal(u.SubjectHash, cu.Unit.SubjectHash) {
				continue
			}
			k := int(e.at.Sub(cu.Cohort) / period)
			if k < 1 || k > periods {
				continue
			}
			kk := key{cu.Cohort, cu.Breakdown, k}
			if seen[kk] == nil {
				seen[kk] = map[string]bool{}
			}
			seen[kk][cu.Unit.Key()] = true
		}
	}
	out := make([]AnalyticsReturnRow, 0, len(seen))
	for k, set := range seen {
		out = append(out, AnalyticsReturnRow{Cohort: k.cohort, Breakdown: k.breakdown, Period: k.period, Units: int64(len(set))})
	}
	slices.SortFunc(out, func(a, b AnalyticsReturnRow) int {
		if c := a.Cohort.Compare(b.Cohort); c != 0 {
			return c
		}
		if c := compareStrings(a.Breakdown, b.Breakdown); c != 0 {
			return c
		}
		return a.Period - b.Period
	})
	return out, nil
}

// AnalyticsRequestsByFlag reads request telemetry, which MemStore does not
// keep (ADR-127): like the other telemetry readers it returns
// errMemStoreRequestTelemetry, and the query is tested against Postgres.
func (m *MemStore) AnalyticsRequestsByFlag(context.Context, AnalyticsRequestsQuery) ([]AnalyticsRequestRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// SweepAnalyticsEvents implements AnalyticsStore.
func (m *MemStore) SweepAnalyticsEvents(_ context.Context, now time.Time, retentionDays map[string]int, _, _ int) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fe := m.flagEventsLocked()
	kept := fe.analytics[:0]
	var deleted int64
	for _, e := range fe.analytics {
		acct, ok := m.accounts[e.accountID]
		days, known := retentionDays[string(acct.Plan)]
		if !ok || !known || e.at.Before(now.UTC().AddDate(0, 0, -days)) {
			deleted++
			continue
		}
		kept = append(kept, e)
	}
	fe.analytics = kept
	return deleted, nil
}

// RegisterAnalyticsNames implements AnalyticsNameStore.
func (m *MemStore) RegisterAnalyticsNames(_ context.Context, in AnalyticsNameRegistration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fe, env := m.flagEventsLocked(), in.Scope.EnvironmentID
	names, ok := withNames(fe.names[env], in.Events, in.MaxNames)
	if !ok {
		return ErrAnalyticsEventNameLimit
	}
	keys, ok := withNames(fe.propertyKeys[env], in.Properties, in.MaxPropertyKeys)
	if !ok {
		return ErrAnalyticsPropertyKeyLimit
	}
	if fe.propertyKeys == nil {
		fe.propertyKeys = map[string]map[string]bool{}
	}
	fe.names[env], fe.propertyKeys[env] = names, keys
	for _, name := range in.Events {
		delete(m.analyticsImportsLocked().names[env], name)
	}
	return nil
}

// withNames returns set with add, or false when a new name exceeds limit.
func withNames(set map[string]bool, add []string, limit int) (map[string]bool, bool) {
	out := maps.Clone(set)
	if out == nil {
		out = map[string]bool{}
	}
	for _, name := range add {
		if !out[name] && len(out) >= limit {
			return nil, false
		}
		out[name] = true
	}
	return out, true
}
