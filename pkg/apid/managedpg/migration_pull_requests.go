package managedpg

import (
	"context"
	"errors"
	"log/slog"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type MigrationPullRequests struct {
	Runs *MigrationRehearsalStore
	Apps interface {
		AppByID(context.Context, string) (state.App, error)
		AccountByID(context.Context, string) (state.Account, error)
		GetGithubInstallBindingForApp(context.Context, string, string) (state.GitHubBinding, error)
	}
	Rollout Rollout
	Resolve func(context.Context, state.GitHubBinding, int64) (ci.PullRequestState, error)
	Source  func(context.Context, state.GitHubBinding, string, string, bool) (postgresrehearsal.PRSource, error)
	// SourceMajor verifies the app's live migration binding before returning the source version.
	SourceMajor func(ctx context.Context, accountID, appID, databaseID string) (int, error)
	Start       func(context.Context, state.App, api.PostgresMigrationRehearsalRequest, HostedMigrationOptions) (api.PostgresMigrationRehearsal, error)
	Publish     func(context.Context, state.GitHubBinding, state.App, ci.PullRequestState, api.PostgresMigrationPullRequest) error
	Logger      *slog.Logger
}

func (p *MigrationPullRequests) Track(ctx context.Context, binding state.GitHubBinding, number int64) error {
	return p.Runs.q.TrackPostgresRehearsalPullRequest(ctx, p.Runs.pool, sqlc.TrackPostgresRehearsalPullRequestParams{
		AppID: rehearsalUUID(binding.AppID), BindingID: rehearsalUUID(binding.BindingID), PrNumber: number,
	})
}

func (p *MigrationPullRequests) Get(ctx context.Context, app state.App, binding state.GitHubBinding, number int64) (api.PostgresMigrationPullRequest, error) {
	row, err := p.Runs.q.GetPostgresRehearsalPullRequest(ctx, p.Runs.pool, sqlc.GetPostgresRehearsalPullRequestParams{
		AppID: rehearsalUUID(app.ID), BindingID: rehearsalUUID(binding.BindingID), PrNumber: number,
	})
	untracked := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !untracked {
		return api.PostgresMigrationPullRequest{}, err
	}
	out := api.PostgresMigrationPullRequest{PR: number, App: app.Slug}
	pr, err := p.Resolve(ctx, binding, number)
	if untracked {
		if err != nil || ineligibleMigrationPR(binding, pr) != "" {
			return api.PostgresMigrationPullRequest{}, pgx.ErrNoRows
		}
		out.BaseSHA, out.HeadSHA = pr.BaseSHA, pr.HeadSHA
		out.Status, out.Code = "checking", "rehearsal_tracking_pending"
		out.TrafficSetup = missingTrafficSetup(app.RootDir, &out)
		completeTrafficBudget(&out)
		return out, nil
	}
	if err != nil {
		out.Status, out.Code = "unverified", "github_unavailable"
		return out, nil //nolint:nilerr // An unavailable GitHub lookup is part of the verdict.
	}
	out.BaseSHA, out.HeadSHA = pr.BaseSHA, pr.HeadSHA
	out.Status, out.Code = migrationPullRequestStatus(row, binding, pr, app.RootDir)
	if row.AttemptID.Valid && exposesMigrationRun(out.Status, out.Code) {
		run, err := p.Runs.get(ctx, app.AccountID, app.ID, uuid.UUID(row.AttemptID.Bytes).String())
		if errors.Is(err, pgx.ErrNoRows) {
			out.Status, out.Code = "expired", "rehearsal_evidence_expired"
		} else if err != nil {
			return api.PostgresMigrationPullRequest{}, err
		} else {
			out.Run = &run.PostgresMigrationRehearsal
			if _, err := p.populateLockProbe(ctx, &out); err != nil && p.Logger != nil {
				p.Logger.Warn("could not read PostgreSQL migration lock probe", "app_id", app.ID, "pr", number)
			}
			if _, err := p.populateTraffic(ctx, &out); err != nil && p.Logger != nil {
				p.Logger.Warn("could not read PostgreSQL migration traffic evidence", "app_id", app.ID, "pr", number)
			}
			out.Status, out.Code = managedRunConclusion(run.PostgresMigrationRehearsal)
			if code := p.rehearsalSourceCode(ctx, app.ID, run); code != "" {
				out.Status, out.Code = "waiting", code
			} else if retryableMigrationExecution(run.PostgresMigrationRehearsal) {
				out.Status = "waiting"
			}
			if (out.Status == "passed" || out.Status == "failed") && run.BaseSHA == out.BaseSHA && run.HeadSHA == out.HeadSHA {
				out.AppRoot = path.Clean(app.RootDir)
			}
		}
	}
	if _, err := p.populateLockRisks(ctx, row, app.RootDir, &out); err != nil && p.Logger != nil {
		p.Logger.Warn("could not read PostgreSQL migration lock advisories", "app_id", app.ID, "pr", number)
	}
	if _, err := p.populateTrafficSetup(ctx, row, app.RootDir, &out); err != nil && p.Logger != nil {
		p.Logger.Warn("could not read PostgreSQL migration traffic setup", "app_id", app.ID, "pr", number)
	}
	completeTrafficBudget(&out)
	p.populateWriterAttempt(ctx, app, &out)
	postgresrehearsal.AttachTrafficWorkloadReplayArgs(&out)
	postgresrehearsal.AttachHostedWriterVerifyArgs(&out)
	return out, nil
}

// migrationPRAttempt identifies the exact inputs, including the app's source
// directory. Include a delimiter before the root even for root-level apps so
// uncoupled receipts from older workers are refreshed once.
func migrationPRAttempt(row sqlc.ManagedPostgresRehearsalPullRequest, pr ci.PullRequestState, root string) pgtype.UUID {
	namespace := uuid.UUID(row.AttemptNamespace.Bytes)
	if row.AttemptGeneration > 0 {
		namespace = uuid.NewSHA1(namespace, []byte(strconv.FormatInt(row.AttemptGeneration, 10)))
	}
	attempt := uuid.NewSHA1(namespace, []byte(pr.BaseSHA+":"+pr.HeadSHA+":"+root))
	return pgtype.UUID{Bytes: attempt, Valid: true}
}

func migrationPullRequestStatus(row sqlc.ManagedPostgresRehearsalPullRequest, binding state.GitHubBinding, pr ci.PullRequestState, root string) (string, string) {
	if code := ineligibleMigrationPR(binding, pr); code != "" {
		return "inactive", code
	}
	if row.HeadSha == "" {
		return "checking", ""
	}
	if row.BaseSha != pr.BaseSHA || row.HeadSha != pr.HeadSHA {
		return "checking", "commit_pair_changed"
	}
	if row.AttemptID != migrationPRAttempt(row, pr, root) {
		return "checking", "rehearsal_source_changed"
	}
	if row.Status == "blocked" && retryableMigrationAdmission(row.Code) {
		return "waiting", row.Code
	}
	return row.Status, row.Code
}

func ineligibleMigrationPR(binding state.GitHubBinding, pr ci.PullRequestState) string {
	switch {
	case pr.State != "open":
		return "pull_request_closed"
	case pr.Draft:
		return "pull_request_draft"
	case pr.BaseBranch != binding.ProductionBranch:
		return "base_branch_not_configured"
	case pr.BaseRepositoryID != binding.RepoID || pr.HeadRepositoryID != binding.RepoID ||
		!strings.EqualFold(pr.BaseRepository, binding.RepoFullName) || !strings.EqualFold(pr.HeadRepository, binding.RepoFullName):
		return "repository_not_eligible"
	default:
		return ""
	}
}

func (p *MigrationPullRequests) Run(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		worked, err := p.next(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			p.Logger.Warn("managed PostgreSQL pull request rehearsal reconciliation failed", "err", err)
		}
		if worked && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (p *MigrationPullRequests) next(ctx context.Context) (bool, error) {
	row, err := p.Runs.q.ClaimPostgresRehearsalPullRequest(ctx, p.Runs.pool, pgtype.UUID{Bytes: uuid.New(), Valid: true})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	work, cancel := context.WithTimeout(ctx, 60*time.Second)
	delay, workErr := p.reconcile(work, &row)
	cancel()
	if workErr != nil {
		delay = 30 * time.Second
	}
	wake := pgtype.Timestamptz{Time: time.Now().Add(delay), Valid: delay >= 0}
	n, err := p.Runs.q.SavePostgresRehearsalPullRequest(ctx, p.Runs.pool, sqlc.SavePostgresRehearsalPullRequestParams{
		BaseSha: row.BaseSha, HeadSha: row.HeadSha, AttemptID: row.AttemptID, AttemptGeneration: row.AttemptGeneration, OptedIn: row.OptedIn,
		Status: row.Status, Code: row.Code, Published: row.Published, NextPollAt: wake,
		AppID: row.AppID, BindingID: row.BindingID, PrNumber: row.PrNumber, LeaseID: row.LeaseID, ObservedWakeVersion: row.WakeVersion,
	})
	if err == nil && n == 0 {
		err = errors.New("PostgreSQL pull request lease expired")
	}
	return true, errors.Join(err, workErr)
}

func (p *MigrationPullRequests) reconcile(ctx context.Context, row *sqlc.ManagedPostgresRehearsalPullRequest) (time.Duration, error) {
	app, err := p.Apps.AppByID(ctx, uuid.UUID(row.AppID.Bytes).String())
	if errors.Is(err, state.ErrNotFound) || err == nil && (!p.Rollout.Allows(app.AccountID) || app.PreviewOfSlug != "" || app.Status == state.AppDeleted) {
		return -1, nil
	}
	if err != nil {
		return 0, err
	}
	acct, err := p.Apps.AccountByID(ctx, app.AccountID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (!acct.Active() || !acct.EmailVerified()) {
		return -1, nil
	}
	if err != nil {
		return 0, err
	}
	binding, err := p.Apps.GetGithubInstallBindingForApp(ctx, app.ID, app.AccountID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (binding.BindingID != uuid.UUID(row.BindingID.Bytes).String() ||
		binding.AccountID != app.AccountID || binding.RepoID <= 0 || binding.ProductionBranch == "") {
		return -1, nil
	}
	if err != nil {
		return 0, err
	}
	pr, err := p.Resolve(ctx, binding, row.PrNumber)
	if err != nil {
		return 0, err
	}
	if code := ineligibleMigrationPR(binding, pr); code != "" {
		if row.OptedIn && row.HeadSha == pr.HeadSHA && code != "repository_not_eligible" {
			inactive := *row
			inactive.Status, inactive.Code = "inactive", code
			if err := p.publish(ctx, &inactive, binding, app, pr); err != nil {
				return 0, err
			}
			row.Published = inactive.Published
		}
		// An open draft or retargeted PR can become eligible again.
		if pr.State == "open" && code != "repository_not_eligible" {
			return 2 * time.Minute, nil
		}
		return -1, nil
	}

	attempt := migrationPRAttempt(*row, pr, app.RootDir)
	if row.AttemptID != attempt || row.BaseSha != pr.BaseSHA || row.HeadSha != pr.HeadSHA {
		resetMigrationPR(row, pr, app.RootDir)
		if row.OptedIn {
			// Publish the new pair's pending result before preparing its rehearsal.
			if err := p.publish(ctx, row, binding, app, pr); err != nil {
				return 0, err
			}
		}
		return 0, nil
	}
	var writersPending bool
	switch row.Status {
	case "checking", "waiting":
		p.prepare(ctx, row, binding, app, pr)
	case "queued", "running", "passed", "failed", "blocked", "expired":
		if row.Status == "blocked" && retryableMigrationAdmission(row.Code) {
			p.prepare(ctx, row, binding, app, pr)
		} else if exposesMigrationRun(row.Status, row.Code) {
			run, err := p.Runs.get(ctx, app.AccountID, app.ID, uuid.UUID(row.AttemptID.Bytes).String())
			switch {
			case errors.Is(err, pgx.ErrNoRows):
				row.Status, row.Code = "expired", "rehearsal_evidence_expired"
			case err != nil:
				return 0, err
			default:
				alreadyTerminal := row.Status == "passed" || row.Status == "failed"
				p.refreshMigrationAttempt(ctx, row, pr, app, run)
				if alreadyTerminal && (row.Status == "passed" || row.Status == "failed") {
					writersPending = p.reconcileWriterAttempt(ctx, binding, app, pr, run)
				}
			}
		}
	}

	if row.OptedIn {
		if err := p.publish(ctx, row, binding, app, pr); err != nil {
			return 0, err
		}
	}
	if writersPending {
		return 8 * time.Second, nil
	}
	switch row.Status {
	case "checking":
		return 0, nil
	case "queued", "running":
		return 8 * time.Second, nil
	case "waiting":
		return 30 * time.Second, nil
	case "skipped":
		if !row.OptedIn {
			return 5 * time.Minute, nil
		}
	}
	return time.Minute, nil
}

func resetMigrationPR(row *sqlc.ManagedPostgresRehearsalPullRequest, pr ci.PullRequestState, root string) {
	code := ""
	if row.HeadSha != "" {
		code = "commit_pair_changed"
		if row.BaseSha == pr.BaseSHA && row.HeadSha == pr.HeadSHA {
			code = "rehearsal_source_changed"
		}
	}
	// Previous opt-in authorizes updating the check on the same head while
	// the new source inputs are being read.
	row.OptedIn = row.OptedIn && row.HeadSha == pr.HeadSHA
	row.AttemptGeneration = 0
	row.BaseSha, row.HeadSha, row.AttemptID = pr.BaseSHA, pr.HeadSHA, migrationPRAttempt(*row, pr, root)
	row.Status, row.Code, row.Published = "checking", code, ""
}

func (p *MigrationPullRequests) prepare(ctx context.Context, row *sqlc.ManagedPostgresRehearsalPullRequest, binding state.GitHubBinding, app state.App, pr ci.PullRequestState) {
	// Look for a reservation first. This closes the lost-response window
	// between reserving the run and saving the pull request projection.
	attemptID := uuid.UUID(row.AttemptID.Bytes).String()
	run, err := p.Runs.get(ctx, app.AccountID, app.ID, attemptID)
	runExists := err == nil
	if runExists {
		row.OptedIn = true
		defer p.refreshMigrationAttempt(ctx, row, pr, app, run)
		// A previous pair can become current again and reuse its run.
		// Refresh its advisory if the current projection stored another pair.
		view := api.PostgresMigrationPullRequest{BaseSHA: pr.BaseSHA, HeadSHA: pr.HeadSHA}
		riskKey, readErr := p.populateLockRisks(ctx, *row, app.RootDir, &view)
		if readErr != nil {
			return
		}
		setupKey, readErr := p.populateTrafficSetup(ctx, *row, app.RootDir, &view)
		if readErr != nil || riskKey != "" && setupKey != "" {
			return
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		row.Status, row.Code = "waiting", "rehearsal_unavailable"
		return
	}
	base, err := p.Source(ctx, binding, pr.BaseSHA, app.RootDir, true)
	if err != nil {
		var finding *postgresrehearsal.PRInputError
		if errors.As(err, &finding) {
			p.saveTrafficSetup(ctx, row, app.RootDir, postgresrehearsal.DescribeTrafficSetup(app.RootDir, base, &finding.PRFinding, nil))
		}
		row.Status, row.Code = migrationSourceFailure(err)
		return
	}
	setup := postgresrehearsal.DescribeTrafficSetup(app.RootDir, base, nil, nil)
	var head postgresrehearsal.PRSource
	if base.Config != nil || setup == nil {
		head, err = p.Source(ctx, binding, pr.HeadSHA, app.RootDir, false)
		if err == nil && setup == nil {
			setup = postgresrehearsal.DescribeTrafficSetup(app.RootDir, base, nil, &head.CandidateTraffic)
		}
	}
	p.saveTrafficSetup(ctx, row, app.RootDir, setup)
	if base.Config == nil {
		row.Status, row.Code = "skipped", "repository_not_opted_in"
		return
	}
	row.OptedIn = true
	if err != nil {
		row.Status, row.Code = migrationSourceFailure(err)
		return
	}
	plan, err := postgresrehearsal.BuildNamedPRPlan(base, head, attemptID, pr.BaseSHA, pr.HeadSHA)
	switch {
	case errors.Is(err, postgresrehearsal.ErrPRNoMigration):
		row.Status, row.Code = "skipped", "no_new_migrations"
		return
	case errors.Is(err, postgresrehearsal.ErrPRHistoryChanged):
		row.Status, row.Code = "blocked", "migration_history_changed"
		return
	case errors.Is(err, postgresrehearsal.ErrPRPlanInvalid):
		row.Status, row.Code = "blocked", "invalid_rehearsal_plan"
		return
	case err != nil:
		row.Status, row.Code = "blocked", "invalid_rehearsal_source"
		return
	}
	risks, truncated := hostedMigrationLockRisks(base, head, app.RootDir)
	// A pair can move while the archives are streaming.
	live, err := p.Resolve(ctx, binding, row.PrNumber)
	if err != nil {
		row.Status, row.Code = "waiting", "github_unavailable"
		return
	}
	if live.BaseSHA != pr.BaseSHA || live.HeadSHA != pr.HeadSHA || ineligibleMigrationPR(binding, live) != "" {
		row.Status, row.Code = "waiting", "commit_pair_changed"
		return
	}
	currentApp, err := p.Apps.AppByID(ctx, app.ID)
	if err != nil || currentApp.AccountID != app.AccountID {
		row.Status, row.Code = "waiting", "rehearsal_unavailable"
		return
	}
	if currentApp.RootDir != app.RootDir {
		row.Status, row.Code = "waiting", "rehearsal_source_changed"
		return
	}
	if err := p.saveLockRisks(ctx, row, app.RootDir, risks, truncated); errors.Is(err, errMigrationPRLockRiskLease) || ctx.Err() != nil {
		row.Status, row.Code = "waiting", "rehearsal_unavailable"
		return
	} else if err != nil && p.Logger != nil {
		p.Logger.Warn("could not store PostgreSQL migration lock advisories", "app_id", app.ID, "pr", row.PrNumber)
	}
	if runExists {
		return
	}
	writerSetup, _ := postgresrehearsal.PlanHostedWriters(plan, head, app.RootDir)
	_, err = p.Start(ctx, currentApp, plan.Request, HostedMigrationOptions{
		WriterSetup:      writerSetup,
		LockProbe:        hostedLockProbePlan(base, head, app.RootDir, risks),
		Traffic:          hostedTrafficPlan(base, head, app.RootDir, risks, truncated),
		TrafficWorkloads: postgresrehearsal.PlanNamedTraffic(base.Traffic, postgresrehearsal.CandidateMigrationNames(base, head), app.RootDir, risks, truncated),
	})
	switch {
	case errors.Is(err, ErrMigrationRehearsalConflict):
		row.Status, row.Code = "waiting", "active_rehearsal_exists"
	case err == nil:
		// Read the stored evidence before publishing a verdict.
		row.Status, row.Code = "queued", ""
	default:
		row.Status, row.Code = "waiting", "rehearsal_unavailable"
		if problem := api.AsProblem(err); problem != nil {
			if retryableMigrationAdmission(problem.Code) {
				row.Code = problem.Code
			} else if problem.Code == "rehearsal_app_unavailable" {
				row.Status, row.Code = "blocked", problem.Code
			}
		}
	}
}

func retryableMigrationAdmission(code string) bool {
	return code == "rehearsal_migration_binding_required" || code == "rehearsal_database_unavailable"
}

func migrationSourceFailure(err error) (string, string) {
	if errors.Is(err, postgresrehearsal.ErrPRSourceInvalid) {
		return "blocked", "invalid_rehearsal_source"
	}
	return "waiting", "github_source_unavailable"
}

const rehearsalPostgresVersionChanged = "rehearsal_postgres_version_changed"

func (p *MigrationPullRequests) rehearsalSourceCode(ctx context.Context, appID string, run rehearsalRun) string {
	if run.Status != "passed" && (run.Status != "failed" || run.TestedPostgresMajor == 0) {
		return ""
	}
	major, err := p.SourceMajor(ctx, run.account, appID, run.SourceDatabaseID)
	if problem := api.AsProblem(err); problem != nil && problem.Code == "rehearsal_migration_binding_required" {
		return problem.Code
	}
	if err != nil || major <= 0 {
		if run.Status == "passed" {
			return "rehearsal_database_unavailable"
		}
		return ""
	}
	if int(run.TestedPostgresMajor) != major {
		return rehearsalPostgresVersionChanged
	}
	return ""
}

func (p *MigrationPullRequests) refreshMigrationAttempt(ctx context.Context, row *sqlc.ManagedPostgresRehearsalPullRequest, pr ci.PullRequestState, app state.App, run rehearsalRun) {
	row.Status, row.Code = managedRunConclusion(run.PostgresMigrationRehearsal)
	code := p.rehearsalSourceCode(ctx, app.ID, run)
	if code != "" {
		row.Status, row.Code = "waiting", code
		if code != rehearsalPostgresVersionChanged || run.CleanedAt == nil {
			return
		}
	} else {
		if !retryableMigrationExecution(run.PostgresMigrationRehearsal) || run.CleanedAt == nil {
			return
		}
		delay := time.Duration(min(row.AttemptGeneration, 4)+1) * time.Minute
		if time.Since(*run.CleanedAt) < delay {
			return
		}
		code = "rehearsal_retrying"
	}
	row.AttemptGeneration++
	row.AttemptID = migrationPRAttempt(*row, pr, app.RootDir)
	row.Status, row.Code = "checking", code
}

func retryableMigrationExecution(run api.PostgresMigrationRehearsal) bool {
	if run.Status == "expired" {
		return run.Code == "rehearsal_expired"
	}
	if run.Status == "failed" {
		switch run.Code {
		case "database_quota_exceeded", "database_not_ready", "provisioning_closed", "rehearsal_unavailable":
			return true
		}
	}
	return false
}

func managedRunConclusion(run api.PostgresMigrationRehearsal) (string, string) {
	if run.Status == "failed" {
		switch run.Code {
		case "database_quota_exceeded", "provider_unsupported", "database_not_ready", "provisioning_closed", "rehearsal_unavailable":
			return "blocked", run.Code
		}
	}
	return run.Status, run.Code
}

func exposesMigrationRun(status, code string) bool {
	switch status {
	case "queued", "running", "passed", "failed", "expired":
		return code != "rehearsal_evidence_expired"
	case "blocked":
		switch code {
		case "database_quota_exceeded", "provider_unsupported", "database_not_ready", "provisioning_closed", "rehearsal_unavailable":
			return true
		}
	}
	return false
}

func (p *MigrationPullRequests) publish(ctx context.Context, row *sqlc.ManagedPostgresRehearsalPullRequest, binding state.GitHubBinding, app state.App, pr ci.PullRequestState) error {
	view := api.PostgresMigrationPullRequest{PR: pr.Number, App: app.Slug, BaseSHA: pr.BaseSHA, HeadSHA: pr.HeadSHA, Status: row.Status, Code: row.Code}
	key := pr.BaseSHA + "/" + pr.HeadSHA + "/" + row.Status + "/" + row.Code
	riskKey, err := p.populateLockRisks(ctx, *row, app.RootDir, &view)
	if err != nil {
		return err
	}
	key += riskKey
	if row.AttemptID.Valid && exposesMigrationRun(row.Status, row.Code) {
		view.Run = &api.PostgresMigrationRehearsal{AppID: app.ID, RunID: uuid.UUID(row.AttemptID.Bytes).String()}
		key += "/" + view.Run.RunID
		probeKey, err := p.populateLockProbe(ctx, &view)
		if err != nil {
			return err
		}
		key += probeKey
		trafficKey, err := p.populateTraffic(ctx, &view)
		if err != nil {
			return err
		}
		key += trafficKey
		key += p.populateWriterAttempt(ctx, app, &view)
	}
	setupKey, err := p.populateTrafficSetup(ctx, *row, app.RootDir, &view)
	if err != nil && p.Logger != nil {
		p.Logger.Warn("could not read PostgreSQL migration traffic setup", "app_id", app.ID, "pr", row.PrNumber)
	}
	key += setupKey
	completeTrafficBudget(&view)
	if view.TrafficBudget != nil {
		key += "/traffic_budget/" + view.TrafficBudget.Code
	}
	if key == row.Published {
		return nil
	}
	if err := p.Publish(ctx, binding, app, pr, view); err != nil {
		return err
	}
	row.Published = key
	return nil
}
