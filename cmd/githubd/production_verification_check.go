package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/githubd"
)

func syncProductionVerificationCheck(ctx context.Context, pool *pgxpool.Pool, checks *githubd.ChecksAPI, deploymentID string) error {
	return checks.SyncProductionVerificationCheck(ctx, pool, deploymentID)
}
