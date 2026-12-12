// adr: 20261130214124
package state

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// SecretGroupValueVersion is a retained previous sealed value of one group
// key: the ciphertext as it was stored, never plaintext (ADR-20261130214124
// §7, under ADR-20261128195037's retention policy).
type SecretGroupValueVersion struct {
	ID             int64
	Key            string
	Ciphertext     []byte
	Kid, ValueHash string
	SecretVersion  int64
	// ReplacedBy is "set" (a new value replaced it) or "delete" (the key was
	// removed).
	ReplacedBy string
	ReplacedAt time.Time
	// ValueChangedAt is when this value was first set (ADR-20261205144951).
	ValueChangedAt time.Time
}

// SecretGroupVersionStore reads and purges retained group value versions.
// Restoring one is a SetSecretGroupValue of its envelope.
type SecretGroupVersionStore interface {
	// ListSecretGroupValueVersions returns one key's unexpired versions,
	// newest first; a missing group or key has none.
	ListSecretGroupValueVersions(ctx context.Context, accountID, name, key string) ([]SecretGroupValueVersion, error)
	// PurgeSecretGroupValueVersions deletes every retained version of a key.
	PurgeSecretGroupValueVersions(ctx context.Context, accountID, name, key string) (int64, error)
}

var _ SecretGroupVersionStore = (*PgStore)(nil)
var _ SecretGroupVersionStore = (*MemStore)(nil)

func (s *PgStore) ListSecretGroupValueVersions(ctx context.Context, accountID, name, key string) ([]SecretGroupValueVersion, error) {
	rows, err := sqlc.New().ListSecretGroupValueVersions(ctx, s.pool, sqlc.ListSecretGroupValueVersionsParams{
		AccountID: mustPgUUID(accountID), Name: name, Key: key,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]SecretGroupValueVersion, 0, len(rows))
	for _, r := range rows {
		out = append(out, SecretGroupValueVersion{ID: r.ID, Key: r.Key, Ciphertext: r.Ciphertext, Kid: r.Kid, ValueHash: r.ValueHash,
			SecretVersion: r.SecretVersion, ReplacedBy: r.ReplacedBy, ReplacedAt: r.ReplacedAt.Time.UTC()})
	}
	return out, nil
}

func (s *PgStore) PurgeSecretGroupValueVersions(ctx context.Context, accountID, name, key string) (int64, error) {
	n, err := sqlc.New().PurgeSecretGroupValueVersions(ctx, s.pool, sqlc.PurgeSecretGroupValueVersionsParams{
		AccountID: mustPgUUID(accountID), Name: name, Key: key,
	})
	return n, mapErr(err)
}

// recordSecretGroupVersionLocked mirrors record_secret_group_value_version:
// it keeps the outgoing value, at most SecretVersionsPerKey per key. Callers
// hold m.mu.
func (m *MemStore) recordSecretGroupVersionLocked(old SecretGroupValue, replacedBy string) {
	if len(old.Ciphertext) == 0 {
		return
	}
	if m.secretGroupVersions == nil {
		m.secretGroupVersions = map[string][]SecretGroupValueVersion{}
	}
	m.secretVersionSeq++
	k := secretGroupValueKey(old.GroupID, old.Key)
	v := SecretGroupValueVersion{ID: m.secretVersionSeq, Key: old.Key, Ciphertext: append([]byte(nil), old.Ciphertext...),
		Kid: old.Kid, ValueHash: old.ValueHash, SecretVersion: old.SecretVersion, ReplacedBy: replacedBy, ReplacedAt: time.Now().UTC(),
		ValueChangedAt: valueChangedAtOr(old.ValueChangedAt, old.UpdatedAt)}
	list := append([]SecretGroupValueVersion{v}, m.secretGroupVersions[k]...)
	if len(list) > SecretVersionsPerKey {
		list = list[:SecretVersionsPerKey]
	}
	m.secretGroupVersions[k] = list
}

func (m *MemStore) ListSecretGroupValueVersions(_ context.Context, accountID, name, key string) ([]SecretGroupValueVersion, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(accountID, name)
	if !ok {
		return []SecretGroupValueVersion{}, nil
	}
	cutoff := time.Now().Add(-SecretVersionRetention)
	out := []SecretGroupValueVersion{}
	for _, v := range m.secretGroupVersions[secretGroupValueKey(group.ID, key)] {
		if v.ReplacedAt.After(cutoff) {
			v.Ciphertext = append([]byte(nil), v.Ciphertext...)
			out = append(out, v)
		}
	}
	return out, nil
}

func (m *MemStore) PurgeSecretGroupValueVersions(_ context.Context, accountID, name, key string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(accountID, name)
	if !ok {
		return 0, nil
	}
	k := secretGroupValueKey(group.ID, key)
	n := int64(len(m.secretGroupVersions[k]))
	delete(m.secretGroupVersions, k)
	return n, nil
}

// deleteSecretGroupVersionsLocked drops a deleted group's history, as the
// foreign key cascade does.
func (m *MemStore) deleteSecretGroupVersionsLocked(groupID string) {
	for k, list := range m.secretGroupVersions {
		if len(list) > 0 && k == secretGroupValueKey(groupID, list[0].Key) {
			delete(m.secretGroupVersions, k)
		}
	}
}

// sweepSecretGroupVersionsLocked drops versions replaced before the cutoff.
func (m *MemStore) sweepSecretGroupVersionsLocked(before time.Time) int64 {
	var n int64
	for k, list := range m.secretGroupVersions {
		kept := list[:0]
		for _, v := range list {
			if v.ReplacedAt.Before(before) {
				n++
				continue
			}
			kept = append(kept, v)
		}
		m.secretGroupVersions[k] = kept
	}
	return n
}
