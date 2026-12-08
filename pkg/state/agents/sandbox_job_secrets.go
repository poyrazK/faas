package agents

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

type SandboxJobSecret struct {
	EnvironmentID string
	Key           string
	Ciphertext    []byte
	Version       int64
}

func (s *Store) FindSandboxJobSecret(ctx context.Context, account, environment, key string) (string, error) {
	id, err := s.q.FindSandboxJobSecret(ctx, s.pool, sqlc.FindSandboxJobSecretParams{
		AccountID: account, EnvironmentID: environment, SecretKey: key,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return id, err
}

func (s *Store) PutSandboxJobSecret(ctx context.Context, account, environment, key string, ciphertext []byte) (id string, version int64, err error) {
	err = s.locked(ctx, account, func(tx pgx.Tx) error {
		count, err := s.q.CountSandboxJobSecrets(ctx, tx, sqlc.CountSandboxJobSecretsParams{AccountID: account, EnvironmentID: environment})
		if err != nil {
			return err
		}
		if count >= api.SandboxJobSecretsPerEnvironment {
			_, err := s.q.FindSandboxJobSecret(ctx, tx, sqlc.FindSandboxJobSecretParams{AccountID: account, EnvironmentID: environment, SecretKey: key})
			if errors.Is(err, pgx.ErrNoRows) {
				return &LimitError{Limit: "SandboxJobSecretsPerEnvironment", Max: api.SandboxJobSecretsPerEnvironment, Observed: int(count) + 1}
			}
			if err != nil {
				return err
			}
		}
		row, err := s.q.PutSandboxJobSecret(ctx, tx, sqlc.PutSandboxJobSecretParams{
			AccountID: account, EnvironmentID: environment, SecretKey: key, Ciphertext: ciphertext,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		id, version = row.ID, row.Version
		return err
	})
	return id, version, err
}

func (s *Store) ReadSandboxJobSecret(ctx context.Context, account, binding string) (SandboxJobSecret, error) {
	row, err := s.q.ReadSandboxJobSecret(ctx, s.pool, sqlc.ReadSandboxJobSecretParams{AccountID: account, BindingID: binding})
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return SandboxJobSecret{
		EnvironmentID: row.EnvironmentID, Key: row.Key, Ciphertext: row.Ciphertext, Version: row.Version,
	}, err
}

// Revocation and rotation share the account lock, so recreating a revoked
// credential always grants a new binding ID.
func (s *Store) RevokeSandboxJobSecret(ctx context.Context, account, environment, key string) error {
	return s.locked(ctx, account, func(tx pgx.Tx) error {
		_, err := s.q.RevokeSandboxJobSecret(ctx, tx, sqlc.RevokeSandboxJobSecretParams{
			AccountID: account, EnvironmentID: environment, SecretKey: key,
		})
		return err
	})
}

func (s *Store) SandboxJobUsesSecrets(ctx context.Context, account, sandbox string) (bool, error) {
	if !isUUID(sandbox) {
		return false, nil
	}
	return s.q.SandboxJobUsesSecrets(ctx, s.pool, sqlc.SandboxJobUsesSecretsParams{AccountID: account, SandboxID: sandbox})
}
