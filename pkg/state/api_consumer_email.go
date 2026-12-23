package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// APIConsumerEmailStore keeps a server's consumer email setting and its
// consumers' unsubscribes (ADR-20261209184217 §5). Optional, like the other
// pricing stores.
//
// The setting lives on the sign-up settings row but is written only here:
// a sign-up settings put replaces the row and never touches it.
type APIConsumerEmailStore interface {
	// APIConsumerEmailEnabled reports the app's setting. ErrNotFound when
	// the app has no sign-up settings.
	APIConsumerEmailEnabled(ctx context.Context, accountID, appID string) (bool, error)
	// SetAPIConsumerEmail turns the app's consumer email on or off.
	// Turning it on records when, so only changes accepted after that are
	// mailed. ErrNotFound when the app has no sign-up settings.
	SetAPIConsumerEmail(ctx context.Context, accountID, appID string, enabled bool) error
	// OptOutAPIConsumerEmail stops email to one of the app's consumers. It
	// is idempotent. ErrNotFound when the consumer is not the app's.
	OptOutAPIConsumerEmail(ctx context.Context, appID, consumerID string) error
	// APIConsumerEmailOptedOut reports whether the consumer unsubscribed.
	APIConsumerEmailOptedOut(ctx context.Context, appID, consumerID string) (bool, error)
}

var (
	_ APIConsumerEmailStore = (*MemStore)(nil)
	_ APIConsumerEmailStore = (*PgStore)(nil)
)

type apiConsumerEmailOptOutKey struct{ appID, consumerID string }

// APIConsumerEmailEnabled implements APIConsumerEmailStore.
func (m *MemStore) APIConsumerEmailEnabled(_ context.Context, accountID, appID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.apiConsumerSignupSettings[appID]; !ok || s.AccountID != accountID {
		return false, ErrNotFound
	}
	return m.apiConsumerEmail[appID], nil
}

// SetAPIConsumerEmail implements APIConsumerEmailStore.
func (m *MemStore) SetAPIConsumerEmail(_ context.Context, accountID, appID string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.apiConsumerSignupSettings[appID]; !ok || s.AccountID != accountID {
		return ErrNotFound
	}
	if m.apiConsumerEmail == nil {
		m.apiConsumerEmail = map[string]bool{}
		m.apiConsumerEmailSince = map[string]time.Time{}
	}
	if enabled && !m.apiConsumerEmail[appID] {
		m.apiConsumerEmailSince[appID] = time.Now().UTC()
	}
	m.apiConsumerEmail[appID] = enabled
	return nil
}

// OptOutAPIConsumerEmail implements APIConsumerEmailStore.
func (m *MemStore) OptOutAPIConsumerEmail(_ context.Context, appID, consumerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.apiConsumers[consumerID]
	if !ok || c.AppID != appID {
		return ErrNotFound
	}
	if m.apiConsumerEmailOptOuts == nil {
		m.apiConsumerEmailOptOuts = map[apiConsumerEmailOptOutKey]time.Time{}
	}
	key := apiConsumerEmailOptOutKey{appID, consumerID}
	if _, ok := m.apiConsumerEmailOptOuts[key]; !ok {
		m.apiConsumerEmailOptOuts[key] = time.Now().UTC()
	}
	return nil
}

// APIConsumerEmailOptedOut implements APIConsumerEmailStore.
func (m *MemStore) APIConsumerEmailOptedOut(_ context.Context, appID, consumerID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.apiConsumerEmailOptOuts[apiConsumerEmailOptOutKey{appID, consumerID}]
	return ok, nil
}

// APIConsumerEmailEnabled implements APIConsumerEmailStore.
func (s *PgStore) APIConsumerEmailEnabled(ctx context.Context, accountID, appID string) (bool, error) {
	if !apiConsumerEmailUUIDs(accountID, appID) {
		return false, ErrNotFound
	}
	var on bool
	err := s.pool.QueryRow(ctx, `select consumer_email from api_consumer_signup_settings
		where app_id = $1::uuid and account_id = $2::uuid`, appID, accountID).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("get consumer email setting: %w", err)
	}
	return on, nil
}

// SetAPIConsumerEmail implements APIConsumerEmailStore.
func (s *PgStore) SetAPIConsumerEmail(ctx context.Context, accountID, appID string, enabled bool) error {
	if !apiConsumerEmailUUIDs(accountID, appID) {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `update api_consumer_signup_settings set consumer_email = $3,
		consumer_email_since = case when not $3 then null when consumer_email then consumer_email_since else now() end,
		updated_at = now() where app_id = $1::uuid and account_id = $2::uuid`, appID, accountID, enabled)
	if err != nil {
		return fmt.Errorf("set consumer email setting: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// OptOutAPIConsumerEmail implements APIConsumerEmailStore.
func (s *PgStore) OptOutAPIConsumerEmail(ctx context.Context, appID, consumerID string) error {
	if !apiConsumerEmailUUIDs(appID, consumerID) {
		return ErrNotFound
	}
	var found int
	err := s.pool.QueryRow(ctx, `with c as (select id, app_id, account_id from api_consumers where id = $2::uuid and app_id = $1::uuid),
		ins as (insert into api_consumer_email_optouts (app_id, consumer_id, account_id)
			select app_id, id, account_id from c on conflict do nothing)
		select count(*) from c`, appID, consumerID).Scan(&found)
	if err != nil {
		return fmt.Errorf("opt out of consumer email: %w", err)
	}
	if found == 0 {
		return ErrNotFound
	}
	return nil
}

// APIConsumerEmailOptedOut implements APIConsumerEmailStore.
func (s *PgStore) APIConsumerEmailOptedOut(ctx context.Context, appID, consumerID string) (bool, error) {
	if !apiConsumerEmailUUIDs(appID, consumerID) {
		return false, nil
	}
	var out bool
	err := s.pool.QueryRow(ctx, `select exists (select 1 from api_consumer_email_optouts
		where app_id = $1::uuid and consumer_id = $2::uuid)`, appID, consumerID).Scan(&out)
	if err != nil {
		return false, fmt.Errorf("get consumer email opt-out: %w", err)
	}
	return out, nil
}

func apiConsumerEmailUUIDs(ids ...string) bool {
	for _, id := range ids {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	return true
}
