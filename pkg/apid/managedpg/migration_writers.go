package managedpg

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state"
)

var errWriterRehearsal = errors.New("hosted writer rehearsal did not pass")

func (w *MigrationRehearsalWorker) executeWriters(ctx context.Context, run *rehearsalRun) error {
	work := run.plan.WriterWork
	evidence := run.writers
	if evidence == nil {
		return errWriterRehearsal
	}
	evidence.Status, evidence.Code = "incomplete", "writer_rehearsal_unavailable"
	if err := w.prepareDatabase(ctx, run); err != nil {
		return err
	}
	if run.TestedPostgresMajor != work.ExpectedMajor {
		evidence.Code = "writer_postgres_major_changed"
		return errWriterRehearsal
	}
	withRole := func(access managedpostgres.CredentialAccess) postgresrehearsal.SQLSession {
		return func(ctx context.Context, execute func(*pgx.Conn, string) error) error {
			return w.withSQL(ctx, run, access, execute)
		}
	}
	execution, status, code, cases, err := work.Execute(ctx, run.plan.PostgresMigrationRehearsalRequest, postgresrehearsal.SQLExecutionHooks{
		Migration: withRole(managedpostgres.CredentialMigration), Runtime: withRole(managedpostgres.CredentialReadWrite),
	})
	run.Step, run.BaseSmoke, run.HeadSmoke = execution.Phase, execution.BaseSmoke, execution.HeadSmoke
	evidence.Status, evidence.Code, evidence.Cases = status, code, cases
	if err != nil {
		return err
	}
	if status != "passed" {
		return errWriterRehearsal
	}
	return nil
}

// The primary smoke and traffic verdict is published before the advisory
// reserves a second database. Its cleanup releases the original reservation.
func (p *MigrationPullRequests) reconcileWriterAttempt(ctx context.Context, binding state.GitHubBinding, app state.App,
	pr ci.PullRequestState, primary rehearsalRun,
) bool {
	if primary.BaseSHA != pr.BaseSHA || primary.HeadSHA != pr.HeadSHA ||
		primary.TestedPostgresMajor < 15 || primary.TestedPostgresMajor > 18 {
		return false
	}
	evidence, _, err := p.Runs.readMigrationEvidence(ctx, app.ID, primary.RunID)
	if err != nil || evidence.Writers == nil || evidence.Writers.Status != "pending" {
		return false
	}
	id := postgresrehearsal.WriterRehearsalID(primary.RunID)
	run, err := p.Runs.get(ctx, app.AccountID, app.ID, id)
	if err == nil {
		return run.Status == "queued" || run.Status == "running"
	}
	if !errors.Is(err, pgx.ErrNoRows) || primary.CleanedAt == nil {
		return false
	}
	base, err := p.Source(ctx, binding, pr.BaseSHA, app.RootDir, true)
	if err != nil {
		return false
	}
	head, err := p.Source(ctx, binding, pr.HeadSHA, app.RootDir, false)
	if err != nil {
		return false
	}
	plan, err := postgresrehearsal.BuildNamedPRPlan(base, head, id, pr.BaseSHA, pr.HeadSHA)
	if err != nil || plan.Request.SourceDatabaseID != primary.SourceDatabaseID {
		return false
	}
	setup, work := postgresrehearsal.PlanHostedWriters(plan, head, app.RootDir)
	if work == nil || setup.Path != evidence.Writers.Path || setup.FixturePath != evidence.Writers.FixturePath {
		return false
	}
	live, err := p.Resolve(ctx, binding, pr.Number)
	if err != nil || live.BaseSHA != pr.BaseSHA || live.HeadSHA != pr.HeadSHA || ineligibleMigrationPR(binding, live) != "" {
		return false
	}
	current, err := p.Apps.AppByID(ctx, app.ID)
	if err != nil || current.AccountID != app.AccountID || current.RootDir != app.RootDir {
		return false
	}
	work.ExpectedMajor = primary.TestedPostgresMajor
	_, err = p.Start(ctx, current, plan.Request, HostedMigrationOptions{WriterSetup: setup, WriterWork: work})
	if err != nil && !errors.Is(err, ErrMigrationRehearsalConflict) && p.Logger != nil {
		p.Logger.Warn("could not reserve PostgreSQL staged writer rehearsal", "app_id", app.ID, "pr", pr.Number)
	}
	return err == nil
}

func (p *MigrationPullRequests) populateWriterAttempt(ctx context.Context, app state.App, view *api.PostgresMigrationPullRequest) string {
	setup := view.WriterCompatibility
	if view.Run == nil || (view.Status != "passed" && view.Status != "failed") {
		view.WriterCompatibility = nil
		return ""
	}
	if setup == nil || setup.Status != "pending" {
		return ""
	}
	run, err := p.Runs.get(ctx, app.AccountID, app.ID, postgresrehearsal.WriterRehearsalID(view.Run.RunID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ""
	}
	if err != nil || run.BaseSHA != view.BaseSHA || run.HeadSHA != view.HeadSHA ||
		view.Run.SourceDatabaseID != "" && run.SourceDatabaseID != view.Run.SourceDatabaseID {
		setup.Status, setup.Code = "incomplete", "writer_rehearsal_unavailable"
		return "/" + setup.Code
	}
	setup.RunID = run.RunID
	switch run.Status {
	case "queued", "running":
		setup.Code = "writer_rehearsal_" + run.Status
		return "/" + setup.Code
	case "expired":
		setup.Status, setup.Code = "incomplete", "writer_rehearsal_expired"
		return "/" + setup.Code
	}
	setup.Status, setup.Code = "incomplete", "writer_rehearsal_unavailable"
	evidence, raw, err := p.Runs.readMigrationEvidence(ctx, app.ID, run.RunID)
	if err != nil || evidence.Writers == nil || evidence.Writers.Status == "pending" {
		return "/" + setup.Code
	}
	report := evidence.Writers
	if report.Path != setup.Path || report.FixturePath != setup.FixturePath ||
		view.Run.TestedPostgresMajor != 0 && run.TestedPostgresMajor != 0 && run.TestedPostgresMajor != view.Run.TestedPostgresMajor {
		setup.Code = "writer_postgres_major_changed"
		return "/" + setup.Code
	}
	report.RunID, report.PostgresMajor = run.RunID, run.TestedPostgresMajor
	view.WriterCompatibility = report
	return fmt.Sprintf("/writers/%s/%x", run.RunID, sha256.Sum256(raw))
}
