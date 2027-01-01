package state

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// CustomerAgentWebhook is the one receiver a platform tenant sets itself, for
// what happens to the agents it uses (ADR-20261222164500 amendment 9).
type CustomerAgentWebhook struct {
	ID        string
	URL       string
	Events    []string
	CreatedAt time.Time
}

// CustomerAgentWebhookStore holds the receivers; apid writes them.
type CustomerAgentWebhookStore interface {
	// CustomerAgentWebhook is ErrNotFound when the tenant set none.
	CustomerAgentWebhook(ctx context.Context, accountID, tenantID string) (CustomerAgentWebhook, error)
	// PutCustomerAgentWebhook sets or replaces it. ErrConflict: another
	// receiver of the tenant has the URL. ErrNotFound: the tenant is not
	// active.
	PutCustomerAgentWebhook(ctx context.Context, accountID, tenantID string, in CustomerAgentWebhook, secretSealed []byte) (CustomerAgentWebhook, error)
	DeleteCustomerAgentWebhook(ctx context.Context, accountID, tenantID string) error
}

var _ CustomerAgentWebhookStore = (*PgStore)(nil)

func (s *PgStore) CustomerAgentWebhook(ctx context.Context, accountID, tenantID string) (CustomerAgentWebhook, error) {
	row, err := sqlc.New().GetCustomerAgentWebhook(ctx, s.pool, sqlc.GetCustomerAgentWebhookParams{AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID)})
	if err != nil {
		return CustomerAgentWebhook{}, fmt.Errorf("read the customer's webhook: %w", mapErr(err))
	}
	return CustomerAgentWebhook{ID: row.ID.String(), URL: row.TargetUrl, Events: row.EventFilter, CreatedAt: row.CreatedAt.Time.UTC()}, nil
}

func (s *PgStore) PutCustomerAgentWebhook(ctx context.Context, accountID, tenantID string, in CustomerAgentWebhook, secretSealed []byte) (CustomerAgentWebhook, error) {
	row, err := sqlc.New().PutCustomerAgentWebhook(ctx, s.pool, sqlc.PutCustomerAgentWebhookParams{AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID),
		TargetUrl: in.URL, SecretSealed: secretSealed, EventFilter: in.Events})
	if isUniqueViolation(err) {
		return CustomerAgentWebhook{}, ErrConflict
	}
	if err != nil {
		return CustomerAgentWebhook{}, fmt.Errorf("save the customer's webhook: %w", mapErr(err))
	}
	return CustomerAgentWebhook{ID: row.ID.String(), URL: row.TargetUrl, Events: row.EventFilter, CreatedAt: row.CreatedAt.Time.UTC()}, nil
}

func (s *PgStore) DeleteCustomerAgentWebhook(ctx context.Context, accountID, tenantID string) error {
	n, err := sqlc.New().DeleteCustomerAgentWebhook(ctx, s.pool, sqlc.DeleteCustomerAgentWebhookParams{AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID)})
	if err != nil {
		return fmt.Errorf("delete the customer's webhook: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
