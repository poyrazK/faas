package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func addDeployPostgresCapacity(ctx context.Context, client *api.Client, opts diffCLIOptions, app *api.AppResponse, pendingMode *string) {
	if opts.PostgresCandidate == nil || opts.Preview == nil {
		return
	}
	// Single-app deploy diff already rejects named environments before any
	// remote read. Use the same scope throughout the advisory.
	target := postgresdiagnosis.IncidentTarget{App: opts.Slug, Scope: api.DefaultEnvScope, Organization: client.ProjectOrganization()}
	if app != nil && app.Slug == opts.Slug {
		target.AppID = app.ID
	}
	if (app != nil && app.Manifest.EffectiveExecutionMode() != api.ExecutionModeRequest) ||
		(pendingMode != nil && *pendingMode != api.ExecutionModeRequest) {
		opts.Preview.PostgresCapacity = &postgresdiagnosis.RolloutCapacityPreview{
			App: target.App, AppID: target.AppID, Scope: target.Scope, Candidate: *opts.PostgresCandidate, Basis: "rollout_overlap", PoolMax: opts.PostgresPoolMax,
			CapacityFindings: postgresdiagnosis.CapacityFindings{Status: "unknown", Code: "rollout_mode_unverified",
				Detail: "This capacity check covers request-mode rollout overlap.", NextAction: "review_workload_rollout"},
		}
		return
	}
	opts.Preview.PostgresCapacity = postgresdiagnosis.ReadRolloutCapacity(ctx, client, target, nil, *opts.PostgresCandidate, opts.PostgresPoolMax)
}

func renderDeployPostgresCapacity(w io.Writer, preview *postgresdiagnosis.RolloutCapacityPreview) {
	_, _ = fmt.Fprintf(w, "  PostgreSQL rollout overlap: %s · %s\n", strings.ReplaceAll(preview.Status, "_", " "), preview.Detail)
	if preview.Code == "postgres_pool_max_unknown" {
		_, _ = fmt.Fprintln(w, "    Supply the candidate pool cap with --postgres-pool-max N.")
	} else if len(preview.Databases) == 0 && preview.NextAction != "" {
		_, _ = fmt.Fprintf(w, "    Next action: %s\n", strings.ReplaceAll(preview.NextAction, "_", " "))
	}
	for _, db := range preview.Databases {
		_, _ = fmt.Fprintf(w, "    %s: %d possible extra connections (%d replicas × %d per replica). %s\n", db.Database, db.AdditionalConnections, db.ExtraInstances, db.PoolMax, db.Detail)
		if h := db.ConnectionBudget.HeadroomConnections; h != nil {
			_, _ = fmt.Fprintf(w, "      Current headroom: %d connections\n", *h)
		}
		if expiry := db.ConnectionBudget.ExpiresAt; expiry != nil {
			_, _ = fmt.Fprintf(w, "      Budget expires: %s\n", expiry.Format(time.RFC3339))
		}
		_, _ = fmt.Fprintf(w, "      Next action: %s\n", strings.ReplaceAll(db.NextAction, "_", " "))
	}
}
