package secretpg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg/sqlc"
)

var _ secretd.AgentRunCredentialStore = (*Store)(nil)

// AgentRunEgress implements secretd.AgentRunCredentialStore.
func (s *Store) AgentRunEgress(ctx context.Context, runID, leaseToken string) (secretd.AgentRunEgress, error) {
	run, err := pgUUID(runID)
	if err != nil {
		return secretd.AgentRunEgress{}, secretd.ErrNoAgentRunEgress
	}
	row, err := s.q.AgentRunEgress(ctx, s.db, sqlc.AgentRunEgressParams{RunID: run, LeaseToken: leaseToken})
	if errors.Is(err, pgx.ErrNoRows) {
		return secretd.AgentRunEgress{}, secretd.ErrNoAgentRunEgress
	}
	if err != nil {
		return secretd.AgentRunEgress{}, fmt.Errorf("secretpg: agent run egress: %w", err)
	}
	out := secretd.AgentRunEgress{AccountID: uuid.UUID(row.AccountID.Bytes).String(), Live: row.Live}
	if err := json.Unmarshal(row.Egress, &out.Egress); err != nil {
		return secretd.AgentRunEgress{}, fmt.Errorf("secretpg: decode agent run egress: %w", err)
	}
	return out, nil
}

// LinkedSecretGroupValueSealed implements secretd.AgentRunCredentialStore.
func (s *Store) LinkedSecretGroupValueSealed(ctx context.Context, accountID, appID, group, key string) (string, []byte, error) {
	account, err := pgUUID(accountID)
	if err != nil {
		return "", nil, secretd.ErrUnknownGroupValue
	}
	app, err := pgUUID(appID)
	if err != nil {
		return "", nil, secretd.ErrUnknownGroupValue
	}
	row, err := s.q.LinkedSecretGroupValueSealed(ctx, s.db, sqlc.LinkedSecretGroupValueSealedParams{AppID: app, AccountID: account, Name: group, Key: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, secretd.ErrUnknownGroupValue
	}
	if err != nil {
		return "", nil, fmt.Errorf("secretpg: linked secret group value: %w", err)
	}
	return uuid.UUID(row.GroupID.Bytes).String(), row.Ciphertext, nil
}
