package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleaseEventRoutingWatchStore interface {
	DueReleaseEventRoutingWatches(context.Context, int) ([]string, error)
	SampleReleaseEventRoutingWatch(context.Context, string) error
	ListReleaseEventRoutingIncidents(context.Context, string, int) ([]api.ReleaseEventRoutingIncident, error)
}

func (s *PgStore) DueReleaseEventRoutingWatches(ctx context.Context, limit int) ([]string, error) {
	rows, err := sqlc.New().DueReleaseEventRoutingWatches(ctx, s.pool, int32(limit))
	return pgUUIDStrings(rows), err
}

func (s *PgStore) SampleReleaseEventRoutingWatch(ctx context.Context, id string) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New()
	windowID := mustPgUUID(id)
	if _, err := q.LockReleaseEventRoutingWatchOwners(ctx, tx, windowID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	window, err := q.LockReleaseEventRoutingWatch(ctx, tx, windowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	// Compare the actual serving subscriptions, including changes to the
	// publisher. Promotion's prospective publisher overlay is inapplicable.
	_, checkErr := evaluateReleaseEventRouting(ctx, tx, q, window.DeploymentID, window.AccountID, false)
	var drift *ReleaseEventHandlerRoutingDriftError
	if checkErr != nil && !errors.As(checkErr, &drift) {
		return fmt.Errorf("evaluate release event routing: %w", checkErr)
	}
	if err := q.SaveReleaseEventRoutingWatch(ctx, tx, sqlc.SaveReleaseEventRoutingWatchParams{
		WindowID: windowID, CheckedRevision: window.RoutingRevision, Healthy: checkErr == nil,
	}); err != nil {
		return err
	}
	// Missing proof cannot open an incident or confirm restoration.
	if drift == nil || drift.Code != "routing_evidence_unavailable" {
		if err := updateReleaseEventRoutingIncident(ctx, tx, q, window, drift); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func updateReleaseEventRoutingIncident(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, window sqlc.ServingReleaseEventRoutingWindow, drift *ReleaseEventHandlerRoutingDriftError) error {
	row, err := q.ReadOpenReleaseEventRoutingIncident(ctx, tx, window.WindowID)
	open := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var webhook string
	switch {
	case drift != nil && !open:
		row, err = q.OpenReleaseEventRoutingIncident(ctx, tx, sqlc.OpenReleaseEventRoutingIncidentParams{
			WindowID: window.WindowID, Code: drift.Code, Fixture: drift.Fixture, App: drift.App, SubscriptionID: drift.SubscriptionID,
		})
		webhook = api.ReleaseEventRoutingDriftWebhook
	case drift == nil && open:
		row, err = q.ResolveReleaseEventRoutingIncident(ctx, tx, row.ID)
		webhook = api.ReleaseEventRoutingRestoredWebhook
	default:
		return nil
	}
	if err != nil {
		return err
	}
	payload, err := json.Marshal(releaseEventRoutingIncident(row, uuidString(window.DeploymentID), window.Slug))
	if err != nil {
		return err
	}
	return q.EnqueueAppWebhookNotification(ctx, tx, sqlc.EnqueueAppWebhookNotificationParams{
		AccountID: uuidString(window.AccountID), AppID: uuidString(window.AppID), SourceID: uuidString(row.ID),
		Event: webhook, Payload: payload,
	})
}

func releaseEventRoutingIncident(row sqlc.ReleaseEventRoutingIncident, deployment, publisher string) api.ReleaseEventRoutingIncident {
	evidence := ReleaseEventHandlerRoutingDriftError{Code: row.Code, Fixture: row.Fixture, App: row.App, SubscriptionID: row.SubscriptionID}
	report := api.ReleaseEventRoutingIncident{
		ID: uuidString(row.ID), DeploymentID: deployment, Publisher: publisher, Code: row.Code, Fixture: row.Fixture,
		App: row.App, SubscriptionID: row.SubscriptionID, Reason: evidence.Error(), OpenedAt: row.OpenedAt.Time.UTC(),
	}
	if row.ResolvedAt.Valid {
		at := row.ResolvedAt.Time.UTC()
		report.ResolvedAt = &at
	}
	return report
}

func (s *PgStore) ListReleaseEventRoutingIncidents(ctx context.Context, deploymentID string, limit int) ([]api.ReleaseEventRoutingIncident, error) {
	rows, err := sqlc.New().ListReleaseEventRoutingIncidents(ctx, s.pool, sqlc.ListReleaseEventRoutingIncidentsParams{
		DeploymentID: mustPgUUID(deploymentID), PageLimit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	reports := make([]api.ReleaseEventRoutingIncident, 0, len(rows))
	for _, row := range rows {
		reports = append(reports, releaseEventRoutingIncident(row, deploymentID, ""))
	}
	return reports, nil
}
