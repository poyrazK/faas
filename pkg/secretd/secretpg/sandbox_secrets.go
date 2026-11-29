package secretpg

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg/sqlc"
)

// SandboxSecretsTarget implements secretd.SandboxSecretsStore
// (ADR-20261129120000 §1).
func (s *Store) SandboxSecretsTarget(ctx context.Context, sandboxID string) (secretd.SandboxSecretsTarget, error) {
	id, err := pgUUID(sandboxID)
	if err != nil {
		return secretd.SandboxSecretsTarget{}, secretd.ErrUnknownSandbox
	}
	row, err := s.q.SandboxSecretsTarget(ctx, s.db, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return secretd.SandboxSecretsTarget{}, secretd.ErrUnknownSandbox
	}
	if err != nil {
		return secretd.SandboxSecretsTarget{}, fmt.Errorf("secretpg: sandbox secrets: %w", err)
	}
	return secretd.SandboxSecretsTarget{AccountID: row.AccountID, NodeID: row.NodeID, PlacedNodeID: row.PlacedNodeID,
		State: row.State, Sealed: row.SecretsSealed}, nil
}

// RecordSandboxSecretOpen implements secretd.SandboxSecretsStore.
func (s *Store) RecordSandboxSecretOpen(ctx context.Context, nodeID, sandboxID string, entries int) error {
	node, err := pgUUID(nodeID)
	if err != nil {
		return err
	}
	id, err := pgUUID(sandboxID)
	if err != nil {
		return err
	}
	if err := s.q.InsertSandboxSecretOpenAudit(ctx, s.db, sqlc.InsertSandboxSecretOpenAuditParams{NodeID: node, SandboxSessionID: id,
		Entries: int32(min(entries, 1<<30))}); err != nil {
		return fmt.Errorf("secretpg: record sandbox open: %w", err)
	}
	return nil
}

var _ secretd.SandboxSecretsStore = (*Store)(nil)
