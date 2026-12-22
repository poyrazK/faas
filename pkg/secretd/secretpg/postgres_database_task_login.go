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

var _ secretd.PostgresDatabaseTaskLoginStore = (*Store)(nil)

// PostgresDatabaseTaskLogin implements secretd.PostgresDatabaseTaskLoginStore
// (ADR-20261204214006 amendment 2).
func (s *Store) PostgresDatabaseTaskLogin(ctx context.Context, taskID string) (secretd.PostgresDatabaseTaskLogin, error) {
	id, err := pgUUID(taskID)
	if err != nil {
		return secretd.PostgresDatabaseTaskLogin{}, secretd.ErrUnknownPostgresDatabaseTask
	}
	row, err := s.q.PostgresDatabaseTaskLogin(ctx, s.db, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return secretd.PostgresDatabaseTaskLogin{}, secretd.ErrUnknownPostgresDatabaseTask
	}
	if err != nil {
		return secretd.PostgresDatabaseTaskLogin{}, fmt.Errorf("secretpg: database task login: %w", err)
	}
	login := secretd.PostgresDatabaseTaskLogin{
		AccountID: uuid.UUID(row.AccountID.Bytes).String(), Status: row.Status,
		LeaseOwner: row.LeaseOwner.String, CancelRequested: row.CancelRequested,
		LoginDisabled: row.LoginDisabled, Ciphertext: row.CredentialCiphertext,
	}
	if row.LeaseToken.Valid {
		login.LeaseToken = uuid.UUID(row.LeaseToken.Bytes).String()
	}
	if row.LeaseExpiresAt.Valid {
		login.LeaseExpiresAt = row.LeaseExpiresAt.Time
	}
	return login, nil
}

// RecordPostgresDatabaseTaskLoginOpen implements
// secretd.PostgresDatabaseTaskLoginStore.
func (s *Store) RecordPostgresDatabaseTaskLoginOpen(ctx context.Context, nodeID, taskID string) error {
	node, err := pgUUID(nodeID)
	if err != nil {
		return err
	}
	task, err := pgUUID(taskID)
	if err != nil {
		return err
	}
	if err := s.q.InsertPostgresDatabaseTaskLoginOpenAudit(ctx, s.db, sqlc.InsertPostgresDatabaseTaskLoginOpenAuditParams{NodeID: node, TaskID: task}); err != nil {
		return fmt.Errorf("secretpg: record database task login open: %w", err)
	}
	return nil
}
