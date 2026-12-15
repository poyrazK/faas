package secretpg

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg/sqlc"
)

var _ secretd.SandboxCredentialStore = (*Store)(nil)

// SecretGroupValueSealed implements secretd.SandboxCredentialStore.
func (s *Store) SecretGroupValueSealed(ctx context.Context, accountID, group, key string) (string, []byte, error) {
	account, err := pgUUID(accountID)
	if err != nil {
		return "", nil, secretd.ErrUnknownGroupValue
	}
	row, err := s.q.SecretGroupValueSealed(ctx, s.db, sqlc.SecretGroupValueSealedParams{AccountID: account, Name: group, Key: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, secretd.ErrUnknownGroupValue
	}
	if err != nil {
		return "", nil, fmt.Errorf("secretpg: secret group value: %w", err)
	}
	return uuid.UUID(row.GroupID.Bytes).String(), row.Ciphertext, nil
}

// RecordSandboxCredentialSeal implements secretd.SandboxCredentialStore.
func (s *Store) RecordSandboxCredentialSeal(ctx context.Context, accountID, groupID, key, credentialSet, createdBy string) error {
	account, err := pgUUID(accountID)
	if err != nil {
		return err
	}
	group, err := pgUUID(groupID)
	if err != nil {
		return err
	}
	set, err := pgUUID(credentialSet)
	if err != nil {
		return err
	}
	if err := s.q.InsertSandboxCredentialSealAudit(ctx, s.db, sqlc.InsertSandboxCredentialSealAuditParams{AccountID: account,
		GroupID: group, Key: key, CredentialSet: set, CreatedBy: createdBy}); err != nil {
		return fmt.Errorf("secretpg: record sandbox credential seal: %w", err)
	}
	return nil
}
