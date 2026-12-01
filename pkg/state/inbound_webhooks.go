package state

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

type InboundWebhookProvider string

const (
	InboundWebhookProviderStripe  InboundWebhookProvider = "stripe"
	InboundWebhookProviderGeneric InboundWebhookProvider = "generic"
	// InboundWebhookProviderStandardWebhooks verifies the Standard Webhooks
	// scheme (webhook-id/-timestamp/-signature), which Svix also sends.
	InboundWebhookProviderStandardWebhooks InboundWebhookProvider = "standard_webhooks"
	InboundWebhookProviderGitHub           InboundWebhookProvider = "github"
	InboundWebhookProviderShopify          InboundWebhookProvider = "shopify"
)

// Known reports a provider apid can verify.
func (p InboundWebhookProvider) Known() bool {
	switch p {
	case InboundWebhookProviderStripe, InboundWebhookProviderGeneric, InboundWebhookProviderStandardWebhooks,
		InboundWebhookProviderGitHub, InboundWebhookProviderShopify:
		return true
	}
	return false
}

// strictEventID reports a provider whose event id must be printable ASCII
// without spaces (api.ValidInboundWebhookEventID). Stripe ids are checked by
// length only, as they always were.
func (p InboundWebhookProvider) strictEventID() bool {
	return p != InboundWebhookProviderStripe
}

// typeOutsideBody reports a provider whose event type is not all in the
// signed JSON body (it comes from a header), so a receipt's body hash also
// covers the type.
func (p InboundWebhookProvider) typeOutsideBody() bool {
	switch p {
	case InboundWebhookProviderGeneric, InboundWebhookProviderGitHub, InboundWebhookProviderShopify:
		return true
	}
	return false
}

type InboundWebhookEndpoint struct {
	ID                  string
	AppID               string
	AccountID           string
	Name                string
	Provider            InboundWebhookProvider
	TokenHash           []byte
	SigningSecretSealed []byte
	DeliveryPath        string
	Enabled             bool
	CreatedAt           time.Time
	UpdatedAt           time.Time
	// PreviousSigningSecretSealed is the secret a rotation replaced; it
	// still verifies deliveries until PreviousSigningSecretExpiresAt
	// (ADR-20261101093517). Empty when there is none.
	PreviousSigningSecretSealed    []byte
	PreviousSigningSecretExpiresAt *time.Time
}

// PreviousSigningSecretAt returns the previous sealed secret while its
// overlap window lasts at now, or nil.
func (e InboundWebhookEndpoint) PreviousSigningSecretAt(now time.Time) []byte {
	if len(e.PreviousSigningSecretSealed) == 0 || e.PreviousSigningSecretExpiresAt == nil || !e.PreviousSigningSecretExpiresAt.After(now) {
		return nil
	}
	return e.PreviousSigningSecretSealed
}

type UpdateInboundWebhookEndpointParams struct {
	SigningSecretSealed *[]byte
	DeliveryPath        *string
	Enabled             *bool
	// PreviousSecretUntil, set with SigningSecretSealed, keeps the secret
	// being replaced valid until this instant (ADR-20261101093517).
	PreviousSecretUntil *time.Time
}

type InboundWebhookQuotaScope string

const (
	InboundWebhookQuotaScopeApp     InboundWebhookQuotaScope = "app"
	InboundWebhookQuotaScopeAccount InboundWebhookQuotaScope = "account"
)

type InboundWebhookQuotaError struct {
	Scope    InboundWebhookQuotaScope
	Limit    int
	Observed int
}

func (e *InboundWebhookQuotaError) Error() string {
	return fmt.Sprintf("state: inbound webhook quota exceeded (scope=%s, limit=%d, observed=%d)", e.Scope, e.Limit, e.Observed)
}

// InboundWebhookStore is optional so older Store fakes remain source
// compatible. MemStore and PgStore both implement the complete contract.
type InboundWebhookStore interface {
	CreateInboundWebhookEndpointIfUnderQuota(context.Context, InboundWebhookEndpoint, api.Limits) (InboundWebhookEndpoint, error)
	ListInboundWebhookEndpointsForApp(context.Context, string) ([]InboundWebhookEndpoint, error)
	InboundWebhookEndpointByID(context.Context, string) (InboundWebhookEndpoint, error)
	InboundWebhookEndpointByTokenHash(context.Context, []byte) (InboundWebhookEndpoint, error)
	UpdateInboundWebhookEndpoint(context.Context, string, UpdateInboundWebhookEndpointParams) (InboundWebhookEndpoint, error)
	DeleteInboundWebhookEndpoint(context.Context, string) error
}

func (m *MemStore) CreateInboundWebhookEndpointIfUnderQuota(_ context.Context, in InboundWebhookEndpoint, limits api.Limits) (InboundWebhookEndpoint, error) {
	in.TokenHash = storedCredential(credTagInboundWebhook, in.TokenHash)
	m.mu.Lock()
	defer m.mu.Unlock()
	app, ok := m.apps[in.AppID]
	if !ok || app.Status == AppDeleted || app.AccountID != in.AccountID {
		return InboundWebhookEndpoint{}, ErrNotFound
	}
	if m.inboundWebhookEndpoints == nil {
		m.inboundWebhookEndpoints = make(map[string]InboundWebhookEndpoint)
	}
	subject := m.appBillingSubjectLocked(app.AccountID, app.ID)
	appCount, accountCount := 0, 0
	for _, endpoint := range m.inboundWebhookEndpoints {
		if endpoint.AppID == in.AppID {
			appCount++
			if endpoint.Name == in.Name {
				return InboundWebhookEndpoint{}, ErrConflict
			}
		}
		if m.countsTowardQuotaSubjectLocked(endpoint.AccountID, endpoint.AppID, subject) {
			accountCount++
		}
		if bytes.Equal(endpoint.TokenHash, in.TokenHash) {
			return InboundWebhookEndpoint{}, ErrConflict
		}
	}
	if limits.InboundWebhookPerApp <= 0 || appCount >= limits.InboundWebhookPerApp {
		return InboundWebhookEndpoint{}, &InboundWebhookQuotaError{Scope: InboundWebhookQuotaScopeApp, Limit: limits.InboundWebhookPerApp, Observed: appCount}
	}
	if limits.InboundWebhookPerAccount <= 0 || accountCount >= limits.InboundWebhookPerAccount {
		return InboundWebhookEndpoint{}, &InboundWebhookQuotaError{Scope: InboundWebhookQuotaScopeAccount, Limit: limits.InboundWebhookPerAccount, Observed: accountCount}
	}
	if in.ID == "" {
		in.ID = newID()
	}
	if in.DeliveryPath == "" {
		in.DeliveryPath = "/"
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = time.Now().UTC()
	}
	in.UpdatedAt = in.CreatedAt
	in.TokenHash = bytes.Clone(in.TokenHash)
	in.SigningSecretSealed = bytes.Clone(in.SigningSecretSealed)
	m.inboundWebhookEndpoints[in.ID] = in
	return in, nil
}

func (m *MemStore) ListInboundWebhookEndpointsForApp(_ context.Context, appID string) ([]InboundWebhookEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]InboundWebhookEndpoint, 0)
	for _, endpoint := range m.inboundWebhookEndpoints {
		if endpoint.AppID == appID {
			out = append(out, cloneInboundWebhookEndpoint(endpoint))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (m *MemStore) InboundWebhookEndpointByID(_ context.Context, id string) (InboundWebhookEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	endpoint, ok := m.inboundWebhookEndpoints[id]
	if !ok {
		return InboundWebhookEndpoint{}, ErrNotFound
	}
	return cloneInboundWebhookEndpoint(endpoint), nil
}

func (m *MemStore) InboundWebhookEndpointByTokenHash(_ context.Context, tokenHash []byte) (InboundWebhookEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, endpoint := range m.inboundWebhookEndpoints {
		if credentialIn(credTagInboundWebhook, tokenHash, endpoint.TokenHash) {
			app, exists := m.apps[endpoint.AppID]
			if !exists || app.Status == AppDeleted {
				return InboundWebhookEndpoint{}, ErrNotFound
			}
			return cloneInboundWebhookEndpoint(endpoint), nil
		}
	}
	return InboundWebhookEndpoint{}, ErrNotFound
}

func (m *MemStore) UpdateInboundWebhookEndpoint(_ context.Context, id string, params UpdateInboundWebhookEndpointParams) (InboundWebhookEndpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	endpoint, ok := m.inboundWebhookEndpoints[id]
	if !ok {
		return InboundWebhookEndpoint{}, ErrNotFound
	}
	if params.SigningSecretSealed != nil {
		if params.PreviousSecretUntil != nil && !bytes.Equal(endpoint.SigningSecretSealed, *params.SigningSecretSealed) {
			until := *params.PreviousSecretUntil
			endpoint.PreviousSigningSecretSealed = endpoint.SigningSecretSealed
			endpoint.PreviousSigningSecretExpiresAt = &until
		}
		endpoint.SigningSecretSealed = bytes.Clone(*params.SigningSecretSealed)
	}
	if params.DeliveryPath != nil {
		endpoint.DeliveryPath = *params.DeliveryPath
	}
	if params.Enabled != nil {
		endpoint.Enabled = *params.Enabled
	}
	endpoint.UpdatedAt = time.Now().UTC()
	m.inboundWebhookEndpoints[id] = endpoint
	return cloneInboundWebhookEndpoint(endpoint), nil
}

func (m *MemStore) DeleteInboundWebhookEndpoint(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.inboundWebhookEndpoints[id]; !ok {
		return ErrNotFound
	}
	delete(m.inboundWebhookEndpoints, id)
	delete(m.webhookWorkflowBindings, id)
	for key, receipt := range m.webhookWorkflowReceipts {
		if receipt.EndpointID == id {
			delete(m.webhookWorkflowReceipts, key)
		}
	}
	delete(m.exclusiveTriggerBindings, "inbound_webhook\x00"+id)
	m.deleteOperationWebhookEndpointLocked(id)
	for bindingID, binding := range m.workflowCallbackWebhookBindings {
		if binding.EndpointID == id {
			delete(m.workflowCallbackWebhookBindings, bindingID)
		}
	}
	return nil
}

func cloneInboundWebhookEndpoint(endpoint InboundWebhookEndpoint) InboundWebhookEndpoint {
	endpoint.TokenHash = bytes.Clone(endpoint.TokenHash)
	endpoint.SigningSecretSealed = bytes.Clone(endpoint.SigningSecretSealed)
	endpoint.PreviousSigningSecretSealed = bytes.Clone(endpoint.PreviousSigningSecretSealed)
	if endpoint.PreviousSigningSecretExpiresAt != nil {
		until := *endpoint.PreviousSigningSecretExpiresAt
		endpoint.PreviousSigningSecretExpiresAt = &until
	}
	return endpoint
}

const inboundWebhookEndpointColumns = `id, app_id, account_id, name, provider,
       token_hash, signing_secret_sealed, delivery_path, enabled,
       created_at, updated_at, previous_signing_secret_sealed,
       previous_signing_secret_expires_at`

type inboundWebhookEndpointScanner interface{ Scan(dest ...any) error }

func scanInboundWebhookEndpoint(row inboundWebhookEndpointScanner) (InboundWebhookEndpoint, error) {
	var endpoint InboundWebhookEndpoint
	var provider string
	err := row.Scan(
		&endpoint.ID, &endpoint.AppID, &endpoint.AccountID, &endpoint.Name, &provider,
		&endpoint.TokenHash, &endpoint.SigningSecretSealed, &endpoint.DeliveryPath,
		&endpoint.Enabled, &endpoint.CreatedAt, &endpoint.UpdatedAt,
		&endpoint.PreviousSigningSecretSealed, &endpoint.PreviousSigningSecretExpiresAt,
	)
	endpoint.Provider = InboundWebhookProvider(provider)
	return endpoint, err
}

func (s *PgStore) CreateInboundWebhookEndpointIfUnderQuota(ctx context.Context, in InboundWebhookEndpoint, limits api.Limits) (InboundWebhookEndpoint, error) {
	in.TokenHash = storedCredential(credTagInboundWebhook, in.TokenHash)
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return InboundWebhookEndpoint{}, fmt.Errorf("state: begin inbound webhook create: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Locking the app's billing owner serializes the per-account count across
	// concurrent creates on different apps.
	subject, accountID, err := lockQuotaSubjectTx(ctx, tx, in.AppID)
	if err != nil {
		return InboundWebhookEndpoint{}, err
	}
	if accountID != in.AccountID {
		return InboundWebhookEndpoint{}, ErrNotFound
	}
	var appCount, accountCount int
	if err := tx.QueryRow(ctx, `select count(*) from inbound_webhook_endpoints where app_id=$1`, in.AppID).Scan(&appCount); err != nil {
		return InboundWebhookEndpoint{}, fmt.Errorf("state: count inbound webhooks for app: %w", err)
	}
	if limits.InboundWebhookPerApp <= 0 || appCount >= limits.InboundWebhookPerApp {
		return InboundWebhookEndpoint{}, &InboundWebhookQuotaError{Scope: InboundWebhookQuotaScopeApp, Limit: limits.InboundWebhookPerApp, Observed: appCount}
	}
	if err := tx.QueryRow(ctx, `select count(*) from inbound_webhook_endpoints e
		join apps a on a.id=e.app_id left join orgs o on o.id=a.org_id
		where `+quotaSubjectSQL+`=$1::uuid and a.status <> 'deleted'`, subject).Scan(&accountCount); err != nil {
		return InboundWebhookEndpoint{}, fmt.Errorf("state: count inbound webhooks for account: %w", err)
	}
	if limits.InboundWebhookPerAccount <= 0 || accountCount >= limits.InboundWebhookPerAccount {
		return InboundWebhookEndpoint{}, &InboundWebhookQuotaError{Scope: InboundWebhookQuotaScopeAccount, Limit: limits.InboundWebhookPerAccount, Observed: accountCount}
	}
	row := tx.QueryRow(ctx, `insert into inbound_webhook_endpoints
		(app_id,account_id,name,provider,token_hash,signing_secret_sealed,delivery_path,enabled)
		values ($1,$2,$3,$4,$5,$6,$7,$8) returning `+inboundWebhookEndpointColumns,
		in.AppID, in.AccountID, in.Name, string(in.Provider), in.TokenHash,
		in.SigningSecretSealed, in.DeliveryPath, in.Enabled)
	endpoint, err := scanInboundWebhookEndpoint(row)
	if err != nil {
		if isUniqueViolation(err) {
			return InboundWebhookEndpoint{}, ErrConflict
		}
		return InboundWebhookEndpoint{}, fmt.Errorf("state: insert inbound webhook endpoint: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return InboundWebhookEndpoint{}, fmt.Errorf("state: commit inbound webhook endpoint: %w", err)
	}
	return endpoint, nil
}

func (s *PgStore) ListInboundWebhookEndpointsForApp(ctx context.Context, appID string) ([]InboundWebhookEndpoint, error) {
	rows, err := s.pool.Query(ctx, `select `+inboundWebhookEndpointColumns+` from inbound_webhook_endpoints where app_id=$1 order by created_at,id`, appID)
	if err != nil {
		return nil, fmt.Errorf("state: list inbound webhook endpoints: %w", err)
	}
	defer rows.Close()
	out := make([]InboundWebhookEndpoint, 0)
	for rows.Next() {
		endpoint, scanErr := scanInboundWebhookEndpoint(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("state: scan inbound webhook endpoint: %w", scanErr)
		}
		out = append(out, endpoint)
	}
	return out, rows.Err()
}

func (s *PgStore) InboundWebhookEndpointByID(ctx context.Context, id string) (InboundWebhookEndpoint, error) {
	endpoint, err := scanInboundWebhookEndpoint(s.pool.QueryRow(ctx, `select `+inboundWebhookEndpointColumns+` from inbound_webhook_endpoints where id=$1`, id))
	if err != nil {
		return InboundWebhookEndpoint{}, mapErr(err)
	}
	return endpoint, nil
}

func (s *PgStore) InboundWebhookEndpointByTokenHash(ctx context.Context, tokenHash []byte) (InboundWebhookEndpoint, error) {
	endpoint, err := firstCredential(ctx, credentialLookups(credTagInboundWebhook, tokenHash), func(ctx context.Context, value []byte) (InboundWebhookEndpoint, error) {
		endpoint, err := scanInboundWebhookEndpoint(s.pool.QueryRow(ctx, `select `+prefixedInboundWebhookEndpointColumns("w")+`
			from inbound_webhook_endpoints w
			join apps a on a.id=w.app_id and a.status <> 'deleted'
			where w.token_hash=$1`, value))
		return endpoint, mapErr(err)
	})
	if err != nil {
		return InboundWebhookEndpoint{}, err
	}
	// ADR 20261029202403: rewrite a plain or older-key hash on use.
	if next, stale := staleCredential(credTagInboundWebhook, tokenHash, endpoint.TokenHash); stale {
		if _, err := s.pool.Exec(ctx, `update inbound_webhook_endpoints set token_hash = $1 where id = $2 and token_hash = $3`, next, endpoint.ID, endpoint.TokenHash); err == nil {
			endpoint.TokenHash = next
		}
	}
	return endpoint, nil
}

func prefixedInboundWebhookEndpointColumns(alias string) string {
	parts := strings.Split(inboundWebhookEndpointColumns, ",")
	for i := range parts {
		parts[i] = alias + "." + strings.TrimSpace(parts[i])
	}
	return strings.Join(parts, ", ")
}

func (s *PgStore) UpdateInboundWebhookEndpoint(ctx context.Context, id string, params UpdateInboundWebhookEndpointParams) (InboundWebhookEndpoint, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return InboundWebhookEndpoint{}, fmt.Errorf("state: begin inbound webhook update: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	endpoint, err := scanInboundWebhookEndpoint(tx.QueryRow(ctx, `select `+inboundWebhookEndpointColumns+` from inbound_webhook_endpoints where id=$1 for update`, id))
	if err != nil {
		return InboundWebhookEndpoint{}, mapErr(err)
	}
	if params.SigningSecretSealed != nil {
		if params.PreviousSecretUntil != nil && !bytes.Equal(endpoint.SigningSecretSealed, *params.SigningSecretSealed) {
			// The row is locked FOR UPDATE above, so the secret read is
			// the one being replaced.
			until := *params.PreviousSecretUntil
			endpoint.PreviousSigningSecretSealed = endpoint.SigningSecretSealed
			endpoint.PreviousSigningSecretExpiresAt = &until
		}
		endpoint.SigningSecretSealed = *params.SigningSecretSealed
	}
	if params.DeliveryPath != nil {
		endpoint.DeliveryPath = *params.DeliveryPath
	}
	if params.Enabled != nil {
		endpoint.Enabled = *params.Enabled
	}
	previous := endpoint.PreviousSigningSecretSealed
	if previous == nil {
		previous = []byte{}
	}
	endpoint, err = scanInboundWebhookEndpoint(tx.QueryRow(ctx, `update inbound_webhook_endpoints
		set signing_secret_sealed=$2,delivery_path=$3,enabled=$4,
		    previous_signing_secret_sealed=$5,previous_signing_secret_expires_at=$6,updated_at=now()
		where id=$1 returning `+inboundWebhookEndpointColumns,
		id, endpoint.SigningSecretSealed, endpoint.DeliveryPath, endpoint.Enabled,
		previous, endpoint.PreviousSigningSecretExpiresAt))
	if err != nil {
		return InboundWebhookEndpoint{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return InboundWebhookEndpoint{}, fmt.Errorf("state: commit inbound webhook update: %w", err)
	}
	return endpoint, nil
}

func (s *PgStore) DeleteInboundWebhookEndpoint(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `delete from inbound_webhook_endpoints where id=$1`, id)
	if err != nil {
		return fmt.Errorf("state: delete inbound webhook endpoint: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

var _ InboundWebhookStore = (*MemStore)(nil)
var _ InboundWebhookStore = (*PgStore)(nil)
var _ error = (*InboundWebhookQuotaError)(nil)

func (e *InboundWebhookQuotaError) Is(target error) bool {
	_, ok := target.(*InboundWebhookQuotaError)
	return ok
}
