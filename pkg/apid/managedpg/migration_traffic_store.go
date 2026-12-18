package managedpg

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type storedMigrationTraffic struct {
	postgresrehearsal.TrafficEvidence
	Workloads []storedMigrationTrafficWorkload          `json:"workloads,omitempty"`
	Writers   *api.PostgresMigrationWriterCompatibility `json:"writer_compatibility,omitempty"`
}

func (s *MigrationRehearsalStore) saveTraffic(ctx context.Context, run rehearsalRun) error {
	evidence := storedMigrationTraffic{Workloads: run.workloadTraffic, Writers: run.writers}
	if run.plan.Traffic != nil && len(run.plan.TrafficWorkloads) == 0 {
		evidence.TrafficEvidence = run.plan.Traffic.RetainEvidence(run.traffic)
	}
	raw, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	return s.q.SavePostgresMigrationTraffic(ctx, s.pool, sqlc.SavePostgresMigrationTrafficParams{
		AppID: rehearsalUUID(run.AppID), RunID: rehearsalUUID(run.RunID), Result: raw,
	})
}

func (p *MigrationPullRequests) populateTraffic(ctx context.Context, view *api.PostgresMigrationPullRequest) (string, error) {
	traffic, raw, err := p.Runs.readMigrationEvidence(ctx, view.Run.AppID, view.Run.RunID)
	if err != nil || raw == nil {
		return "", err
	}
	view.WriterCompatibility = traffic.Writers
	if len(traffic.Workloads) == 0 {
		view.Traffic, view.TrafficCoverage = traffic.PostgresMigrationTraffic, traffic.Coverage
		view.TrafficBudget = traffic.Evaluate()
	} else {
		for _, workload := range traffic.Workloads {
			view.TrafficWorkloads = append(view.TrafficWorkloads, postgresrehearsal.TrafficWorkloadResult(
				workload.Name, workload.PostgresMigrationTraffic, workload.Coverage, workload.Evaluate()))
		}
		budget := postgresrehearsal.EvaluateNamedTraffic(view.TrafficWorkloads)
		view.TrafficBudget = &budget
	}
	return fmt.Sprintf("/traffic/%x", sha256.Sum256(raw)), nil
}

func (s *MigrationRehearsalStore) readMigrationEvidence(ctx context.Context, app, run string) (storedMigrationTraffic, []byte, error) {
	var evidence storedMigrationTraffic
	raw, err := s.q.GetPostgresMigrationTraffic(ctx, s.pool, sqlc.GetPostgresMigrationTrafficParams{
		AppID: rehearsalUUID(app), RunID: rehearsalUUID(run),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return evidence, nil, nil
	}
	if err != nil {
		return evidence, nil, err
	}
	if err := json.Unmarshal(raw, &evidence); err != nil {
		return evidence, nil, errors.New("stored PostgreSQL migration evidence is invalid")
	}
	return evidence, raw, nil
}

// Only a current, completed rehearsal can produce a passing traffic budget.
// Pending states can still carry evidence from a prior attempt.
func completeTrafficBudget(view *api.PostgresMigrationPullRequest) {
	if view.Status != "passed" && view.Status != "failed" {
		view.TrafficCoverage, view.TrafficWorkloads = nil, nil
	}
	if !postgresrehearsal.ValidExpectedPair(view.BaseSHA, view.HeadSHA) || view.Status == "inactive" {
		view.TrafficBudget = nil
		return
	}
	code := api.PostgresMigrationTrafficSamplesMissing
	switch view.Status {
	case "checking", "waiting", "queued", "running":
		code = api.PostgresMigrationTrafficBudgetPending
	case "passed", "failed":
		if missingTrafficBudgetEvidence(view) {
			code = api.PostgresMigrationTrafficBudgetUnavailable
		} else if view.TrafficBudget != nil {
			return
		}
	case "skipped":
		if view.Code == "no_new_migrations" {
			code = api.PostgresMigrationTrafficNoMigrations
		}
	}
	if code == api.PostgresMigrationTrafficSamplesMissing && view.TrafficSetup != nil {
		switch view.TrafficSetup.Status {
		case api.PostgresMigrationTrafficSetupDisabled, api.PostgresMigrationTrafficSetupPendingBaseMerge, api.PostgresMigrationTrafficSetupInvalid:
			code = api.PostgresMigrationTrafficWorkloadRequired
		}
	}
	budget := api.DescribePostgresMigrationTrafficBudget(code)
	view.TrafficBudget = &budget
}

func missingTrafficBudgetEvidence(view *api.PostgresMigrationPullRequest) bool {
	setup := view.TrafficSetup
	if setup == nil {
		return false
	}
	if len(setup.Workloads) != 0 {
		return len(view.TrafficWorkloads) == 0 || view.TrafficBudget != nil && view.TrafficBudget.Status == "passed" &&
			!postgresrehearsal.HasNamedTrafficEvidence(setup, view.TrafficWorkloads)
	}
	return setup.Coverage == api.PostgresMigrationTrafficAllFlagged && view.TrafficCoverage == nil
}
