package state

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

// consumerCredentialsNotify tells gatewayd an app's credential fields or a
// consumer's values changed (db.NotifyConsumerCredentialsChanged, payload:
// app id), so its cache drops the app at once (ADR-20261206150000).
const consumerCredentialsNotify = `select pg_notify('consumer_credentials_changed', $1::text)`

// notifyConsumerCredentials sends consumerCredentialsNotify after a write
// that already committed. A failure is not the caller's: the write stands,
// and gatewayd's cache expires within api.ConsumerCredentialStateCacheTTL.
func (s *PgStore) notifyConsumerCredentials(ctx context.Context, appID string) {
	_, _ = s.pool.Exec(ctx, consumerCredentialsNotify, appID)
}

const consumerCredentialFieldCols = `account_id::text, app_id::text, name, label, help_url, pattern, required, delivery, created_at, updated_at`

func scanConsumerCredentialField(row pgx.Row) (ConsumerCredentialField, error) {
	var f ConsumerCredentialField
	err := row.Scan(&f.AccountID, &f.AppID, &f.Name, &f.Label, &f.HelpURL, &f.Pattern, &f.Required, &f.Delivery, &f.CreatedAt, &f.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConsumerCredentialField{}, ErrNotFound
	}
	f.CreatedAt, f.UpdatedAt = f.CreatedAt.UTC(), f.UpdatedAt.UTC()
	return f, err
}

func (s *PgStore) PutConsumerCredentialField(ctx context.Context, f ConsumerCredentialField) (ConsumerCredentialField, error) {
	if err := validateConsumerCredentialField(f); err != nil {
		return ConsumerCredentialField{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ConsumerCredentialField{}, fmt.Errorf("begin consumer credential field: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// One app's declarations serialize, so the count holds.
	if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended('consumer-credential-fields:' || $1::text, 0))`, f.AppID); err != nil {
		return ConsumerCredentialField{}, fmt.Errorf("lock consumer credential fields: %w", err)
	}
	var owned bool
	if err := tx.QueryRow(ctx, `select exists(select 1 from apps where id = $1::uuid and account_id = $2::uuid)`, f.AppID, f.AccountID).Scan(&owned); err != nil {
		return ConsumerCredentialField{}, fmt.Errorf("check app: %w", err)
	}
	if !owned {
		return ConsumerCredentialField{}, ErrNotFound
	}
	var count int
	var exists bool
	if err := tx.QueryRow(ctx, `select count(*), coalesce(bool_or(name = $2), false) from consumer_credential_fields where app_id = $1::uuid`,
		f.AppID, f.Name).Scan(&count, &exists); err != nil {
		return ConsumerCredentialField{}, fmt.Errorf("count consumer credential fields: %w", err)
	}
	if !exists && count >= api.ConsumerCredentialFieldsMax {
		return ConsumerCredentialField{}, &QuotaError{Kind: QuotaErrorKindConsumerCredentialFields,
			Limit: api.ConsumerCredentialFieldsMax, Observed: count}
	}
	out, err := scanConsumerCredentialField(tx.QueryRow(ctx, `insert into consumer_credential_fields
		(account_id, app_id, name, label, help_url, pattern, required, delivery)
		values ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8)
		on conflict (app_id, name) do update set label = excluded.label, help_url = excluded.help_url,
			pattern = excluded.pattern, required = excluded.required, delivery = excluded.delivery, updated_at = now()
		returning `+consumerCredentialFieldCols,
		f.AccountID, f.AppID, f.Name, f.Label, f.HelpURL, f.Pattern, f.Required, f.Delivery))
	if err != nil {
		return ConsumerCredentialField{}, fmt.Errorf("put consumer credential field: %w", err)
	}
	if _, err := tx.Exec(ctx, consumerCredentialsNotify, f.AppID); err != nil {
		return ConsumerCredentialField{}, fmt.Errorf("notify consumer credential field: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ConsumerCredentialField{}, fmt.Errorf("commit consumer credential field: %w", err)
	}
	return out, nil
}

func (s *PgStore) ListConsumerCredentialFields(ctx context.Context, accountID, appID string) ([]ConsumerCredentialField, error) {
	if err := validateConsumerCredentialIDs(accountID, appID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `select `+consumerCredentialFieldCols+` from consumer_credential_fields
		where app_id = $1::uuid and account_id = $2::uuid order by name`, appID, accountID)
	if err != nil {
		return nil, fmt.Errorf("list consumer credential fields: %w", err)
	}
	defer rows.Close()
	var out []ConsumerCredentialField
	for rows.Next() {
		f, err := scanConsumerCredentialField(rows)
		if err != nil {
			return nil, fmt.Errorf("scan consumer credential field: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *PgStore) DeleteConsumerCredentialField(ctx context.Context, accountID, appID, name string) error {
	if err := validateConsumerCredentialIDs(accountID, appID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `delete from consumer_credential_fields where app_id = $1::uuid and account_id = $2::uuid and name = $3`,
		appID, accountID, name)
	if err != nil {
		return fmt.Errorf("delete consumer credential field: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.notifyConsumerCredentials(ctx, appID)
	return nil
}

func (s *PgStore) CountConsumerCredentials(ctx context.Context, accountID, appID string) (map[string]int, error) {
	if err := validateConsumerCredentialIDs(accountID, appID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `select name, count(*) from consumer_credentials
		where app_id = $1::uuid and account_id = $2::uuid group by name`, appID, accountID)
	if err != nil {
		return nil, fmt.Errorf("count consumer credentials: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return nil, fmt.Errorf("scan consumer credential count: %w", err)
		}
		out[name] = n
	}
	return out, rows.Err()
}

func (s *PgStore) PutConsumerCredential(ctx context.Context, c ConsumerCredential) (ConsumerCredential, error) {
	if err := validateConsumerCredential(c); err != nil {
		return ConsumerCredential{}, err
	}
	// The insert reads the field and the consumer in the same statement, so
	// a value is stored only for a declared field of one of the app's
	// consumers.
	out := ConsumerCredential{AccountID: c.AccountID, AppID: c.AppID, ConsumerID: c.ConsumerID, Name: c.Name, KeyID: c.KeyID}
	err := s.pool.QueryRow(ctx, `insert into consumer_credentials (account_id, app_id, consumer_id, name, sealed_value, key_id)
		select $1::uuid, $2::uuid, $3::uuid, $4, $5, $6
		where exists (select 1 from consumer_credential_fields where app_id = $2::uuid and account_id = $1::uuid and name = $4)
		  and exists (select 1 from api_consumers where id = $3::uuid and app_id = $2::uuid and account_id = $1::uuid)
		on conflict (consumer_id, name) do update set sealed_value = excluded.sealed_value, key_id = excluded.key_id, updated_at = now()
		where consumer_credentials.app_id = excluded.app_id and consumer_credentials.account_id = excluded.account_id
		returning created_at, updated_at`,
		c.AccountID, c.AppID, c.ConsumerID, c.Name, c.SealedValue, c.KeyID).Scan(&out.CreatedAt, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConsumerCredential{}, ErrNotFound
	}
	if err != nil {
		return ConsumerCredential{}, fmt.Errorf("put consumer credential: %w", err)
	}
	s.notifyConsumerCredentials(ctx, c.AppID)
	out.SealedValue = slices.Clone(c.SealedValue)
	out.CreatedAt, out.UpdatedAt = out.CreatedAt.UTC(), out.UpdatedAt.UTC()
	return out, nil
}

func (s *PgStore) DeleteConsumerCredential(ctx context.Context, accountID, appID, consumerID, name string) error {
	if err := validateConsumerCredentialIDs(accountID, appID, consumerID); err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `delete from consumer_credentials
		where consumer_id = $1::uuid and name = $2 and app_id = $3::uuid and account_id = $4::uuid`,
		consumerID, name, appID, accountID)
	if err != nil {
		return fmt.Errorf("delete consumer credential: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.notifyConsumerCredentials(ctx, appID)
	return nil
}

func (s *PgStore) ListConsumerCredentials(ctx context.Context, accountID, appID, consumerID string) ([]ConsumerCredential, error) {
	if err := validateConsumerCredentialIDs(accountID, appID, consumerID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `select name, key_id, created_at, updated_at from consumer_credentials
		where consumer_id = $1::uuid and app_id = $2::uuid and account_id = $3::uuid order by name`,
		consumerID, appID, accountID)
	if err != nil {
		return nil, fmt.Errorf("list consumer credentials: %w", err)
	}
	defer rows.Close()
	var out []ConsumerCredential
	for rows.Next() {
		c := ConsumerCredential{AccountID: accountID, AppID: appID, ConsumerID: consumerID}
		if err := rows.Scan(&c.Name, &c.KeyID, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan consumer credential: %w", err)
		}
		c.CreatedAt, c.UpdatedAt = c.CreatedAt.UTC(), c.UpdatedAt.UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PgStore) ConsumerCredentialSealed(ctx context.Context, accountID, appID, consumerID, name string) ([]byte, error) {
	if err := validateConsumerCredentialIDs(accountID, appID, consumerID); err != nil {
		return nil, err
	}
	var sealed []byte
	err := s.pool.QueryRow(ctx, `select sealed_value from consumer_credentials
		where consumer_id = $1::uuid and name = $2 and app_id = $3::uuid and account_id = $4::uuid`,
		consumerID, name, appID, accountID).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get consumer credential: %w", err)
	}
	return sealed, nil
}

// ConsumerSealedCredential is one stored consumer credential, listed for
// the consumer seal-domain re-seal after a key rotation
// (ADR-20261206150000 §2).
type ConsumerSealedCredential struct {
	AccountID  string
	ConsumerID string
	Name       string
	Sealed     []byte
	KeyID      string
}

// ListConsumerSealedCredentials pages through every stored consumer
// credential in (consumer_id, name) order after the given key.
func (s *PgStore) ListConsumerSealedCredentials(ctx context.Context, afterConsumerID, afterName string, limit int) ([]ConsumerSealedCredential, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	if afterConsumerID == "" {
		afterConsumerID = "00000000-0000-0000-0000-000000000000"
	}
	rows, err := s.pool.Query(ctx, `select account_id::text, consumer_id::text, name, sealed_value, key_id
		from consumer_credentials
		where (consumer_id, name) > ($1::uuid, $2::text)
		order by consumer_id, name limit $3`, afterConsumerID, afterName, limit)
	if err != nil {
		return nil, fmt.Errorf("state: list consumer sealed credentials: %w", err)
	}
	defer rows.Close()
	var out []ConsumerSealedCredential
	for rows.Next() {
		var c ConsumerSealedCredential
		if err := rows.Scan(&c.AccountID, &c.ConsumerID, &c.Name, &c.Sealed, &c.KeyID); err != nil {
			return nil, fmt.Errorf("state: scan consumer sealed credential: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ResealConsumerCredential replaces a stored value's envelope and key id
// for the consumer seal-domain re-seal, only while it still holds c.Sealed:
// a consumer who replaces or removes the value meanwhile wins. The
// plaintext is unchanged, so gatewayd is not notified.
func (s *PgStore) ResealConsumerCredential(ctx context.Context, c ConsumerSealedCredential, sealed []byte, kid string) (bool, error) {
	if len(c.Sealed) == 0 || len(sealed) == 0 || kid == "" {
		return false, errors.New("state: reseal consumer credential needs the old and new ciphertext and a key id")
	}
	tag, err := s.pool.Exec(ctx, `update consumer_credentials set sealed_value = $3, key_id = $4
		where consumer_id = $1::uuid and name = $2 and sealed_value = $5`,
		c.ConsumerID, c.Name, sealed, kid, c.Sealed)
	if err != nil {
		return false, fmt.Errorf("state: reseal consumer credential: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
