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
// rules in all is ErrObjectDeriveRuleLimit.
type ObjectDeriveRuleStore interface {
	ObjectDeriveRuleReader
	ReplaceObjectDeriveRules(ctx context.Context, accountID, appID, bucketID, managedBy string, rules []ObjectDeriveRule) ([]ObjectDeriveRule, error)
	DeleteObjectDeriveRule(ctx context.Context, accountID, appID, bucketID, name string) error
}

// ObjectDeriveReceipt is a key a rule's render still owns and the ETag the
// render stored there.
type ObjectDeriveReceipt struct {
	Key, ETag string
}

// ObjectDeriveReceiptReader lists, in key order after afterKey, the keys a
// rule's renders still own, from write receipts (subject
// ObjectDeriveSubject(rule name)): the key's latest completed tracked write is
// the render and no completed deletion of the key came after it. A key the
// customer overwrote through a tracked write, or one already deleted, is not
// listed.
type ObjectDeriveReceiptReader interface {
	ListObjectDeriveReceipts(ctx context.Context, accountID, bucketID, subject, afterKey string, limit int) ([]ObjectDeriveReceipt, error)
}

// ObjectDeriveRenderRuleReader is the edge's read: a bucket's enabled rules
// while the bucket's account may run them (its plan runs app code, like
// triggers), so a downgrade stops renders without waiting for the rules to
// be removed. It returns no rules otherwise.
type ObjectDeriveRenderRuleReader interface {
	ListRenderableObjectDeriveRules(ctx context.Context, accountID, appID, bucketID string) ([]ObjectDeriveRule, error)
}

// ObjectDeriveSubject is the write-receipt subject of a rule's renders. It
// names the rule (unique per bucket, and receipts are per bucket), so a
// purge still finds a rule's renders after the rule is deleted, renamed away
// or recreated.
func ObjectDeriveSubject(ruleName string) string { return "derive:" + ruleName }

// ErrObjectDeriveRuleLimit is a replacement that would leave more than
// api.MaxObjectDeriveRulesPerBucket rules on a bucket.
var ErrObjectDeriveRuleLimit = errors.New("state: too many object derive rules")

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
		return nil, ErrObjectDeriveRuleLimit
	}
	if m.objectDeriveRules == nil {
		m.objectDeriveRules = map[string]ObjectDeriveRule{}
	}
	// Build the replacement first so a refused call changes nothing, as the
	// Postgres transaction does.
	now := time.Now().UTC()
	next := make([]ObjectDeriveRule, 0, len(rules))
	for _, r := range rules {
		r.AccountID, r.AppID, r.BucketID, r.ManagedBy = accountID, appID, bucketID, managedBy
		r.CreatedAt, r.UpdatedAt = now, now
		if old, ok := existing[r.Name]; ok {
			// A replaced rule keeps its ID and creation time.
			r.ID, r.CreatedAt = old.ID, old.CreatedAt
		}
		if r.ID == "" {
			return nil, ErrConflict
		}
		next = append(next, cloneObjectDeriveRule(r))
	}
	for _, r := range existing {
		delete(m.objectDeriveRules, r.ID)
	}
	for _, r := range next {
		m.objectDeriveRules[r.ID] = r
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

// trackedObjectWritePhase mirrors write_phase <> 'untracked'.
func trackedObjectWritePhase(phase string) bool {
	return phase == ObjectUploadPrepared || phase == ObjectUploadDispatched || phase == ObjectUploadSettled
}

func (m *MemStore) ListObjectDeriveReceipts(ctx context.Context, accountID, bucketID, subject, afterKey string, limit int) ([]ObjectDeriveReceipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return nil, err
	}
	rendered := map[string]bool{}
	latest := map[string]ObjectUploadCompletion{}
	for _, c := range m.objectUploadCompletions {
		if c.BucketID != bucketID || c.Status != "completed" || !trackedObjectWritePhase(c.WritePhase) || c.Key <= afterKey {
			continue
		}
		if c.AccountID == accountID && c.SubjectID == subject {
			rendered[c.Key] = true
		}
		if prev, ok := latest[c.Key]; !ok || c.CreatedAt.After(prev.CreatedAt) || c.CreatedAt.Equal(prev.CreatedAt) && c.ID > prev.ID {
			latest[c.Key] = c
		}
	}
	deleted := map[string]time.Time{}
	for _, d := range m.objectDeletions {
		if d.BucketID == bucketID && d.State == "completed" && rendered[d.Key] && d.CreatedAt.After(deleted[d.Key]) {
			deleted[d.Key] = d.CreatedAt
		}
	}
	out := []ObjectDeriveReceipt{}
	for _, key := range slices.Sorted(maps.Keys(rendered)) {
		if len(out) == limit {
			break
		}
		c := latest[key]
		if c.SubjectID != subject {
			continue
		}
		if at, ok := deleted[key]; ok && !at.Before(c.CreatedAt) {
			continue
		}
		out = append(out, ObjectDeriveReceipt{Key: key, ETag: c.ETag})
	}
	return out, nil
}

var _ ObjectDeriveRenderRuleReader = (*MemStore)(nil)

func (m *MemStore) ListRenderableObjectDeriveRules(ctx context.Context, accountID, appID, bucketID string) ([]ObjectDeriveRule, error) {
	m.mu.Lock()
	acct, ok := m.accounts[accountID]
	m.mu.Unlock()
	if !ok || !acct.Plan.TriggersAllowed() {
		return []ObjectDeriveRule{}, nil
	}
	return m.ListObjectDeriveRules(ctx, accountID, appID, bucketID)
}
