package outbound

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

const ManagedAuthorizationSealNamespace = "outbound_authorization"
const ManagedAuthorizationMaxBytes = 8192

// PostgresSealedCredentialResolver decrypts a customer-owned credential only
// in outboundd. A database read on every request makes rotation/revocation
// effective without restart; the gateway never caches old plaintext.
type PostgresSealedCredentialResolver struct {
	pool          *pgxpool.Pool
	identities    []*agekey.Identity
	configuredIDs []string
}

func NewPostgresSealedCredentialResolver(pool *pgxpool.Pool, identities []*agekey.Identity, integrationIDs []string) (*PostgresSealedCredentialResolver, error) {
	if pool == nil || len(identities) == 0 {
		return nil, errors.New("outbound credential database and identity are required")
	}
	for _, identity := range identities {
		if identity == nil {
			return nil, errors.New("outbound credential identity is nil")
		}
	}
	allowed := make(map[string]struct{}, len(integrationIDs))
	for _, integrationID := range integrationIDs {
		id, err := uuid.Parse(integrationID)
		if err != nil {
			return nil, errors.New("outbound credential configured integration ID is invalid")
		}
		allowed[id.String()] = struct{}{}
	}
	configuredIDs := make([]string, 0, len(allowed))
	for id := range allowed {
		configuredIDs = append(configuredIDs, id)
	}
	return &PostgresSealedCredentialResolver{
		pool: pool, identities: append([]*agekey.Identity(nil), identities...), configuredIDs: configuredIDs,
	}, nil
}

func (r *PostgresSealedCredentialResolver) Authorization(ctx context.Context, integrationID string) (string, error) {
	id, err := uuid.Parse(integrationID)
	if err != nil {
		return "", errors.New("outbound credential integration ID is invalid")
	}
	var sealed []byte
	err = r.pool.QueryRow(ctx, `
		SELECT credential.authorization_sealed
		  FROM outbound_integration_credentials credential
		  JOIN outbound_integrations integration ON integration.id = credential.integration_id
		 WHERE credential.integration_id = $1 AND credential.account_id = integration.account_id
		   AND integration.enabled AND integration.provider_auth_mode = 'managed'
		   AND integration.credential_source = 'customer_sealed'
		   AND (integration.owner_kind = 'customer' OR integration.id::text = ANY($2::text[]))`, id, r.configuredIDs).Scan(&sealed)
	if err != nil {
		return "", fmt.Errorf("outbound credential unavailable: %w", err)
	}
	namespace, plaintext, err := secretbox.OpenBytesMulti(r.identities, sealed)
	if err != nil {
		return "", fmt.Errorf("outbound credential cannot be opened: %w", err)
	}
	defer func() {
		for i := range plaintext {
			plaintext[i] = 0
		}
	}()
	value := string(plaintext)
	if namespace != ManagedAuthorizationSealNamespace || !ValidManagedAuthorization(value) {
		return "", errors.New("outbound credential namespace or value is invalid")
	}
	return value, nil
}

// Authorizations returns the primary credential and every extra key of the
// integration's pool (ADR-991), primary first, then extra keys by age. Like
// Authorization it reads the database on every call, so a removed key stops
// being used at once.
func (r *PostgresSealedCredentialResolver) Authorizations(ctx context.Context, integrationID string) ([]ManagedKey, error) {
	id, err := uuid.Parse(integrationID)
	if err != nil {
		return nil, errors.New("outbound credential integration ID is invalid")
	}
	rows, err := r.pool.Query(ctx, `
		SELECT 'primary', credential.authorization_sealed, 0, credential.updated_at
		  FROM outbound_integration_credentials credential
		  JOIN outbound_integrations integration ON integration.id = credential.integration_id
		 WHERE credential.integration_id = $1 AND credential.account_id = integration.account_id
		   AND integration.enabled AND integration.provider_auth_mode = 'managed'
		   AND integration.credential_source = 'customer_sealed'
		   AND (integration.owner_kind = 'customer' OR integration.id::text = ANY($2::text[]))
		UNION ALL
		SELECT pool.id::text, pool.authorization_sealed, 1, pool.created_at
		  FROM outbound_integration_credential_keys pool
		  JOIN outbound_integrations integration ON integration.id = pool.integration_id
		 WHERE pool.integration_id = $1 AND pool.account_id = integration.account_id
		   AND integration.enabled AND integration.provider_auth_mode = 'managed'
		   AND integration.credential_source = 'customer_sealed'
		   AND (integration.owner_kind = 'customer' OR integration.id::text = ANY($2::text[]))
		 ORDER BY 3, 4, 1`, id, r.configuredIDs)
	if err != nil {
		return nil, fmt.Errorf("outbound credential unavailable: %w", err)
	}
	defer rows.Close()
	var keys []ManagedKey
	for rows.Next() {
		var keyID string
		var sealed []byte
		var position int
		var created time.Time
		if err := rows.Scan(&keyID, &sealed, &position, &created); err != nil {
			return nil, fmt.Errorf("outbound credential unavailable: %w", err)
		}
		namespace, plaintext, err := secretbox.OpenBytesMulti(r.identities, sealed)
		if err != nil {
			return nil, fmt.Errorf("outbound credential cannot be opened: %w", err)
		}
		value := string(plaintext)
		for i := range plaintext {
			plaintext[i] = 0
		}
		if namespace != ManagedAuthorizationSealNamespace || !ValidManagedAuthorization(value) {
			return nil, errors.New("outbound credential namespace or value is invalid")
		}
		keys = append(keys, ManagedKey{ID: keyID, Value: value})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("outbound credential unavailable: %w", err)
	}
	if len(keys) == 0 {
		return nil, errors.New("outbound credential unavailable: no keys")
	}
	return keys, nil
}

// TenantAuthorization opens a platform tenant's own key for a provider
// (ADR-20261222164500 slice 3). A suspended tenant has none.
func (r *PostgresSealedCredentialResolver) TenantAuthorization(ctx context.Context, accountID, tenantID, provider string) (string, error) {
	account, accountErr := uuid.Parse(accountID)
	tenant, tenantErr := uuid.Parse(tenantID)
	if accountErr != nil || tenantErr != nil {
		return "", errors.New("tenant model key account or tenant ID is invalid")
	}
	var sealed []byte
	err := r.pool.QueryRow(ctx, `
		SELECT key.authorization_sealed
		  FROM platform_tenant_model_keys key
		  JOIN platform_tenants tenant ON tenant.id = key.tenant_id AND tenant.account_id = key.account_id
		 WHERE key.account_id = $1 AND key.tenant_id = $2 AND key.provider = $3 AND tenant.status = 'active'`,
		account, tenant, provider).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrTenantModelKeyNotFound
	}
	if err != nil {
		return "", fmt.Errorf("tenant model key unavailable: %w", err)
	}
	namespace, plaintext, err := secretbox.OpenBytesMulti(r.identities, sealed)
	if err != nil {
		return "", fmt.Errorf("tenant model key cannot be opened: %w", err)
	}
	defer clear(plaintext)
	value := string(plaintext)
	if namespace != ManagedAuthorizationSealNamespace || !ValidManagedAuthorization(value) {
		return "", errors.New("tenant model key namespace or value is invalid")
	}
	return value, nil
}

var _ TenantModelKeyResolver = (*PostgresSealedCredentialResolver)(nil)
var _ ManagedCredentialResolver = (*PostgresSealedCredentialResolver)(nil)
var _ ManagedKeyPoolResolver = (*PostgresSealedCredentialResolver)(nil)
