package state

import (
	"bytes"
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// SecretVersionRetention and SecretVersionsPerKey are the history limits of
// pkg/api/limits.go (ADR-20261128195037 §2); the recording trigger enforces
// the per-key bound.
const (
	SecretVersionRetention = api.SecretVersionRetentionDays * 24 * time.Hour
	SecretVersionsPerKey   = api.SecretVersionsPerKey
)

// SecretVersion is a retained previous sealed value of one app secret: the
// ciphertext as it was stored, never plaintext.
type SecretVersion struct {
	ID          int64
	Scope, Key  string
	Ciphertext  []byte
	Kid         string
	ValueHash   string
	SecretClass string
	// ReplacedBy is "set" (a new value replaced it) or "delete" (the key was
	// removed).
	ReplacedBy string
	ReplacedAt time.Time
	// ValueChangedAt is when this value was first set (ADR-20261205144951):
	// a value restored from history keeps it.
	ValueChangedAt time.Time
}

// GuardSecret is the restore form of a retained version.
func (v SecretVersion) GuardSecret() ConfigGuardSecret {
	return ConfigGuardSecret{Key: v.Key, Existed: true, Ciphertext: v.Ciphertext, Kid: v.Kid, ValueHash: v.ValueHash, SecretClass: v.SecretClass}
}

// SecretVersionStore reads and trims retained app secret versions.
type SecretVersionStore interface {
	// ListAppSecretVersions returns one key's unexpired versions, newest first.
	ListAppSecretVersions(ctx context.Context, accountID, appID, scope, key string) ([]SecretVersion, error)
	// PurgeAppSecretVersions deletes every retained version of one key.
	PurgeAppSecretVersions(ctx context.Context, accountID, appID, scope, key string) (int64, error)
	// SweepSecretVersions deletes up to 1000 app and 1000 project
	// environment versions replaced before the cutoff.
	SweepSecretVersions(ctx context.Context, before time.Time) (int64, error)
}

var _ SecretVersionStore = (*PgStore)(nil)
var _ SecretVersionStore = (*MemStore)(nil)

func (s *PgStore) ListAppSecretVersions(ctx context.Context, accountID, appID, scope, key string) ([]SecretVersion, error) {
	rows, err := sqlc.New().ListAppSecretVersions(ctx, s.pool, sqlc.ListAppSecretVersionsParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), Scope: scope, Key: key,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]SecretVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, SecretVersion{ID: r.ID, Scope: r.Scope, Key: r.Key, Ciphertext: r.Ciphertext, Kid: r.Kid,
			ValueHash: r.ValueHash, SecretClass: r.SecretClass, ReplacedBy: r.ReplacedBy, ReplacedAt: r.ReplacedAt.Time})
	}
	return out, nil
}

func (s *PgStore) PurgeAppSecretVersions(ctx context.Context, accountID, appID, scope, key string) (int64, error) {
	n, err := sqlc.New().PurgeAppSecretVersions(ctx, s.pool, sqlc.PurgeAppSecretVersionsParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), Scope: scope, Key: key,
	})
	return n, mapErr(err)
}

func (s *PgStore) SweepSecretVersions(ctx context.Context, before time.Time) (int64, error) {
	q := sqlc.New()
	apps, err := q.SweepAppSecretVersions(ctx, s.pool, pgTimestamptzUTC(before))
	if err != nil {
		return 0, mapErr(err)
	}
	projects, err := q.SweepProjectEnvironmentSecretVersions(ctx, s.pool, pgTimestamptzUTC(before))
	if err != nil {
		return 0, mapErr(err)
	}
	groups, err := q.SweepSecretGroupValueVersions(ctx, s.pool, pgTimestamptzUTC(before))
	return apps + projects + groups, mapErr(err)
}

// secretUpdateIsVersion mirrors the app_secret_version_on_update trigger's
// WHEN clause: a re-seal that keeps the value (same value hash, new kid and
// ciphertext) is not a version.
func secretUpdateIsVersion(old AppSecret, ciphertext []byte, kid, valueHash string) bool {
	if bytes.Equal(old.Ciphertext, ciphertext) {
		return false
	}
	return old.ValueHash != valueHash || (old.ValueHash == "" && old.Kid == kid)
}

// recordSecretVersionLocked mirrors the app_secrets version trigger: it keeps
// the outgoing value of a customer secret, at most SecretVersionsPerKey per
// key. Callers hold m.mu.
func (m *MemStore) recordSecretVersionLocked(old AppSecret, replacedBy string) {
	if old.ManagedPostgresBindingID != "" || old.ManagedObjectStorageCredentialID != "" || len(old.Ciphertext) == 0 {
		return
	}
	if m.secretVersions == nil {
		m.secretVersions = map[secretKey][]SecretVersion{}
	}
	m.secretVersionSeq++
	k := secretKey{AppID: old.AppID, Scope: old.Scope, Key: old.Key}
	class := old.SecretClass
	if class == "" {
		class = SecretClassPersistent
	}
	v := SecretVersion{ID: m.secretVersionSeq, Scope: old.Scope, Key: old.Key, Ciphertext: append([]byte(nil), old.Ciphertext...),
		Kid: old.Kid, ValueHash: old.ValueHash, SecretClass: class, ReplacedBy: replacedBy, ReplacedAt: time.Now().UTC(),
		ValueChangedAt: valueChangedAtOr(old.ValueChangedAt, old.UpdatedAt)}
	list := append([]SecretVersion{v}, m.secretVersions[k]...)
	if len(list) > SecretVersionsPerKey {
		list = list[:SecretVersionsPerKey]
	}
	m.secretVersions[k] = list
}

func (m *MemStore) ListAppSecretVersions(_ context.Context, accountID, appID, scope, key string) ([]SecretVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if app, ok := m.apps[appID]; !ok || app.AccountID != accountID {
		return nil, nil
	}
	cutoff := time.Now().Add(-SecretVersionRetention)
	var out []SecretVersion
	for _, v := range m.secretVersions[secretKey{AppID: appID, Scope: scope, Key: key}] {
		if v.ReplacedAt.After(cutoff) {
			out = append(out, v)
		}
	}
	return out, nil
}

func (m *MemStore) PurgeAppSecretVersions(_ context.Context, accountID, appID, scope, key string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if app, ok := m.apps[appID]; !ok || app.AccountID != accountID {
		return 0, nil
	}
	k := secretKey{AppID: appID, Scope: scope, Key: key}
	n := int64(len(m.secretVersions[k]))
	delete(m.secretVersions, k)
	return n, nil
}

func (m *MemStore) SweepSecretVersions(_ context.Context, before time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for k, list := range m.secretVersions {
		kept := list[:0]
		for _, v := range list {
			if v.ReplacedAt.Before(before) {
				n++
				continue
			}
			kept = append(kept, v)
		}
		m.secretVersions[k] = kept
	}
	return n + m.sweepSecretGroupVersionsLocked(before), nil
}

// withValueChangedAt mirrors the secret_value_changed_at trigger
// (ADR-20261205144951) for the row about to replace m.secrets[k]. Callers
// hold m.mu.
func (m *MemStore) withValueChangedAt(k secretKey, next AppSecret) AppSecret {
	old, existed := m.secrets[k]
	now := time.Now()
	next.ValueChangedAt = secretValueChangedAt(old, existed, next, now)
	if next.ValueChangedAt.Equal(now) {
		// A value the key held before keeps the time it was first set.
		for _, v := range m.secretVersions[k] {
			same := v.ValueHash != "" && next.ValueHash != "" && v.ValueHash == next.ValueHash
			if v.ValueHash == "" || next.ValueHash == "" {
				same = bytes.Equal(v.Ciphertext, next.Ciphertext)
			}
			if same && !v.ValueChangedAt.IsZero() {
				next.ValueChangedAt = v.ValueChangedAt
				break
			}
		}
	}
	return next
}

// sealedValueChanged mirrors the secret_value_changed_at trigger's rule: a
// different value hash, or, without a hash on either side, a new ciphertext
// under the same key id. A reseal under a new key id keeps the value.
func sealedValueChanged(oldHash, newHash string, oldCiphertext, newCiphertext []byte, oldKid, newKid string) bool {
	if oldHash != "" && newHash != "" {
		return oldHash != newHash
	}
	return !bytes.Equal(oldCiphertext, newCiphertext) && oldKid == newKid
}

// secretValueChangedAt is when next's value last changed: now for a new row
// (unless it carries a time), now when the value differs from old, and old's
// time otherwise. A row without a value hash on either side changed when its
// ciphertext did under the same key id; a reseal under a new key id did not.
func secretValueChangedAt(old AppSecret, existed bool, next AppSecret, now time.Time) time.Time {
	if !existed {
		if next.ValueChangedAt.IsZero() {
			return now
		}
		return next.ValueChangedAt
	}
	if sealedValueChanged(old.ValueHash, next.ValueHash, old.Ciphertext, next.Ciphertext, old.Kid, next.Kid) {
		return now
	}
	return old.ValueChangedAt
}

// valueChangedAtOr is changed, or fallback (updated_at) for a value last
// written before value_changed_at existed.
func valueChangedAtOr(changed, fallback time.Time) time.Time {
	if changed.IsZero() {
		return fallback
	}
	return changed
}
