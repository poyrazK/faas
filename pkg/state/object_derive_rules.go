package state

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ObjectDeriveRule renders a missing object of a public bucket through its
// app (ADR-20261207225454). The public edge reads the rules of a bucket only
// after the provider answers 404, so they add nothing to a served read.
type ObjectDeriveRule struct {
	ID        string
	AccountID string
	AppID     string
	BucketID  string
	Name      string
	Pattern   string
	Route     string
	Source    string
	Values    map[string][]string
	MaxBytes  int64
	ManagedBy string
	Enabled   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// API projects the rule for the API and the edge.
func (r ObjectDeriveRule) API() api.ObjectDeriveRule {
	enabled := r.Enabled
	return api.ObjectDeriveRule{Name: r.Name, Pattern: r.Pattern, Route: r.Route, Source: r.Source, Values: cloneDeriveValues(r.Values), MaxBytes: r.MaxBytes, Enabled: &enabled, ManagedBy: r.ManagedBy}
}

// ErrObjectDeriveRuleClash is a replacement naming a rule the other owner
// (the API or a manifest) set on the bucket.
var ErrObjectDeriveRuleClash = errors.New("state: derive rule name is set by another owner")

// ObjectDeriveRuleReader is what the public edge reads.
type ObjectDeriveRuleReader interface {
	ListObjectDeriveRules(ctx context.Context, accountID, appID, bucketID string) ([]ObjectDeriveRule, error)
}

// ObjectDeriveRuleStore keeps derive rules. ReplaceObjectDeriveRules
// replaces the rules managedBy set on the bucket with rules, keeps the other
// owner's, and returns the bucket's whole set. A name the other owner holds
// is ErrObjectDeriveRuleClash; more than api.MaxObjectDeriveRulesPerBucket
// rules in all is ErrConflict.
type ObjectDeriveRuleStore interface {
	ObjectDeriveRuleReader
	ReplaceObjectDeriveRules(ctx context.Context, accountID, appID, bucketID, managedBy string, rules []ObjectDeriveRule) ([]ObjectDeriveRule, error)
	DeleteObjectDeriveRule(ctx context.Context, accountID, appID, bucketID, name string) error
}

// ObjectDeriveReceiptReader lists the keys a rule's renders stored, newest
// first, from their write receipts (subject ObjectDeriveSubject(rule ID)).
type ObjectDeriveReceiptReader interface {
	ListObjectDeriveReceiptKeys(ctx context.Context, accountID, bucketID, subject string, limit int) ([]string, error)
}

// ObjectDeriveSubject is the write-receipt subject of a rule's renders.
func ObjectDeriveSubject(ruleID string) string { return "derive:" + ruleID }

func cloneDeriveValues(values map[string][]string) map[string][]string {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string][]string, len(values))
	for k, v := range values {
		out[k] = slices.Clone(v)
	}
	return out
}

func cloneObjectDeriveRule(r ObjectDeriveRule) ObjectDeriveRule {
	r.Values = cloneDeriveValues(r.Values)
	return r
}

func validObjectDeriveOwner(managedBy string) bool {
	return managedBy == api.ObjectDeriveManagedByAPI || managedBy == api.ObjectDeriveManagedByManifest
}

func sortObjectDeriveRules(rules []ObjectDeriveRule) {
	slices.SortFunc(rules, func(a, b ObjectDeriveRule) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		}
		return 0
	})
}

var _ ObjectDeriveRuleStore = (*MemStore)(nil)
var _ ObjectDeriveReceiptReader = (*MemStore)(nil)

func (m *MemStore) ListObjectDeriveRules(ctx context.Context, accountID, appID, bucketID string) ([]ObjectDeriveRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return nil, err
	}
	out := []ObjectDeriveRule{}
	for _, r := range m.objectDeriveRules {
		if r.AccountID == accountID && r.AppID == appID && r.BucketID == bucketID {
			out = append(out, cloneObjectDeriveRule(r))
		}
	}
	sortObjectDeriveRules(out)
	return out, nil
}

func (m *MemStore) ReplaceObjectDeriveRules(ctx context.Context, accountID, appID, bucketID, managedBy string, rules []ObjectDeriveRule) ([]ObjectDeriveRule, error) {
	if !validObjectDeriveOwner(managedBy) {
		return nil, ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return nil, err
	}
	bucket, ok := m.objectBuckets[bucketID]
	if !ok || bucket.AccountID != accountID || bucket.AppID != appID || !m.cloneBucketAccessibleLocked(bucket) {
		return nil, ErrNotFound
	}
	kept := map[string]ObjectDeriveRule{}
	existing := map[string]ObjectDeriveRule{}
	for id, r := range m.objectDeriveRules {
		if r.BucketID != bucketID {
			continue
		}
		if r.ManagedBy == managedBy {
			existing[r.Name] = r
			continue
		}
		kept[id] = r
	}
	names := map[string]bool{}
	for _, r := range kept {
		names[r.Name] = true
	}
	for _, r := range rules {
		if names[r.Name] {
			return nil, ErrObjectDeriveRuleClash
		}
	}
	if len(kept)+len(rules) > api.MaxObjectDeriveRulesPerBucket {
		return nil, ErrConflict
	}
	if m.objectDeriveRules == nil {
		m.objectDeriveRules = map[string]ObjectDeriveRule{}
	}
	for _, r := range existing {
		delete(m.objectDeriveRules, r.ID)
	}
	now := time.Now().UTC()
	for _, r := range rules {
		r.AccountID, r.AppID, r.BucketID, r.ManagedBy = accountID, appID, bucketID, managedBy
		r.CreatedAt, r.UpdatedAt = now, now
		if old, ok := existing[r.Name]; ok {
			// Keep the rule's identity across replacements: purge finds
			// its renders by the ID in their receipts.
			r.ID, r.CreatedAt = old.ID, old.CreatedAt
		}
		if r.ID == "" {
			return nil, ErrConflict
		}
		m.objectDeriveRules[r.ID] = cloneObjectDeriveRule(r)
	}
	out := []ObjectDeriveRule{}
	for _, r := range m.objectDeriveRules {
		if r.BucketID == bucketID {
			out = append(out, cloneObjectDeriveRule(r))
		}
	}
	sortObjectDeriveRules(out)
	return out, nil
}

func (m *MemStore) DeleteObjectDeriveRule(ctx context.Context, accountID, appID, bucketID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return err
	}
	for id, r := range m.objectDeriveRules {
		if r.AccountID == accountID && r.AppID == appID && r.BucketID == bucketID && r.Name == name {
			delete(m.objectDeriveRules, id)
			return nil
		}
	}
	return ErrNotFound
}

func (m *MemStore) ListObjectDeriveReceiptKeys(ctx context.Context, accountID, bucketID, subject string, limit int) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return nil, err
	}
	type entry struct {
		key string
		at  time.Time
	}
	latest := map[string]time.Time{}
	for _, c := range m.objectUploadCompletions {
		if c.AccountID != accountID || c.BucketID != bucketID || c.SubjectID != subject || c.Status != "completed" {
			continue
		}
		if c.CreatedAt.After(latest[c.Key]) {
			latest[c.Key] = c.CreatedAt
		}
	}
	entries := make([]entry, 0, len(latest))
	for _, k := range slices.Sorted(maps.Keys(latest)) {
		entries = append(entries, entry{k, latest[k]})
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return b.at.Compare(a.at) })
	out := make([]string, 0, min(limit, len(entries)))
	for _, e := range entries {
		if len(out) == limit {
			break
		}
		out = append(out, e.key)
	}
	return out, nil
}
