package state

import (
	"bytes"
	"context"
	"encoding/hex"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// MemStore keeps ingest keys, analytics settings and export destinations in
// memory for apid tests (ADR 20261205221000). It has no request telemetry,
// so RequestTelemetryForAnalytics returns nothing.

type memAnalyticsSources struct {
	keys     map[string]*memIngestKey
	settings map[string]AnalyticsSettings
	exports  map[string]*AnalyticsExportDestination
	// cursors is each environment's request fold cursor.
	cursors map[string]memRequestCursor
}

type memRequestCursor struct {
	at time.Time
	id string
}

type memIngestKey struct {
	AnalyticsIngestKey
	hash    []byte
	revoked bool
}

var _ AnalyticsSourceStore = (*MemStore)(nil)

func (m *MemStore) analyticsSourcesLocked() *memAnalyticsSources {
	fe := m.flagEventsLocked()
	if fe.sources == nil {
		fe.sources = &memAnalyticsSources{keys: map[string]*memIngestKey{}, settings: map[string]AnalyticsSettings{},
			exports: map[string]*AnalyticsExportDestination{}, cursors: map[string]memRequestCursor{}}
	}
	return fe.sources
}

// CreateAnalyticsIngestKey implements AnalyticsSourceStore.
func (m *MemStore) CreateAnalyticsIngestKey(_ context.Context, in AnalyticsIngestKeyCreate) (AnalyticsIngestKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.analyticsSourcesLocked()
	active := 0
	for _, k := range src.keys {
		if k.EnvironmentID == in.Scope.EnvironmentID && !k.revoked {
			active++
		}
	}
	if active >= in.MaxKeys {
		return AnalyticsIngestKey{}, ErrAnalyticsIngestKeyLimit
	}
	origins := slices.Clone(in.AllowedOrigins)
	if origins == nil {
		origins = []string{}
	}
	k := &memIngestKey{AnalyticsIngestKey: AnalyticsIngestKey{ID: uuid.NewString(), AccountID: in.Scope.AccountID, ProjectID: in.Scope.ProjectID,
		EnvironmentID: in.Scope.EnvironmentID, Kind: in.Kind, Name: in.Name, KeyPrefix: in.KeyPrefix, AllowedOrigins: origins,
		CreatedBy: in.CreatedBy, CreatedAt: time.Now().UTC()}, hash: slices.Clone(in.KeyHash)}
	src.keys[k.ID] = k
	return k.AnalyticsIngestKey, nil
}

// ListAnalyticsIngestKeys implements AnalyticsSourceStore.
func (m *MemStore) ListAnalyticsIngestKeys(_ context.Context, environmentID string) ([]AnalyticsIngestKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []AnalyticsIngestKey{}
	for _, k := range m.analyticsSourcesLocked().keys {
		if k.EnvironmentID == environmentID && !k.revoked {
			out = append(out, k.AnalyticsIngestKey)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// RevokeAnalyticsIngestKey implements AnalyticsSourceStore.
func (m *MemStore) RevokeAnalyticsIngestKey(_ context.Context, environmentID, id string, _ time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.analyticsSourcesLocked().keys[id]
	if !ok || k.EnvironmentID != environmentID || k.revoked {
		return false, nil
	}
	k.revoked = true
	return true, nil
}

// AnalyticsIngestKeyByHash implements AnalyticsSourceStore.
func (m *MemStore) AnalyticsIngestKeyByHash(_ context.Context, hash []byte) (AnalyticsIngestKey, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.analyticsSourcesLocked().keys {
		if !k.revoked && bytes.Equal(k.hash, hash) {
			return k.AnalyticsIngestKey, nil
		}
	}
	return AnalyticsIngestKey{}, ErrNotFound
}

// TouchAnalyticsIngestKey implements AnalyticsSourceStore.
func (m *MemStore) TouchAnalyticsIngestKey(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k, ok := m.analyticsSourcesLocked().keys[id]; ok {
		t := at.UTC()
		k.LastUsedAt = &t
	}
	return nil
}

// PlatformTenantIDsByExternalRef implements AnalyticsSourceStore.
func (m *MemStore) PlatformTenantIDsByExternalRef(_ context.Context, accountID string, refs []string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for _, t := range m.platformTenants {
		if t.AccountID == accountID && t.Status == "active" && slices.Contains(refs, t.ExternalRef) {
			out[t.ExternalRef] = t.ID
		}
	}
	return out, nil
}

// AnalyticsSettings implements AnalyticsSourceStore.
func (m *MemStore) AnalyticsSettings(_ context.Context, environmentID string) (AnalyticsSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.analyticsSourcesLocked().settings[environmentID]
	if !ok {
		return AnalyticsSettings{EnvironmentID: environmentID}, nil
	}
	return s, nil
}

// SetAnalyticsRequestEvents implements AnalyticsSourceStore.
func (m *MemStore) SetAnalyticsRequestEvents(_ context.Context, scope FeatureFlagScope, on bool, now time.Time) (AnalyticsSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := AnalyticsSettings{EnvironmentID: scope.EnvironmentID, RequestEvents: on, UpdatedAt: now.UTC()}
	src := m.analyticsSourcesLocked()
	if on && !src.settings[scope.EnvironmentID].RequestEvents {
		// Turning request events on starts the fold now, as in Postgres.
		src.cursors[scope.EnvironmentID] = memRequestCursor{at: now.UTC(), id: analyticsCursorZeroID}
	}
	src.settings[scope.EnvironmentID] = s
	return s, nil
}

// AnalyticsRequestFolds implements AnalyticsSourceStore.
func (m *MemStore) AnalyticsRequestFolds(context.Context) ([]AnalyticsRequestFold, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []AnalyticsRequestFold{}
	for _, id := range slices.Sorted(maps.Keys(m.analyticsSourcesLocked().settings)) {
		s := m.analyticsSourcesLocked().settings[id]
		env, ok := m.projectEnvironments[id]
		if !s.RequestEvents || !ok {
			continue
		}
		out = append(out, AnalyticsRequestFold{Scope: FeatureFlagScope{AccountID: env.AccountID, ProjectID: env.ProjectID, EnvironmentID: id},
			EnvironmentSlug: env.Slug, CursorAt: m.analyticsSourcesLocked().cursors[id].at, CursorID: m.analyticsSourcesLocked().cursors[id].id})
	}
	return out, nil
}

// RequestTelemetryForAnalytics implements AnalyticsSourceStore.
// MemStore keeps no request telemetry, so it reports
// errMemStoreRequestTelemetry; the query is tested against Postgres.
func (m *MemStore) RequestTelemetryForAnalytics(context.Context, AnalyticsRequestFold, time.Time, int) ([]AnalyticsTelemetryRow, error) {
	return nil, errMemStoreRequestTelemetry
}

// AdvanceAnalyticsRequestCursor implements AnalyticsSourceStore.
func (m *MemStore) AdvanceAnalyticsRequestCursor(_ context.Context, environmentID string, at time.Time, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.analyticsSourcesLocked().cursors[environmentID] = memRequestCursor{at: at.UTC(), id: id}
	return nil
}

// ExportAnalyticsEvents implements AnalyticsSourceStore.
func (m *MemStore) ExportAnalyticsEvents(_ context.Context, q AnalyticsExportQuery) ([]AnalyticsExportRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []AnalyticsExportRow{}
	for _, e := range m.flagEventsLocked().analytics {
		if len(out) >= q.Limit {
			break
		}
		if e.environmentID != q.EnvironmentID || e.id <= q.AfterID || e.at.Before(q.From) || !e.at.Before(q.Until) || (q.Name != "" && e.name != q.Name) {
			continue
		}
		row := AnalyticsExportRow{ID: e.id, Name: e.name, At: e.at, CustomerID: e.customerID, Value: e.value,
			Properties: maps.Clone(e.properties), Flags: maps.Clone(e.flags), Source: e.source}
		if row.Source == "" {
			row.Source = AnalyticsSourceApp
		}
		if e.subjectHash != nil {
			row.SubjectHash = hex.EncodeToString(e.subjectHash)
		}
		out = append(out, row)
	}
	return out, nil
}

func cloneExportDestination(d *AnalyticsExportDestination) AnalyticsExportDestination {
	c := *d
	c.Config = maps.Clone(d.Config)
	c.SecretSealed = slices.Clone(d.SecretSealed)
	return c
}

// CreateAnalyticsExportDestination implements AnalyticsSourceStore.
func (m *MemStore) CreateAnalyticsExportDestination(_ context.Context, in AnalyticsExportDestinationCreate) (AnalyticsExportDestination, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.analyticsSourcesLocked()
	count := 0
	for _, d := range src.exports {
		if d.EnvironmentID != in.Scope.EnvironmentID {
			continue
		}
		if d.Name == in.Name {
			return AnalyticsExportDestination{}, ErrAnalyticsExportDestinationExists
		}
		count++
	}
	if count >= in.MaxDestinations {
		return AnalyticsExportDestination{}, ErrAnalyticsExportDestinationLimit
	}
	var cursor int64
	for _, e := range m.flagEventsLocked().analytics {
		if e.environmentID == in.Scope.EnvironmentID && e.id > cursor {
			cursor = e.id
		}
	}
	now := time.Now().UTC()
	d := &AnalyticsExportDestination{ID: uuid.NewString(), AccountID: in.Scope.AccountID, ProjectID: in.Scope.ProjectID,
		EnvironmentID: in.Scope.EnvironmentID, Kind: in.Kind, Name: in.Name, Config: maps.Clone(in.Config),
		SecretSealed: slices.Clone(in.SecretSealed), Enabled: true, ExportedThroughDay: in.ExportedThroughDay,
		CursorEventID: cursor, NextAttemptAt: now, CreatedAt: now}
	src.exports[d.ID] = d
	return cloneExportDestination(d), nil
}

// ListAnalyticsExportDestinations implements AnalyticsSourceStore.
func (m *MemStore) ListAnalyticsExportDestinations(_ context.Context, environmentID string) ([]AnalyticsExportDestination, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []AnalyticsExportDestination{}
	for _, d := range m.analyticsSourcesLocked().exports {
		if d.EnvironmentID == environmentID {
			out = append(out, cloneExportDestination(d))
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.Compare(out[i].Name, out[j].Name) < 0 })
	return out, nil
}

// DeleteAnalyticsExportDestination implements AnalyticsSourceStore.
func (m *MemStore) DeleteAnalyticsExportDestination(_ context.Context, environmentID, name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.analyticsSourcesLocked()
	for id, d := range src.exports {
		if d.EnvironmentID == environmentID && d.Name == name {
			delete(src.exports, id)
			return true, nil
		}
	}
	return false, nil
}

// ClaimAnalyticsExportDestinations implements AnalyticsSourceStore. The
// MemStore has a single consumer, so it does not lease.
func (m *MemStore) ClaimAnalyticsExportDestinations(_ context.Context, now time.Time, _ time.Duration, limit int) ([]AnalyticsExportDestination, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []AnalyticsExportDestination{}
	for _, d := range m.analyticsSourcesLocked().exports {
		if len(out) < limit && d.Enabled && !d.NextAttemptAt.After(now) {
			out = append(out, cloneExportDestination(d))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NextAttemptAt.Before(out[j].NextAttemptAt) })
	return out, nil
}

// SettleAnalyticsExportDestination implements AnalyticsSourceStore.
func (m *MemStore) SettleAnalyticsExportDestination(_ context.Context, in AnalyticsExportSettle) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.analyticsSourcesLocked().exports[in.ID]
	if !ok {
		return nil
	}
	d.NextAttemptAt = in.NextAttemptAt.UTC()
	d.CursorEventID = max(d.CursorEventID, in.CursorEventID)
	if in.ExportedThroughDay != nil && (d.ExportedThroughDay == nil || in.ExportedThroughDay.After(*d.ExportedThroughDay)) {
		t := in.ExportedThroughDay.UTC()
		d.ExportedThroughDay = &t
	}
	if in.Succeeded {
		t := in.Now.UTC()
		d.LastSuccessAt = &t
	}
	d.LastError = truncateExportError(in.LastError)
	return nil
}
