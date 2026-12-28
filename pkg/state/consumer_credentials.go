package state

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// Per-consumer upstream credentials (ADR-20261206150000). apid is the only
// writer. Sealed values never leave the store through a list: only secretd,
// which reads the table with its own queries, sees them.

// ConsumerCredentialField is one credential a seller asks its consumers for.
type ConsumerCredentialField struct {
	AccountID string
	AppID     string
	Name      string
	Label     string
	HelpURL   string
	Pattern   string
	Required  bool
	Delivery  string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ConsumerCredential is one consumer's stored value for one field.
// SealedValue is set only on the row PutConsumerCredential takes; lists
// leave it empty.
type ConsumerCredential struct {
	AccountID   string
	AppID       string
	ConsumerID  string
	Name        string
	SealedValue []byte
	KeyID       string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ConsumerCredentialStore keeps consumer credential fields and values.
// Optional, like the other pricing stores.
type ConsumerCredentialStore interface {
	// PutConsumerCredentialField declares or replaces a field. A new field
	// past api.ConsumerCredentialFieldsMax is a *QuotaError.
	PutConsumerCredentialField(ctx context.Context, f ConsumerCredentialField) (ConsumerCredentialField, error)
	// ListConsumerCredentialFields lists an app's fields by name.
	ListConsumerCredentialFields(ctx context.Context, accountID, appID string) ([]ConsumerCredentialField, error)
	// DeleteConsumerCredentialField removes a field and every value stored
	// for it. ErrNotFound when there is none.
	DeleteConsumerCredentialField(ctx context.Context, accountID, appID, name string) error
	// CountConsumerCredentials counts stored values per field name.
	CountConsumerCredentials(ctx context.Context, accountID, appID string) (map[string]int, error)
	// PutConsumerCredential stores or replaces a consumer's value.
	// ErrNotFound when the field is not declared or the consumer is not one
	// of the app's.
	PutConsumerCredential(ctx context.Context, c ConsumerCredential) (ConsumerCredential, error)
	// DeleteConsumerCredential removes a consumer's value. ErrNotFound when
	// there is none.
	DeleteConsumerCredential(ctx context.Context, accountID, appID, consumerID, name string) error
	// ListConsumerCredentials lists a consumer's stored values by name,
	// without the sealed values.
	ListConsumerCredentials(ctx context.Context, accountID, appID, consumerID string) ([]ConsumerCredential, error)
	// ConsumerCredentialSealed returns one stored envelope, still sealed:
	// only the consumer domain's identity (secretd) opens it. ErrNotFound
	// when the consumer set no value.
	ConsumerCredentialSealed(ctx context.Context, accountID, appID, consumerID, name string) ([]byte, error)
}

func (m *MemStore) ConsumerCredentialSealed(_ context.Context, accountID, appID, consumerID, name string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.consumerCredentials[consumerID][name]
	if !ok || c.AccountID != accountID || c.AppID != appID {
		return nil, ErrNotFound
	}
	return slices.Clone(c.SealedValue), nil
}

var (
	_ ConsumerCredentialStore = (*MemStore)(nil)
	_ ConsumerCredentialStore = (*PgStore)(nil)
)

func validateConsumerCredentialIDs(ids ...string) error {
	for _, id := range ids {
		if _, err := uuid.Parse(id); err != nil {
			return fmt.Errorf("consumer credentials: %q is not a UUID: %w", id, ErrInvalidArgument)
		}
	}
	return nil
}

func validateConsumerCredentialField(f ConsumerCredentialField) error {
	if err := validateConsumerCredentialIDs(f.AccountID, f.AppID); err != nil {
		return err
	}
	req := api.PutConsumerCredentialFieldRequest{Label: f.Label, HelpURL: f.HelpURL, Pattern: f.Pattern,
		Required: &f.Required, Delivery: f.Delivery}
	norm, err := api.NormalizeConsumerCredentialField(f.Name, req)
	if err != nil {
		return fmt.Errorf("consumer credential field: %w: %w", err, ErrInvalidArgument)
	}
	if norm.Label != f.Label || norm.HelpURL != f.HelpURL || norm.Delivery != f.Delivery {
		return fmt.Errorf("consumer credential field: not normalized: %w", ErrInvalidArgument)
	}
	return nil
}

// consumerCredentialSealedMaxBytes bounds a sealed consumer credential, as
// the table's CHECK does, with room for hybrid stanzas (ADR-20261203090749 §4).
const consumerCredentialSealedMaxBytes = 16384 + api.SealedHybridOverheadBytes

func validateConsumerCredential(c ConsumerCredential) error {
	if err := validateConsumerCredentialIDs(c.AccountID, c.AppID, c.ConsumerID); err != nil {
		return err
	}
	switch {
	case !api.ValidConsumerCredentialName(c.Name):
		return fmt.Errorf("consumer credential: invalid name: %w", ErrInvalidArgument)
	case len(c.SealedValue) == 0 || len(c.SealedValue) > consumerCredentialSealedMaxBytes:
		return fmt.Errorf("consumer credential: sealed value must be 1 to %d bytes: %w", consumerCredentialSealedMaxBytes, ErrInvalidArgument)
	case len(c.KeyID) > api.AgeRecipientMaxBytes:
		return fmt.Errorf("consumer credential: key id too long: %w", ErrInvalidArgument)
	}
	return nil
}

func (m *MemStore) PutConsumerCredentialField(_ context.Context, f ConsumerCredentialField) (ConsumerCredentialField, error) {
	if err := validateConsumerCredentialField(f); err != nil {
		return ConsumerCredentialField{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if app, ok := m.apps[f.AppID]; !ok || app.AccountID != f.AccountID {
		return ConsumerCredentialField{}, ErrNotFound
	}
	if m.consumerCredentialFields == nil {
		m.consumerCredentialFields = map[string]map[string]ConsumerCredentialField{}
	}
	fields := m.consumerCredentialFields[f.AppID]
	if fields == nil {
		fields = map[string]ConsumerCredentialField{}
		m.consumerCredentialFields[f.AppID] = fields
	}
	now := time.Now().UTC()
	prev, exists := fields[f.Name]
	if !exists && len(fields) >= api.ConsumerCredentialFieldsMax {
		return ConsumerCredentialField{}, &QuotaError{Kind: QuotaErrorKindConsumerCredentialFields,
			Limit: api.ConsumerCredentialFieldsMax, Observed: len(fields)}
	}
	f.CreatedAt, f.UpdatedAt = now, now
	if exists {
		f.CreatedAt = prev.CreatedAt
	}
	fields[f.Name] = f
	return f, nil
}

func (m *MemStore) ListConsumerCredentialFields(_ context.Context, accountID, appID string) ([]ConsumerCredentialField, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ConsumerCredentialField
	for _, f := range m.consumerCredentialFields[appID] {
		if f.AccountID == accountID {
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b ConsumerCredentialField) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

func (m *MemStore) DeleteConsumerCredentialField(_ context.Context, accountID, appID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.consumerCredentialFields[appID][name]
	if !ok || f.AccountID != accountID {
		return ErrNotFound
	}
	delete(m.consumerCredentialFields[appID], name)
	for _, values := range m.consumerCredentials {
		if c, ok := values[name]; ok && c.AppID == appID {
			delete(values, name)
		}
	}
	return nil
}

func (m *MemStore) CountConsumerCredentials(_ context.Context, accountID, appID string) (map[string]int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]int{}
	for _, values := range m.consumerCredentials {
		for _, c := range values {
			if c.AccountID == accountID && c.AppID == appID {
				out[c.Name]++
			}
		}
	}
	return out, nil
}

func (m *MemStore) PutConsumerCredential(_ context.Context, c ConsumerCredential) (ConsumerCredential, error) {
	if err := validateConsumerCredential(c); err != nil {
		return ConsumerCredential{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.consumerCredentialFields[c.AppID][c.Name]
	if !ok || f.AccountID != c.AccountID {
		return ConsumerCredential{}, ErrNotFound
	}
	consumer, ok := m.apiConsumers[c.ConsumerID]
	if !ok || consumer.AccountID != c.AccountID || consumer.AppID != c.AppID {
		return ConsumerCredential{}, ErrNotFound
	}
	if m.consumerCredentials == nil {
		m.consumerCredentials = map[string]map[string]ConsumerCredential{}
	}
	values := m.consumerCredentials[c.ConsumerID]
	if values == nil {
		values = map[string]ConsumerCredential{}
		m.consumerCredentials[c.ConsumerID] = values
	}
	now := time.Now().UTC()
	c.CreatedAt, c.UpdatedAt = now, now
	if prev, ok := values[c.Name]; ok {
		c.CreatedAt = prev.CreatedAt
	}
	c.SealedValue = slices.Clone(c.SealedValue)
	values[c.Name] = c
	return c, nil
}

func (m *MemStore) DeleteConsumerCredential(_ context.Context, accountID, appID, consumerID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.consumerCredentials[consumerID][name]
	if !ok || c.AccountID != accountID || c.AppID != appID {
		return ErrNotFound
	}
	delete(m.consumerCredentials[consumerID], name)
	return nil
}

func (m *MemStore) ListConsumerCredentials(_ context.Context, accountID, appID, consumerID string) ([]ConsumerCredential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ConsumerCredential
	for _, name := range slices.Sorted(maps.Keys(m.consumerCredentials[consumerID])) {
		c := m.consumerCredentials[consumerID][name]
		if c.AccountID == accountID && c.AppID == appID {
			c.SealedValue = nil
			out = append(out, c)
		}
	}
	return out, nil
}
