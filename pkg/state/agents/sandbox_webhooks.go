package agents

// Sandbox session webhooks (ADR-20261129090000): a session's own webhook is
// an app_webhooks row of scope sandbox_session. A trigger on
// sandbox_sessions queues its deliveries; the ADR-076 dispatcher sends them.

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxWebhook is a session's own webhook: its URL, the sandbox events it
// takes and, on admission, its sealed signing secret.
type SandboxWebhook struct {
	URL          string
	Events       []string
	SecretSealed []byte
}

// SandboxWebhook reads a session's own webhook without its secret, or
// ErrNotFound when the session has none.
func (s *Store) SandboxWebhook(ctx context.Context, accountID, id string) (SandboxWebhook, error) {
	if !isUUID(id) {
		return SandboxWebhook{}, ErrNotFound
	}
	row, err := s.q.GetSandboxSessionWebhook(ctx, s.pool, sqlc.GetSandboxSessionWebhookParams{SessionID: id, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxWebhook{}, ErrNotFound
	}
	if err != nil {
		return SandboxWebhook{}, fmt.Errorf("read sandbox session webhook: %w", err)
	}
	return SandboxWebhook{URL: row.TargetUrl, Events: row.EventFilter}, nil
}

// DeleteEndedSandboxWebhooks deletes at most batch webhooks of sessions
// that ended retentionDays ago with nothing left to deliver.
func (s *Store) DeleteEndedSandboxWebhooks(ctx context.Context, retentionDays, batch int) (int64, error) {
	n, err := s.q.DeleteEndedSandboxSessionWebhooks(ctx, s.pool, sqlc.DeleteEndedSandboxSessionWebhooksParams{
		RetentionDays: int32(retentionDays), Batch: int32(batch)})
	if err != nil {
		return 0, fmt.Errorf("delete ended sandbox session webhooks: %w", err)
	}
	return n, nil
}

// insertSandboxWebhook writes a's webhook, if any, in its admission
// transaction, after the session.
func (s *Store) insertSandboxWebhook(ctx context.Context, tx pgx.Tx, a SandboxAdmission, id string) error {
	if a.Webhook == nil {
		return nil
	}
	if err := s.q.InsertSandboxSessionWebhook(ctx, tx, sqlc.InsertSandboxSessionWebhookParams{AccountID: a.AccountID,
		TargetUrl: a.Webhook.URL, SecretSealed: a.Webhook.SecretSealed, Events: a.Webhook.Events, SessionID: id}); err != nil {
		return fmt.Errorf("insert sandbox session webhook: %w", err)
	}
	return nil
}
