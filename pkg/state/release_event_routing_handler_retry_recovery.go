package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routingHandlerRecoveryKey struct {
	SelectionID pgtype.UUID
	Position    int32
}

type routingHandlerRecoveryRoot struct {
	SelectionID       string    `json:"selection_id"`
	BatchID           string    `json:"batch_id"`
	Position          int32     `json:"position"`
	AcceptedAt        time.Time `json:"accepted_at"`
	RoutingGeneration int64     `json:"routing_generation"`
	ReplayID          string    `json:"replay_id"`
	ReplayCreatedAt   time.Time `json:"replay_created_at"`
	ReplayGeneration  int64     `json:"replay_generation"`
}

func readRoutingHandlerRetryRecoveries(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	rows []sqlc.ReadReleaseEventRoutingHandlerRetrySelectionsRow, now time.Time,
) (map[routingHandlerRecoveryKey]api.ReleaseEventRoutingHandlerRetryItemRecovery, error) {
	var roots []routingHandlerRecoveryRoot
	batches := make(map[pgtype.UUID]string)
	for _, row := range rows {
		if !row.ReplayInvocationID.Valid || !row.ReplayCreatedAt.Valid {
			continue
		}
		outcome, _ := observeRoutingHandlerRetrySelectionItem(row, now)
		if outcome != "failed" {
			continue
		}
		batch := uuidString(row.BatchID)
		batches[row.ID] = batch
		roots = append(roots, routingHandlerRecoveryRoot{
			SelectionID: uuidString(row.ID), BatchID: batch, Position: row.Position,
			AcceptedAt: row.AcceptedAt.Time, RoutingGeneration: row.RoutingGeneration,
			ReplayID: uuidString(row.ReplayInvocationID), ReplayCreatedAt: row.ReplayCreatedAt.Time,
			ReplayGeneration: row.LinkedReplayGeneration,
		})
	}
	if len(roots) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(roots)
	if err != nil {
		return nil, err
	}
	history, err := q.ReadReleaseEventRoutingHandlerRetryRecoveries(ctx, tx, sqlc.ReadReleaseEventRoutingHandlerRetryRecoveriesParams{
		Roots: encoded, AccountID: scope.AccountID,
	})
	if err != nil {
		return nil, err
	}
	deployment, incident := uuidString(scope.DeploymentID), uuidString(scope.IncidentID)
	recoveries := make(map[routingHandlerRecoveryKey]api.ReleaseEventRoutingHandlerRetryItemRecovery, len(history))
	for _, row := range history {
		batch, followup := batches[row.RootSelectionID], uuidString(row.FollowupSelectionID)
		recoveries[routingHandlerRecoveryKey{SelectionID: row.RootSelectionID, Position: row.Position}] = api.ReleaseEventRoutingHandlerRetryItemRecovery{
			Status: row.Status, FollowupSelectionID: followup, FollowupReplayInvocationID: uuidString(row.FollowupReplayID),
			FollowupResultsURL:   api.ReleaseEventRoutingHandlerRetrySelectionURL(deployment, incident, batch, followup),
			FollowupDashboardURL: api.ReleaseEventRoutingHandlerRetrySelectionDashboardURL(deployment, incident, batch, followup),
		}
	}
	return recoveries, nil
}

func applyRoutingHandlerRetryRecoveries(selection *api.ReleaseEventRoutingHandlerRetrySelection, id pgtype.UUID,
	recoveries map[routingHandlerRecoveryKey]api.ReleaseEventRoutingHandlerRetryItemRecovery,
) int {
	needsAttention := 0
	for i := range selection.Items {
		item := &selection.Items[i]
		if item.Outcome != "failed" {
			continue
		}
		recovery, ok := recoveries[routingHandlerRecoveryKey{SelectionID: id, Position: int32(item.Position - 1)}]
		if !ok {
			recovery.Status = api.ReleaseEventRoutingHandlerRetryFilterNeedsAttention
		}
		if recovery.Status != "recovered" {
			needsAttention++
		}
		item.Recovery = &recovery
	}
	return needsAttention
}
