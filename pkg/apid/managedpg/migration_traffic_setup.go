package managedpg

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (p *MigrationPullRequests) saveTrafficSetup(ctx context.Context, row *sqlc.ManagedPostgresRehearsalPullRequest, root string, setup *api.PostgresMigrationTrafficSetup) {
	if setup == nil {
		return
	}
	raw, err := json.Marshal(setup)
	if err == nil {
		err = p.Runs.q.SavePostgresRehearsalPRTrafficSetup(ctx, p.Runs.pool, sqlc.SavePostgresRehearsalPRTrafficSetupParams{
			AppID: row.AppID, BindingID: row.BindingID, PrNumber: row.PrNumber, LeaseID: row.LeaseID,
			BaseSha: row.BaseSha, HeadSha: row.HeadSha, AppRoot: root, Setup: raw,
		})
	}
	if err != nil && p.Logger != nil {
		p.Logger.Warn("could not store PostgreSQL migration traffic setup", "app_id", row.AppID, "pr", row.PrNumber)
	}
}

func (p *MigrationPullRequests) populateTrafficSetup(ctx context.Context, row sqlc.ManagedPostgresRehearsalPullRequest, root string, view *api.PostgresMigrationPullRequest) (string, error) {
	if view.Status == "inactive" || view.BaseSHA == "" || view.HeadSHA == "" {
		return "", nil
	}
	view.TrafficSetup = missingTrafficSetup(root, view)
	raw, err := p.Runs.q.GetPostgresRehearsalPRTrafficSetup(ctx, p.Runs.pool, sqlc.GetPostgresRehearsalPRTrafficSetupParams{
		AppID: row.AppID, BindingID: row.BindingID, PrNumber: row.PrNumber,
		BaseSha: view.BaseSHA, HeadSha: view.HeadSHA, AppRoot: root,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var setup api.PostgresMigrationTrafficSetup
	if err := json.Unmarshal(raw, &setup); err != nil {
		return "", errors.New("stored PostgreSQL migration traffic setup is invalid")
	}
	if setup.Status == api.PostgresMigrationTrafficSetupEnabled {
		setup.Measurement = trafficMeasurementStatus(view)
	}
	view.TrafficSetup = &setup
	return fmt.Sprintf("/traffic_setup/%x", sha256.Sum256(raw)), nil
}

func missingTrafficSetup(root string, view *api.PostgresMigrationPullRequest) *api.PostgresMigrationTrafficSetup {
	if view.Traffic != nil || view.TrafficCoverage != nil || len(view.TrafficWorkloads) != 0 {
		// Older runs may have evidence without a separately retained setup.
		status, code := api.PostgresMigrationTrafficSetupEnabled, "traffic_workload_enabled"
		coverage := ""
		if view.TrafficCoverage != nil {
			coverage = view.TrafficCoverage.Mode
		}
		var names []string
		for _, workload := range view.TrafficWorkloads {
			names = append(names, workload.Name)
		}
		return &api.PostgresMigrationTrafficSetup{Status: status, Code: code, Revision: "base", Coverage: coverage, Workloads: names,
			Path: path.Join(root, postgresrehearsal.PRTrafficPath), NextAction: api.PostgresMigrationTrafficSetupAction(status, code),
			Measurement: trafficMeasurementStatus(view)}
	}
	status, code := api.PostgresMigrationTrafficSetupUnavailable, "traffic_setup_unavailable"
	switch view.Status {
	case "checking", "waiting":
		status, code = api.PostgresMigrationTrafficSetupChecking, "traffic_setup_checking"
	}
	return &api.PostgresMigrationTrafficSetup{Status: status, Code: code, NextAction: api.PostgresMigrationTrafficSetupAction(status, code)}
}

func trafficMeasurementStatus(view *api.PostgresMigrationPullRequest) *api.PostgresMigrationTrafficMeasurement {
	status, code := api.PostgresMigrationTrafficSetupUnavailable, "traffic_measurement_unavailable"
	switch {
	case view.Status == "queued" || view.Status == "running" || view.Status == "checking" || view.Status == "waiting":
		status, code = api.PostgresMigrationTrafficWaitingForRehearsal, view.Code
		if code == "" {
			code = "traffic_measurement_waiting"
		}
	case (view.TrafficCoverage != nil || len(view.TrafficWorkloads) != 0) && view.TrafficBudget != nil:
		if view.TrafficBudget.Status == "insufficient_evidence" {
			status, code = api.PostgresMigrationTrafficNotMeasured, view.TrafficBudget.Code
		} else {
			status, code = api.PostgresMigrationTrafficMeasured, "traffic_measurement_recorded"
		}
	case view.Traffic != nil && view.Traffic.Outcome == api.PostgresMigrationTrafficMeasured:
		status, code = api.PostgresMigrationTrafficMeasured, "traffic_measurement_recorded"
	case view.Traffic != nil && view.Traffic.Outcome == api.PostgresMigrationTrafficNotMeasured:
		status, code = api.PostgresMigrationTrafficNotMeasured, view.Traffic.Code
	case view.Status == "skipped" || view.Status == "blocked":
		status, code = api.PostgresMigrationTrafficNotMeasured, view.Code
	}
	if code == "" {
		code = "traffic_measurement_unavailable"
	}
	return &api.PostgresMigrationTrafficMeasurement{Status: status, Code: code,
		NextAction: api.PostgresMigrationTrafficMeasurementAction(status, code)}
}
