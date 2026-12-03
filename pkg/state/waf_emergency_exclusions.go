package state

// ADR-20261202210153 decision 6: an app's exclusions of Gregale WAF
// emergency rules (GM-NNNN). apid writes them; gateways read them with the
// app and drop the app from their cache on app_changed.

import (
	"context"
	"errors"
	"sort"
	"time"
)

// AppWAFEmergencyExclusion is one emergency rule an app's owner excluded.
type AppWAFEmergencyExclusion struct {
	AppID     string
	RuleID    string
	CreatedBy string
	CreatedAt time.Time
}

// ErrWAFEmergencyExclusionLimit is returned when an app already excludes
// the most rules it may.
var ErrWAFEmergencyExclusionLimit = errors.New("state: app WAF emergency exclusion limit reached")

// WAFEmergencyExclusionReader reads apps' emergency rule exclusions. The
// gateway's host resolution needs only this, from the store or from the
// public host policy snapshot (ADR-570).
type WAFEmergencyExclusionReader interface {
	// ListAppWAFEmergencyExclusions returns the app's exclusions by rule id.
	ListAppWAFEmergencyExclusions(ctx context.Context, appID string) ([]AppWAFEmergencyExclusion, error)
}

// WAFEmergencyExclusionStore keeps apps' emergency rule exclusions.
type WAFEmergencyExclusionStore interface {
	WAFEmergencyExclusionReader
	// AddAppWAFEmergencyExclusion excludes ruleID for the app; added is
	// false when it already was. At most max exclusions per app
	// (ErrWAFEmergencyExclusionLimit); ErrNotFound for an unknown app.
	AddAppWAFEmergencyExclusion(ctx context.Context, appID, ruleID, createdBy string, max int) (added bool, err error)
	// RemoveAppWAFEmergencyExclusion reports whether there was one.
	RemoveAppWAFEmergencyExclusion(ctx context.Context, appID, ruleID string) (bool, error)
}

var _ WAFEmergencyExclusionStore = (*MemStore)(nil)

func (m *MemStore) ListAppWAFEmergencyExclusions(_ context.Context, appID string) ([]AppWAFEmergencyExclusion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AppWAFEmergencyExclusion, 0, len(m.wafEmergencyExclusions[appID]))
	for _, e := range m.wafEmergencyExclusions[appID] {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RuleID < out[j].RuleID })
	return out, nil
}

func (m *MemStore) AddAppWAFEmergencyExclusion(_ context.Context, appID, ruleID, createdBy string, max int) (bool, error) {
	if appID == "" || ruleID == "" || max < 1 {
		return false, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.apps[appID]; !ok {
		return false, ErrNotFound
	}
	rules := m.wafEmergencyExclusions[appID]
	if _, ok := rules[ruleID]; ok {
		return false, nil
	}
	if len(rules) >= max {
		return false, ErrWAFEmergencyExclusionLimit
	}
	if m.wafEmergencyExclusions == nil {
		m.wafEmergencyExclusions = map[string]map[string]AppWAFEmergencyExclusion{}
	}
	if rules == nil {
		rules = map[string]AppWAFEmergencyExclusion{}
		m.wafEmergencyExclusions[appID] = rules
	}
	rules[ruleID] = AppWAFEmergencyExclusion{AppID: appID, RuleID: ruleID, CreatedBy: createdBy, CreatedAt: time.Now().UTC()}
	return true, nil
}

func (m *MemStore) RemoveAppWAFEmergencyExclusion(_ context.Context, appID, ruleID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.wafEmergencyExclusions[appID][ruleID]; !ok {
		return false, nil
	}
	delete(m.wafEmergencyExclusions[appID], ruleID)
	return true, nil
}
