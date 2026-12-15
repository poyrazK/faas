package postgresrehearsal

import (
	"context"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal/lockrisk"
)

const stagedWriterFixtureDir = "rehearsal/writers/"

func StagedWriterFixturePath(migration string) string {
	return stagedWriterFixtureDir + strings.TrimSuffix(path.Base(migration), ".sql") + ".json"
}

// HostedWriterWork is only retained in a queued, separate writer attempt.
type HostedWriterWork struct {
	Index         int    `json:"index"`
	Fixture       string `json:"fixture"`
	ExpectedMajor int16  `json:"expected_major"`
}

// PlanHostedWriters selects the first candidate file with a writer fixture
// in migration order. An eligible file without a fixture can show setup guidance.
func PlanHostedWriters(plan NamedPRPlan, head PRSource, root string) (*api.PostgresMigrationWriterCompatibility, *HostedWriterWork) {
	var missing *api.PostgresMigrationWriterCompatibility
	for index, name := range plan.HeadFiles {
		file := path.Join(root, "migrations", name)
		if !api.ValidPostgresMigrationLockRiskPath(file) {
			continue
		}
		fixture := StagedWriterFixturePath(file)
		raw, configured := head.WriterFixtures[fixture]
		if !configured && missing != nil {
			continue
		}
		change, _, code := lockrisk.ReviewColumnWidening(plan.Request.HeadMigrations[index], plan.Request.BaseMigrations)
		result := &api.PostgresMigrationWriterCompatibility{Path: file, FixturePath: path.Join(root, fixture)}
		if head.WriterFixturesTruncated && (configured || code == "" && change.Table != "") {
			result.Status, result.Code = "blocked", "writer_fixture_limit_exceeded"
			return result, nil
		}
		if !configured {
			if code == "" && change.Table != "" {
				result.Status, result.Code = "not_configured", "writer_cases_not_configured"
				missing = result
			}
			continue
		}
		result.Status = "blocked"
		switch {
		case code != "" || change.Table == "":
			result.Code = "writer_staged_change_unsupported"
		default:
			work := &HostedWriterWork{Index: index, Fixture: raw}
			_, _, _, err := work.prepare(plan.Request)
			switch {
			case err == nil:
				result.Status, result.Code = "pending", "writer_rehearsal_pending"
				return result, work
			case errors.Is(err, errPlanSQLSize):
				result.Code = "writer_staged_plan_too_large"
			default:
				result.Code = "invalid_writer_case_config"
			}
		}
		return result, nil
	}
	return missing, nil
}

func (w HostedWriterWork) prepare(request api.PostgresMigrationRehearsalRequest) (api.PostgresMigrationRehearsalRequest, StagedBackfill, []StagedWriterCase, error) {
	if w.Index < 0 || w.Index >= len(request.HeadMigrations) {
		return request, StagedBackfill{}, nil, ErrPRSourceInvalid
	}
	draft, _, code := lockrisk.ReviewColumnWidening(request.HeadMigrations[w.Index], request.BaseMigrations)
	if code != "" || draft.Table == "" {
		return request, StagedBackfill{}, nil, ErrPRSourceInvalid
	}
	cases, err := ParseStagedWriterCases([]byte(w.Fixture), draft)
	if err != nil {
		return request, StagedBackfill{}, nil, err
	}
	change := PlanStagedColumnChange(draft)
	request.HeadMigrations = slices.Clone(request.HeadMigrations)
	request.HeadMigrations[w.Index] = change.Stages[2].SQL
	if err := ValidatePlan(request); err != nil {
		return request, StagedBackfill{}, nil, err
	}
	return request, StagedBackfill{Change: &change, Target: w.Index, Count: len(request.HeadMigrations)}, cases, nil
}

// Execute stages the selected migration, checks both releases, and then runs
// the writers. The caller supplies sessions bound to this attempt's database.
func (w HostedWriterWork) Execute(ctx context.Context, request api.PostgresMigrationRehearsalRequest, hooks SQLExecutionHooks,
) (SQLExecution, string, string, []api.PostgresMigrationWriterCase, error) {
	request, backfill, cases, err := w.prepare(request)
	if err != nil {
		return SQLExecution{}, "blocked", "invalid_writer_case_config", nil, err
	}
	hooks.Candidate = func(ctx context.Context, conn *pgx.Conn, _ string, index int, sql string) error {
		if err := backfill.Prepare(ctx, conn, index); err != nil {
			return err
		}
		if err := backfill.Execute(ctx, conn, index, sql); err != nil {
			return err
		}
		return backfill.CheckParity(ctx, conn, index)
	}
	execution, err := ExecuteSQLPlan(ctx, request, hooks)
	if err != nil {
		code := "writer_staged_sql_failed"
		switch {
		case errors.Is(err, ErrStagedColumnCatalog), errors.Is(err, ErrStagedColumnTransaction):
			code = "writer_staged_catalog_unsupported"
		case errors.Is(err, ErrStagedBackfillFixture):
			code = "writer_backfill_fixture_required"
		case errors.Is(err, ErrStagedBackfillParity):
			code = "writer_backfill_incomplete"
		}
		return execution, "incomplete", code, nil, err
	}
	if _, _, failure := execution.SmokeFailure(); failure != nil {
		return execution, "failed", "writer_staged_smoke_failed", nil, nil
	}
	status, reports := RunStagedWriterCases(ctx, hooks.Runtime, *backfill.Change, backfill.Change.Stages[3].SQL, cases)
	return execution, status, "writer_cases_" + status, reports, nil
}

func RunStagedWriterCases(ctx context.Context, runtime SQLSession, change StagedColumnChange, parity string, cases []StagedWriterCase) (string, []api.PostgresMigrationWriterCase) {
	results := make([]api.PostgresMigrationWriterCase, 0, len(cases))
	status := "passed"
	for _, item := range cases {
		result := StagedWriterResult{Name: item.Name, Status: "unavailable", Code: "writer_session_unavailable"}
		if ctx.Err() != nil {
			result.Status, result.Code = "not_run", "writer_cases_incomplete"
		} else if err := runtime(ctx, func(conn *pgx.Conn, _ string) error {
			result = RunStagedWriterCase(ctx, conn, change, parity, item)
			return nil
		}); err != nil {
			result.SQLState = SQLState(err)
		}
		results = append(results, api.PostgresMigrationWriterCase{PostgresMigrationWriterCaseResult: result})
		if result.Status == "failed" {
			status = "failed"
		} else if result.Status != "passed" && status != "failed" {
			status = "incomplete"
		}
	}
	return status, results
}

// AttachHostedWriterVerifyArgs uses only identity and evidence verified by
// the live projection. Supplied SQL is never part of the result.
func AttachHostedWriterVerifyArgs(pr *api.PostgresMigrationPullRequest) {
	result := pr.WriterCompatibility
	if result == nil || !ValidExpectedPair(pr.BaseSHA, pr.HeadSHA) || pr.AppRoot == "" ||
		!ValidRunID(result.RunID) || result.PostgresMajor < 15 || result.PostgresMajor > 18 ||
		!api.ValidPostgresMigrationLockRiskPath(result.Path) || path.Dir(result.Path) != path.Join(pr.AppRoot, "migrations") ||
		result.FixturePath != path.Join(pr.AppRoot, StagedWriterFixturePath(result.Path)) {
		return
	}
	for i := range result.Cases {
		item := &result.Cases[i]
		if !api.ValidPostgresMigrationWorkloadName(item.Name) {
			continue
		}
		item.VerifyArgs = []string{"postgres", "migration", "suggest", "--root", pr.AppRoot,
			"--base-ref", pr.BaseSHA, "--head-ref", pr.HeadSHA, "--file", result.Path,
			"--verify", "--major", strconv.Itoa(int(result.PostgresMajor)), "--writer-case", item.Name, "--json"}
	}
}
