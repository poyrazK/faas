package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

func observeProjectRollbackRoute(ctx context.Context, pool *pgxpool.Pool, inv invalidator, raw, node string, session *trafficRuntimeSession, log *slog.Logger) {
	route, err := db.ParseDeploymentRouteChangedPayload(raw)
	if err != nil {
		log.Warn("gatewayd: bad project rollback route notification", "err", err)
		return
	}
	backend, ok := inv.(*gateway.PGBackend)
	if !ok || backend.HasProjectRollbackRoute(route.AppID, route.Generation) || !refreshDeploymentRoute(ctx, inv, route, log) {
		return
	}
	if route.TargetPercent != nil {
		if !backend.ProjectRollbackSplitInstalled(route.AppID, route.DeploymentID, route.PredecessorID, *route.TargetPercent) {
			return
		}
	} else if !backend.ProjectRollbackTargetInstalled(route.AppID, route.DeploymentID) {
		return
	}
	store := state.NewPgStore(pool)
	ackCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var expires time.Time
	if route.TargetPercent != nil {
		if session == nil {
			return
		}
		epoch, lost := session.current()
		if lost || epoch.Generation == 0 {
			return
		}
		expires, err = store.AcknowledgeProjectRollbackSplit(ackCtx, route, epoch)
	} else {
		expires, err = store.AcknowledgeProjectRollbackHTTPRoute(ackCtx, route, node)
	}
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			log.Warn("gatewayd: acknowledge project rollback route", "generation", route.Generation, "err", err)
		}
		return
	}
	if route.TargetPercent != nil {
		return
	}
	backend.WatchProjectRollbackRoute(route.AppID, route.DeploymentID, route.Generation, expires,
		func(ctx context.Context, started, succeeded time.Time) (bool, error) {
			recorded, err := store.RecordProjectRollbackHTTPResponse(ctx, route, node, started, succeeded)
			if err != nil {
				log.Warn("gatewayd: record project rollback response", "generation", route.Generation, "err", err)
			}
			return recorded, err
		})
}
