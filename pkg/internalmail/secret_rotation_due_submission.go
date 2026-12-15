package internalmail

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/jackc/pgx/v5"
	outboxq "github.com/onebox-faas/faas/pkg/apid/mailoutbox/sqlc"
)

// Secret rotation digests (ADR-20261205144951). Maild checks
// at submission that the account still exists, is not being deleted and has
// the address the notice was queued for; apid remains the outbox writer.

var errSecretRotationDueObsolete = errors.New("secret rotation due digest no longer applies")

type secretRotationDueSubmissionGateKey struct{}

type secretRotationDueSubmissionStore interface {
	shareSecretRotationDueAccount(context.Context, pgx.Tx, Recipient) error
}

func (s *PGStore) SecretRotationDueOutboxReady(ctx context.Context) error {
	return outboxq.New().SecretRotationDueDeliveryReady(ctx, s.pool)
}

func secretRotationDueMessage(m Message) bool {
	return m.ProducerID != "" && strings.HasPrefix(m.IdempotencyKey, "secret-rotation-due:")
}

func (s *Service) secretRotationDueSubmissionContext(ctx context.Context, m Message) (context.Context, error) {
	if !secretRotationDueMessage(m) {
		return ctx, nil
	}
	if !s.secretRotationDueOutboxEnabled() {
		return ctx, ErrDisabled
	}
	if _, ok := s.Store.(secretRotationDueSubmissionStore); !ok {
		return ctx, ErrInvalid
	}
	return context.WithValue(ctx, secretRotationDueSubmissionGateKey{}, s.secretRotationDueOutboxEnabled), nil
}

func (s *PGStore) shareSecretRotationDueAccount(ctx context.Context, tx pgx.Tx, r Recipient) error {
	row, err := outboxq.New().ShareSecretRotationDueSubmissionAccount(ctx, tx, outboxq.ShareSecretRotationDueSubmissionAccountParams{Namespace: s.namespace, ID: pgID(r.MessageID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return errSecretRotationDueObsolete
	}
	if err != nil {
		return err
	}
	from, err := mail.ParseAddress(row.FromAddress)
	if err != nil || !strings.EqualFold(from.Address, row.SenderAddress) ||
		(row.Status != "active" && row.Status != "past_due" && row.Status != "suspended") || row.DeletionRequestedAt.Valid ||
		!strings.EqualFold(row.Email, r.Address) {
		return errSecretRotationDueObsolete
	}
	return nil
}
