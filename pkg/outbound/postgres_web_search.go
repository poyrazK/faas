package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentsearch"
	agentsqlc "github.com/onebox-faas/faas/pkg/state/agents/sqlc"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// SearchBindingReady uses the same metadata-only lookup as version admission.
// Listing tools must never open a sealed credential.
func (a *PostgresAgentRuns) SearchBindingReady(ctx context.Context, run AgentRunIdentity, b agentsearch.Binding) (bool, error) {
	row, err := agentsqlc.New().AgentSearchIntegration(ctx, a.pool, agentsqlc.AgentSearchIntegrationParams{
		ID: b.IntegrationID, AccountID: run.AccountID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return row.HasKey != b.Anonymous && b.Match(row.Name, row.Origin, row.AllowedMethods, row.AllowedPathPrefixes), nil
}

func (a *PostgresAgentRuns) RecordWebSearchAttempt(ctx context.Context, accountID string, attempt WebSearchAttempt) error {
	id, err := uuid.Parse(accountID)
	if err != nil {
		return err
	}
	data, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	return sqlc.New().OperatorInsertAuditLog(ctx, a.pool, sqlc.OperatorInsertAuditLogParams{
		ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, Kind: "agent.web_search.attempt",
		AccountID: pgtype.UUID{Bytes: id, Valid: true}, Actor: pgtype.Text{String: "outboundd", Valid: true},
		ReceivedAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}, Data: data,
	})
}
