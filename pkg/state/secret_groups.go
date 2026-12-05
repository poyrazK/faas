// adr: 20261130214124
package state

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ErrSecretGroupLimit is returned when a new group would exceed the plan's
// SecretGroupCountMax for its owner.
var ErrSecretGroupLimit = errors.New("state: secret group limit reached")

// ErrSecretGroupKeyLimit is returned when a new key would exceed the plan's
// SecretGroupKeyCountMax for one group.
var ErrSecretGroupKeyLimit = errors.New("state: secret group key limit reached")

var secretGroupNamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)

// ValidSecretGroupName reports whether name follows the group slug rule.
func ValidSecretGroupName(name string) bool { return secretGroupNamePattern.MatchString(name) }

// SecretGroup is a named set of sealed values owned by one resource namespace
// (ADR-20261130214124): a personal account, or an organization that owns its
// resources. KeyCount is filled on reads.
type SecretGroup struct {
	ID, AccountID, Name, CreatedBy string
	KeyCount                       int
	CreatedAt, UpdatedAt           time.Time
}

// SecretGroupValue is one sealed key of a group. Ciphertext is a single-key
// age envelope; it is set on writes and left empty in listings.
type SecretGroupValue struct {
	GroupID, AccountID, Key string
	Ciphertext              []byte
	Kid, ValueHash          string
	SecretVersion           int64
	CreatedAt, UpdatedAt    time.Time
	// ValueChangedAt is when the value last changed (ADR-20261205144951);
	// zero for a value last written before it.
	ValueChangedAt time.Time
	// MustExist makes a set a rotate: it replaces the key's value only if
	// the key exists at write time, and a missing key is ErrNotFound, so a
	// rotate racing an unset never brings the key back.
	MustExist bool
}

// SecretGroupStore keeps secret groups and their values. Groups are addressed
// by owner and name. Creating a taken name is ErrConflict; a group over the
// owner's max is ErrSecretGroupLimit. A set creates the key or replaces its
// value and advances its version; a new key over max is
// ErrSecretGroupKeyLimit, and a new key another group already gives one of
// this group's link targets is a *SecretGroupKeyConflict. Deleting a group
// that still has links is ErrSecretGroupLinked. A missing group or key is
// ErrNotFound.
type SecretGroupStore interface {
	CreateSecretGroup(ctx context.Context, group SecretGroup, max int) (SecretGroup, error)
	GetSecretGroup(ctx context.Context, accountID, name string) (SecretGroup, error)
	ListSecretGroups(ctx context.Context, accountID string) ([]SecretGroup, error)
	DeleteSecretGroup(ctx context.Context, accountID, name string) error
	SetSecretGroupValue(ctx context.Context, name string, value SecretGroupValue, max int) (SecretGroupValue, error)
	DeleteSecretGroupValue(ctx context.Context, accountID, name, key string) error
	ListSecretGroupValues(ctx context.Context, accountID, name string) ([]SecretGroupValue, error)
}

func validSecretGroupValue(value SecretGroupValue, max int) bool {
	return value.AccountID != "" && api.ValidateEnvKey(value.Key) == nil && len(value.Ciphertext) > 0 &&
		value.Kid != "" && value.ValueHash != "" && max > 0
}

func secretGroupValueKey(groupID, key string) string { return groupID + "\x00" + key }

func secretGroupRekeyRowOf(v SecretGroupValue) projectSecretRekeyRow {
	return projectSecretRekeyRow{v.Key, v.Kid, v.Ciphertext, v.ValueHash, v.SecretVersion, v.CreatedAt, v.UpdatedAt}
}

func (m *MemStore) CreateSecretGroup(_ context.Context, group SecretGroup, max int) (SecretGroup, error) {
	if group.AccountID == "" || !ValidSecretGroupName(group.Name) || max < 1 {
		return SecretGroup{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, g := range m.secretGroups {
		if g.AccountID != group.AccountID {
			continue
		}
		if g.Name == group.Name {
			return SecretGroup{}, ErrConflict
		}
		count++
	}
	if count >= max {
		return SecretGroup{}, ErrSecretGroupLimit
	}
	if m.secretGroups == nil {
		m.secretGroups = map[string]SecretGroup{}
	}
	now := time.Now().UTC()
	group.ID, group.KeyCount, group.CreatedAt, group.UpdatedAt = newID(), 0, now, now
	m.secretGroups[group.ID] = group
	return group, nil
}

func (m *MemStore) GetSecretGroup(_ context.Context, accountID, name string) (SecretGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(accountID, name)
	if !ok {
		return SecretGroup{}, ErrNotFound
	}
	return group, nil
}

func (m *MemStore) ListSecretGroups(_ context.Context, accountID string) ([]SecretGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SecretGroup{}
	for _, g := range m.secretGroups {
		if g.AccountID == accountID {
			g.KeyCount = len(m.secretGroupValuesLocked(g.ID))
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (m *MemStore) DeleteSecretGroup(_ context.Context, accountID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(accountID, name)
	if !ok {
		return ErrNotFound
	}
	if m.secretGroupLinkedLocked(group.ID) {
		return ErrSecretGroupLinked
	}
	for id, link := range m.secretGroupLinks {
		if link.GroupID == group.ID {
			delete(m.secretGroupLinks, id)
		}
	}
	for id, v := range m.secretGroupValues {
		if v.GroupID == group.ID {
			delete(m.secretGroupValues, id)
		}
	}
	m.deleteSecretGroupVersionsLocked(group.ID)
	delete(m.secretGroups, group.ID)
	return nil
}

func (m *MemStore) SetSecretGroupValue(_ context.Context, name string, value SecretGroupValue, max int) (SecretGroupValue, error) {
	if !validSecretGroupValue(value, max) {
		return SecretGroupValue{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(value.AccountID, name)
	if !ok {
		return SecretGroupValue{}, ErrNotFound
	}
	if !m.secretEncryptionKeyAllowedLocked(value.Kid) {
		return SecretGroupValue{}, ErrConflict
	}
	if m.secretGroupValues == nil {
		m.secretGroupValues = map[string]SecretGroupValue{}
	}
	value.GroupID = group.ID
	id := secretGroupValueKey(group.ID, value.Key)
	now := time.Now().UTC()
	previous, exists := m.secretGroupValues[id]
	if exists {
		value.SecretVersion, value.CreatedAt = previous.SecretVersion+1, previous.CreatedAt
		value.ValueChangedAt = previous.ValueChangedAt
		if sealedValueChanged(previous.ValueHash, value.ValueHash, previous.Ciphertext, value.Ciphertext, previous.Kid, value.Kid) {
			value.ValueChangedAt = m.priorSecretGroupValueChangedAtLocked(id, value.ValueHash, now)
		}
		if !bytes.Equal(previous.Ciphertext, value.Ciphertext) && previous.ValueHash != value.ValueHash {
			m.recordSecretGroupVersionLocked(previous, "set")
		}
	} else {
		if value.MustExist {
			return SecretGroupValue{}, ErrNotFound
		}
		if len(m.secretGroupValuesLocked(group.ID)) >= max {
			return SecretGroupValue{}, ErrSecretGroupKeyLimit
		}
		if err := m.secretGroupKeyConflictLocked(group.ID, value.Key); err != nil {
			return SecretGroupValue{}, err
		}
		value.SecretVersion, value.CreatedAt = 1, now
		value.ValueChangedAt = m.priorSecretGroupValueChangedAtLocked(id, value.ValueHash, now)
	}
	value.UpdatedAt, value.MustExist = now, false
	value.Ciphertext = append([]byte(nil), value.Ciphertext...)
	m.secretGroupValues[id] = value
	m.secretGroupValuesChangedLocked(group.ID, !exists)
	group.UpdatedAt = now
	m.secretGroups[group.ID] = group
	listed := value
	listed.Ciphertext = nil
	return listed, nil
}

func (m *MemStore) DeleteSecretGroupValue(_ context.Context, accountID, name, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(accountID, name)
	if !ok {
		return ErrNotFound
	}
	id := secretGroupValueKey(group.ID, key)
	previous, ok := m.secretGroupValues[id]
	if !ok {
		return ErrNotFound
	}
	m.recordSecretGroupVersionLocked(previous, "delete")
	delete(m.secretGroupValues, id)
	m.secretGroupValuesChangedLocked(group.ID, true)
	group.UpdatedAt = time.Now().UTC()
	m.secretGroups[group.ID] = group
	return nil
}

func (m *MemStore) ListSecretGroupValues(_ context.Context, accountID, name string) ([]SecretGroupValue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(accountID, name)
	if !ok {
		return nil, ErrNotFound
	}
	values := m.secretGroupValuesLocked(group.ID)
	for i := range values {
		values[i].Ciphertext = nil
	}
	return values, nil
}

func (m *MemStore) secretGroupByNameLocked(accountID, name string) (SecretGroup, bool) {
	for _, g := range m.secretGroups {
		if g.AccountID == accountID && g.Name == name {
			g.KeyCount = len(m.secretGroupValuesLocked(g.ID))
			return g, true
		}
	}
	return SecretGroup{}, false
}

// secretGroupValuesLocked returns copies, ciphertext included, ordered by key.
func (m *MemStore) secretGroupValuesLocked(groupID string) []SecretGroupValue {
	out := []SecretGroupValue{}
	for _, v := range m.secretGroupValues {
		if v.GroupID == groupID {
			v.Ciphertext = append([]byte(nil), v.Ciphertext...)
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// priorSecretGroupValueChangedAtLocked is when the key first held this value,
// from its retained versions, or now for a value it never held; it mirrors
// the secret_value_changed_at trigger (ADR-20261205144951). Callers hold m.mu.
func (m *MemStore) priorSecretGroupValueChangedAtLocked(id, valueHash string, now time.Time) time.Time {
	for _, v := range m.secretGroupVersions[id] {
		if valueHash != "" && v.ValueHash == valueHash && !v.ValueChangedAt.IsZero() {
			return v.ValueChangedAt
		}
	}
	return now
}
