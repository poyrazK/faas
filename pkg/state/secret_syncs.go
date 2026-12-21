// adr: 20261218082208
package state

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
)

// ErrSecretSyncLimit is returned when a new sync would exceed the owner's
// SecretSyncCountMax.
var ErrSecretSyncLimit = errors.New("state: secret sync limit reached")

// Secret sync providers, target kinds and statuses (ADR-20261218082208). The
// secret_syncs CHECK constraints name the same values.
const (
	SecretSyncProviderDoppler   = "doppler"
	SecretSyncProviderOnePasswd = "1password"

	SecretSyncTargetApp                = "app"
	SecretSyncTargetProjectEnvironment = "project_environment"
	SecretSyncTargetSecretGroup        = "secret_group"

	SecretSyncActive             = "active"
	SecretSyncFailing            = "failing"
	SecretSyncPausedLargeRemoval = "paused_large_removal"
	SecretSyncDisabled           = "disabled"
)

// SecretSync is one ongoing sync from a provider into one target. TokenSealed
// is the provider token sealed as an account value; it never leaves apid.
type SecretSync struct {
	ID, AccountID, Provider, SourceRef string
	TargetKind                         string
	AppID, Scope                       string // target_kind app
	ProjectEnvironmentID               string // target_kind project_environment
	SecretGroupID                      string // target_kind secret_group
	KeyPrefix                          string
	OnlyKeys                           []string
	RestartOnChange                    bool
	TokenSealed                        []byte
	WebhookSecretSealed                []byte // Doppler syncs; nil until set
	IntervalSeconds                    int
	Status, AppliedDigest              string
	LastErrorCode                      string
	LastChangedKeys                    []string
	LastRunAt, LastSuccessAt           time.Time // zero until the first run
	FailingSince                       time.Time // zero unless failing
	FailureNotifiedAt                  time.Time // zero until the failure email is claimed
	NextRunAt                          time.Time
	CreatedBy                          string
	CreatedAt, UpdatedAt               time.Time
}

// Target names the sync's target the way secret_sync_keys records it, so a
// key has one owning sync per target.
func (s SecretSync) Target() string {
	switch s.TargetKind {
	case SecretSyncTargetApp:
		return "app:" + s.AppID + ":" + s.Scope
	case SecretSyncTargetProjectEnvironment:
		return "project_environment:" + s.ProjectEnvironmentID
	case SecretSyncTargetSecretGroup:
		return "secret_group:" + s.SecretGroupID
	}
	return ""
}

func (s SecretSync) valid() bool {
	if s.AccountID == "" || s.SourceRef == "" || len(s.TokenSealed) == 0 || s.IntervalSeconds < 300 || s.IntervalSeconds > 3600 {
		return false
	}
	if s.Provider != SecretSyncProviderDoppler && s.Provider != SecretSyncProviderOnePasswd {
		return false
	}
	switch s.TargetKind {
	case SecretSyncTargetApp:
		return s.AppID != "" && s.Scope != "" && s.ProjectEnvironmentID == "" && s.SecretGroupID == ""
	case SecretSyncTargetProjectEnvironment:
		return s.ProjectEnvironmentID != "" && s.AppID == "" && s.Scope == "" && s.SecretGroupID == ""
	case SecretSyncTargetSecretGroup:
		return s.SecretGroupID != "" && s.AppID == "" && s.Scope == "" && s.ProjectEnvironmentID == ""
	}
	return false
}

// SecretSyncRun is the outcome of one run, written under the run's lease.
// AppliedDigest empty keeps the stored digest. Succeeded stamps
// last_success_at. Status failing keeps an earlier failing_since; any other
// status clears it.
type SecretSyncRun struct {
	SyncID, LeaseOwner string
	Status             string
	AppliedDigest      string
	ErrorCode          string
	ChangedKeys        []string
	Succeeded          bool
	At, NextRunAt      time.Time
}

// secretSyncEventType is the gregale.secrets event a recorded run publishes:
// applied when it changed a key, failed when the sync starts failing, is
// disabled or fails with a new code; otherwise none, so a retry that fails
// the same way publishes nothing (ADR-20261218082208 §6).
func secretSyncEventType(prevStatus, prevCode string, run SecretSyncRun) string {
	switch {
	case run.Succeeded && len(run.ChangedKeys) > 0:
		return api.SecretEventSyncApplied
	case (run.Status == SecretSyncFailing || run.Status == SecretSyncDisabled) &&
		(prevStatus != run.Status || prevCode != run.ErrorCode):
		return api.SecretEventSyncFailed
	}
	return ""
}

// secretSyncEventData is the event's data. A non-production scope is named;
// production is "production", as deployment events do.
// envSlug is a project environment target's environment.
func secretSyncEventData(s SecretSync, envSlug string, run SecretSyncRun) api.SecretSyncPlatformEvent {
	data := api.SecretSyncPlatformEvent{SyncID: s.ID, Source: s.SourceRef, AppID: s.AppID, Status: run.Status,
		ChangedKeys: slices.Clone(run.ChangedKeys), ErrorCode: run.ErrorCode}
	if s.TargetKind == SecretSyncTargetProjectEnvironment {
		data.Environment = envSlug
	}
	if s.TargetKind == SecretSyncTargetApp {
		data.Environment = "production"
		if !IsProductionScope(s.Scope) {
			data.Environment = s.Scope
		}
	}
	return data
}

// SecretSyncStore keeps secret syncs and the keys each one owns. Syncs are
// addressed by owner and ID; a missing one is ErrNotFound. A new sync over
// the owner's max is ErrSecretSyncLimit. ClaimDueSecretSyncs leases due,
// enabled syncs to one runner; RecordSecretSyncRun is ErrNotFound when the
// lease was lost. ClaimSecretSyncKeys is ErrConflict when another sync owns
// one of the keys in the same target.
type SecretSyncStore interface {
	CreateSecretSync(ctx context.Context, sync SecretSync, max int) (SecretSync, error)
	GetSecretSync(ctx context.Context, accountID, id string) (SecretSync, error)
	ListSecretSyncs(ctx context.Context, accountID string) ([]SecretSync, error)
	DeleteSecretSync(ctx context.Context, accountID, id string) error
	// SetSecretSyncToken replaces the token and re-enables a disabled sync.
	SetSecretSyncToken(ctx context.Context, accountID, id string, sealed []byte) error
	// SetSecretSyncWebhookSecret replaces the sealed webhook signing secret.
	SetSecretSyncWebhookSecret(ctx context.Context, accountID, id string, sealed []byte) error
	// GetSecretSyncByID loads a sync by id alone, for the unauthenticated
	// provider webhook; the caller checks the signature before acting.
	GetSecretSyncByID(ctx context.Context, id string) (SecretSync, error)
	// MarkSecretSyncDue makes an enabled sync due now.
	MarkSecretSyncDue(ctx context.Context, accountID, id string) error
	ClaimDueSecretSyncs(ctx context.Context, owner string, now time.Time, lease time.Duration, limit int) ([]SecretSync, error)
	// ClaimSecretSync leases one sync for a run asked for by hand:
	// ErrNotFound when missing, ErrConflict while another lease holds it.
	ClaimSecretSync(ctx context.Context, accountID, id, owner string, now time.Time, lease time.Duration) (SecretSync, error)
	RecordSecretSyncRun(ctx context.Context, run SecretSyncRun) error
	ListSecretSyncKeys(ctx context.Context, syncID string) ([]string, error)
	ClaimSecretSyncKeys(ctx context.Context, syncID, target string, keys []string) error
	ReleaseSecretSyncKeys(ctx context.Context, syncID string, keys []string) error
	// SecretSyncKeyOwners lists target's synced keys, sorted, with the
	// sync that owns each; empty when none.
	SecretSyncKeyOwners(ctx context.Context, target string) ([]SecretSyncKeyOwner, error)
}

// SecretSyncFailureNoticeStore claims the one email a sync's owner gets
// when it is disabled or has been failing since before failingBefore
// (ADR-20261218082208 §6). A run that succeeds, or a new token for a
// disabled sync, clears the claim, so the next failure mails again.
type SecretSyncFailureNoticeStore interface {
	// ListSecretSyncFailureNotices pages, by id after after, the syncs owed
	// the email and not yet claimed.
	ListSecretSyncFailureNotices(ctx context.Context, failingBefore time.Time, after string, limit int) ([]SecretSync, error)
	// ClaimSecretSyncFailureNotice is false when the email was already
	// claimed or the sync is no longer owed it.
	ClaimSecretSyncFailureNotice(ctx context.Context, id string, failingBefore, at time.Time) (bool, error)
	// ReleaseSecretSyncFailureNotice gives back the claim made at at.
	ReleaseSecretSyncFailureNotice(ctx context.Context, id string, at time.Time) error
}

// owedFailureNotice reports whether s is owed the failure email.
func (s SecretSync) owedFailureNotice(failingBefore time.Time) bool {
	if !s.FailureNotifiedAt.IsZero() {
		return false
	}
	return s.Status == SecretSyncDisabled || s.Status == SecretSyncFailing && !s.FailingSince.After(failingBefore)
}

// SecretSyncKeyOwner is one synced key of a target: the sync that owns it
// and that sync's source reference.
type SecretSyncKeyOwner struct {
	Key, SyncID, Source string
}

// SecretSyncAppTarget is an app scope's target as secret_sync_keys records
// it (SecretSync.Target).
func SecretSyncAppTarget(appID, scope string) string {
	return SecretSync{TargetKind: SecretSyncTargetApp, AppID: appID, Scope: scope}.Target()
}

// SecretSyncProjectEnvironmentTarget is a project environment's target as
// secret_sync_keys records it.
func SecretSyncProjectEnvironmentTarget(environmentID string) string {
	return SecretSync{TargetKind: SecretSyncTargetProjectEnvironment, ProjectEnvironmentID: environmentID}.Target()
}

// SecretSyncGroupTarget is a secret group's target as secret_sync_keys
// records it.
func SecretSyncGroupTarget(groupID string) string {
	return SecretSync{TargetKind: SecretSyncTargetSecretGroup, SecretGroupID: groupID}.Target()
}

var _ SecretSyncStore = (*MemStore)(nil)

type memSecretSyncKey struct{ syncID, target string }

type memSecretSyncLease struct {
	owner string
	until time.Time
}

func cloneSecretSync(s SecretSync) SecretSync {
	s.OnlyKeys = slices.Clone(s.OnlyKeys)
	s.LastChangedKeys = slices.Clone(s.LastChangedKeys)
	s.TokenSealed = slices.Clone(s.TokenSealed)
	s.WebhookSecretSealed = slices.Clone(s.WebhookSecretSealed)
	return s
}

func (m *MemStore) CreateSecretSync(_ context.Context, sync SecretSync, max int) (SecretSync, error) {
	// max 0 is a plan without syncs (Free): the limit error, not a bad argument.
	if !sync.valid() || max < 0 {
		return SecretSync{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, s := range m.secretSyncs {
		if s.AccountID == sync.AccountID {
			count++
		}
	}
	if count >= max {
		return SecretSync{}, ErrSecretSyncLimit
	}
	if m.secretSyncs == nil {
		m.secretSyncs = map[string]SecretSync{}
	}
	now := time.Now().UTC()
	// First due one interval out: the create runs it itself (see
	// InsertSecretSync).
	sync.ID, sync.CreatedAt, sync.UpdatedAt = newID(), now, now
	sync.NextRunAt = now.Add(time.Duration(sync.IntervalSeconds) * time.Second)
	sync.Status, sync.AppliedDigest, sync.LastErrorCode = SecretSyncActive, "", ""
	sync.LastChangedKeys, sync.LastRunAt, sync.LastSuccessAt, sync.FailingSince = nil, time.Time{}, time.Time{}, time.Time{}
	m.secretSyncs[sync.ID] = cloneSecretSync(sync)
	return cloneSecretSync(sync), nil
}

func (m *MemStore) GetSecretSync(_ context.Context, accountID, id string) (SecretSync, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.secretSyncs[id]
	if !ok || s.AccountID != accountID {
		return SecretSync{}, ErrNotFound
	}
	return cloneSecretSync(s), nil
}

func (m *MemStore) ListSecretSyncs(_ context.Context, accountID string) ([]SecretSync, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SecretSync{}
	for _, s := range m.secretSyncs {
		if s.AccountID == accountID {
			out = append(out, cloneSecretSync(s))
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

func (m *MemStore) DeleteSecretSync(_ context.Context, accountID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.secretSyncs[id]
	if !ok || s.AccountID != accountID {
		return ErrNotFound
	}
	delete(m.secretSyncs, id)
	for k, owner := range m.secretSyncKeys {
		if owner.syncID == id {
			delete(m.secretSyncKeys, k)
		}
	}
	return nil
}

func (m *MemStore) SetSecretSyncToken(_ context.Context, accountID, id string, sealed []byte) error {
	if len(sealed) == 0 {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.secretSyncs[id]
	if !ok || s.AccountID != accountID {
		return ErrNotFound
	}
	now := time.Now().UTC()
	s.TokenSealed, s.UpdatedAt = slices.Clone(sealed), now
	if s.Status == SecretSyncDisabled {
		s.Status, s.NextRunAt, s.FailureNotifiedAt = SecretSyncActive, now, time.Time{}
	}
	m.secretSyncs[id] = s
	return nil
}

func (m *MemStore) SetSecretSyncWebhookSecret(_ context.Context, accountID, id string, sealed []byte) error {
	if len(sealed) == 0 {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.secretSyncs[id]
	if !ok || s.AccountID != accountID {
		return ErrNotFound
	}
	s.WebhookSecretSealed, s.UpdatedAt = slices.Clone(sealed), time.Now().UTC()
	m.secretSyncs[id] = s
	return nil
}

func (m *MemStore) GetSecretSyncByID(_ context.Context, id string) (SecretSync, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.secretSyncs[id]
	if !ok {
		return SecretSync{}, ErrNotFound
	}
	return cloneSecretSync(s), nil
}

func (m *MemStore) MarkSecretSyncDue(_ context.Context, accountID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.secretSyncs[id]
	if !ok || s.AccountID != accountID {
		return ErrNotFound
	}
	if s.Status != SecretSyncDisabled {
		s.NextRunAt = time.Now().UTC()
		m.secretSyncs[id] = s
	}
	return nil
}

func (m *MemStore) ClaimDueSecretSyncs(_ context.Context, owner string, now time.Time, lease time.Duration, limit int) ([]SecretSync, error) {
	if owner == "" || lease <= 0 || limit < 1 {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secretSyncLeases == nil {
		m.secretSyncLeases = map[string]memSecretSyncLease{}
	}
	due := []SecretSync{}
	for id, s := range m.secretSyncs {
		if s.Status == SecretSyncDisabled || s.NextRunAt.After(now) {
			continue
		}
		if l, held := m.secretSyncLeases[id]; held && l.until.After(now) {
			continue
		}
		due = append(due, s)
	}
	sort.Slice(due, func(i, j int) bool { return due[i].NextRunAt.Before(due[j].NextRunAt) })
	if len(due) > limit {
		due = due[:limit]
	}
	for i, s := range due {
		m.secretSyncLeases[s.ID] = memSecretSyncLease{owner: owner, until: now.Add(lease)}
		due[i] = cloneSecretSync(s)
	}
	return due, nil
}

func (m *MemStore) ClaimSecretSync(_ context.Context, accountID, id, owner string, now time.Time, lease time.Duration) (SecretSync, error) {
	if owner == "" || lease <= 0 {
		return SecretSync{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.secretSyncs[id]
	if !ok || s.AccountID != accountID {
		return SecretSync{}, ErrNotFound
	}
	if l, held := m.secretSyncLeases[id]; held && l.until.After(now) {
		return SecretSync{}, ErrConflict
	}
	if m.secretSyncLeases == nil {
		m.secretSyncLeases = map[string]memSecretSyncLease{}
	}
	m.secretSyncLeases[id] = memSecretSyncLease{owner: owner, until: now.Add(lease)}
	return cloneSecretSync(s), nil
}

func (m *MemStore) RecordSecretSyncRun(_ context.Context, run SecretSyncRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.secretSyncs[run.SyncID]
	l, held := m.secretSyncLeases[run.SyncID]
	if !ok || !held || l.owner != run.LeaseOwner {
		return ErrNotFound
	}
	delete(m.secretSyncLeases, run.SyncID)
	typ := secretSyncEventType(s.Status, s.LastErrorCode, run)
	s.Status, s.LastErrorCode, s.LastRunAt, s.NextRunAt = run.Status, run.ErrorCode, run.At.UTC(), run.NextRunAt.UTC()
	s.LastChangedKeys = slices.Clone(run.ChangedKeys)
	if run.AppliedDigest != "" {
		s.AppliedDigest = run.AppliedDigest
	}
	if run.Succeeded {
		s.LastSuccessAt = run.At.UTC()
	}
	if run.Status == SecretSyncFailing {
		if s.FailingSince.IsZero() {
			s.FailingSince = run.At.UTC()
		}
	} else {
		s.FailingSince = time.Time{}
	}
	if run.Status != SecretSyncFailing && run.Status != SecretSyncDisabled {
		s.FailureNotifiedAt = time.Time{}
	}
	s.UpdatedAt = time.Now().UTC()
	m.secretSyncs[run.SyncID] = s
	if typ != "" {
		m.publishSecretSyncEventLocked(s, typ, run)
	}
	return nil
}

// publishSecretSyncEventLocked publishes a run's event. A stage with no
// project environment publishes nothing: unstamped, it would reach
// production (ADR-20261207230000 §5).
func (m *MemStore) publishSecretSyncEventLocked(s SecretSync, typ string, run SecretSyncRun) {
	environmentID, producer, envSlug := "", "", ""
	switch s.TargetKind {
	case SecretSyncTargetApp:
		producer = eventcontract.AppProducer(s.AppID)
		if !IsProductionScope(s.Scope) {
			if app, ok := m.apps[s.AppID]; ok && app.ProjectID != "" {
				environmentID = m.projectEnvironmentIDLocked(app.ProjectID, s.Scope)
			}
			if environmentID == "" {
				return
			}
		}
	case SecretSyncTargetProjectEnvironment:
		// A non-production environment's events stay on its own bus.
		if env, ok := m.projectEnvironments[s.ProjectEnvironmentID]; ok {
			envSlug = env.Slug
			if !IsProductionScope(env.Slug) {
				environmentID = env.ID
			}
		}
	}
	_ = m.publishPlatformEventLocked(s.AccountID, api.SecretEventSource, typ, environmentID, producer, secretSyncEventData(s, envSlug, run), run.At)
}

func (m *MemStore) ListSecretSyncKeys(_ context.Context, syncID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []string{}
	for k, owner := range m.secretSyncKeys {
		if owner.syncID == syncID {
			out = append(out, k.key)
		}
	}
	sort.Strings(out)
	return out, nil
}

type memSecretSyncKeyRef struct{ target, key string }

func (m *MemStore) ClaimSecretSyncKeys(_ context.Context, syncID, target string, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.secretSyncs[syncID]; !ok {
		return ErrNotFound
	}
	for _, k := range keys {
		if owner, ok := m.secretSyncKeys[memSecretSyncKeyRef{target, k}]; ok && owner.syncID != syncID {
			return ErrConflict
		}
	}
	if m.secretSyncKeys == nil {
		m.secretSyncKeys = map[memSecretSyncKeyRef]memSecretSyncKey{}
	}
	for _, k := range keys {
		m.secretSyncKeys[memSecretSyncKeyRef{target, k}] = memSecretSyncKey{syncID: syncID, target: target}
	}
	return nil
}

func (m *MemStore) ReleaseSecretSyncKeys(_ context.Context, syncID string, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for ref, owner := range m.secretSyncKeys {
		if owner.syncID == syncID && slices.Contains(keys, ref.key) {
			delete(m.secretSyncKeys, ref)
		}
	}
	return nil
}

func (m *MemStore) SecretSyncKeyOwners(_ context.Context, target string) ([]SecretSyncKeyOwner, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SecretSyncKeyOwner{}
	for ref, owner := range m.secretSyncKeys {
		if ref.target == target {
			out = append(out, SecretSyncKeyOwner{Key: ref.key, SyncID: owner.syncID, Source: m.secretSyncs[owner.syncID].SourceRef})
		}
	}
	slices.SortFunc(out, func(a, b SecretSyncKeyOwner) int { return strings.Compare(a.Key, b.Key) })
	return out, nil
}

func (m *MemStore) ListSecretSyncFailureNotices(_ context.Context, failingBefore time.Time, after string, limit int) ([]SecretSync, error) {
	if limit < 1 {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SecretSync{}
	for id, s := range m.secretSyncs {
		if id > after && s.owedFailureNotice(failingBefore) {
			out = append(out, cloneSecretSync(s))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) ClaimSecretSyncFailureNotice(_ context.Context, id string, failingBefore, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.secretSyncs[id]
	if !ok || !s.owedFailureNotice(failingBefore) {
		return false, nil
	}
	s.FailureNotifiedAt = at.UTC()
	m.secretSyncs[id] = s
	return true, nil
}

func (m *MemStore) ReleaseSecretSyncFailureNotice(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.secretSyncs[id]; ok && s.FailureNotifiedAt.Equal(at.UTC()) {
		s.FailureNotifiedAt = time.Time{}
		m.secretSyncs[id] = s
	}
	return nil
}
