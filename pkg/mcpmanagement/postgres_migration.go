package mcpmanagement

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

const getPostgresMigrationStatusTool = "gregale_get_postgres_migration_status"
const getManagedPostgresMigrationRunTool = "gregale_get_managed_postgres_migration_run"
const getPostgresMigrationPullRequestTool = "gregale_get_postgres_migration_pull_request"

type postgresMigrationStatusArgs struct {
	RunID   string `json:"run_id" jsonschema:"Exact run ID from the GitHub job summary or local report, including the GitHub attempt number"`
	Report  string `json:"report" jsonschema:"Contents of the rehearsal report.json artifact as a JSON string"`
	BaseSHA string `json:"base_sha,omitempty" jsonschema:"Expected full base commit SHA, paired with head_sha"`
	HeadSHA string `json:"head_sha,omitempty" jsonschema:"Expected full candidate commit SHA, paired with base_sha"`
}

func registerPostgresMigrationStatus(s *mcp.Server, m *management) {
	register(s, m, getPostgresMigrationStatusTool, "Inspect the supplied PostgreSQL migration report for an exact run and optional commit pair. Returns the previous and candidate runtime results, failed step and schema changes. Read-only; accepts artifact contents from the caller.", inspectPostgresMigrationStatus)
	if m.hasCapability(api.ScopeManagedPostgresRead) {
		register(s, m, getManagedPostgresMigrationRunTool, "Read an app's managed PostgreSQL rehearsal by run ID, with its current step, smoke results and database cleanup status. Requires postgres:read and access to the app. Read-only.", m.getManagedMigrationRun)
		register(s, m, getPostgresMigrationPullRequestTool, "Read the current managed PostgreSQL rehearsal, lock advisories, lock probe, staged writer compatibility, and traffic setup, measurements, and budget for an app's GitHub pull request. Use both expected commit SHAs for a required gate. Use require_writer_pass and writer_migration together for the staged writer gate. Requires postgres:read and access to the app. Read-only.", m.getPostgresMigrationPullRequest)
	}
}

type managedMigrationRunArgs struct {
	App     string `json:"app" jsonschema:"App slug that owns the managed rehearsal"`
	RunID   string `json:"run_id" jsonschema:"Exact managed rehearsal run UUID"`
	BaseSHA string `json:"base_sha,omitempty" jsonschema:"Expected base commit, paired with head_sha"`
	HeadSHA string `json:"head_sha,omitempty" jsonschema:"Expected candidate commit, paired with base_sha"`
}

func (m *management) getManagedMigrationRun(ctx context.Context, args managedMigrationRunArgs) (any, error) {
	id, err := uuid.Parse(args.RunID)
	if !api.ValidAppSlug(args.App) || err != nil || id == uuid.Nil || id.String() != args.RunID || (args.BaseSHA == "") != (args.HeadSHA == "") {
		return nil, invalid("invalid_argument", "provide an app slug, a managed run UUID, and both expected commits if either is supplied")
	}
	run, err := m.client.GetPostgresMigrationRehearsal(ctx, args.App, args.RunID)
	if err != nil {
		return nil, err
	}
	if run.RunID != args.RunID || args.BaseSHA != "" && (run.BaseSHA != args.BaseSHA || run.HeadSHA != args.HeadSHA) {
		return nil, invalid("rehearsal_mismatch", "the result does not match the requested run and commits")
	}
	return run, nil
}

type postgresMigrationPullRequestArgs struct {
	App                string `json:"app" jsonschema:"App slug that owns the managed rehearsal"`
	PR                 int64  `json:"pr" jsonschema:"Positive GitHub pull request number"`
	BaseSHA            string `json:"base_sha,omitempty" jsonschema:"Expected full base commit SHA, paired with head_sha"`
	HeadSHA            string `json:"head_sha,omitempty" jsonschema:"Expected full candidate commit SHA, paired with base_sha"`
	RequirePass        bool   `json:"require_pass,omitempty" jsonschema:"Include readiness for the exact commit pair. Requires base_sha and head_sha"`
	RequireTrafficPass bool   `json:"require_traffic_pass,omitempty" jsonschema:"Require both a passing rehearsal and a passing traffic budget. Requires base_sha and head_sha"`
	RequireWriterPass  bool   `json:"require_writer_pass,omitempty" jsonschema:"Require passing staged writer evidence. Requires writer_migration and both expected commit SHAs"`
	WriterMigration    string `json:"writer_migration,omitempty" jsonschema:"Repository-relative migrations/*.sql file required by require_writer_pass"`
}

type postgresMigrationPullRequestResult struct {
	api.PostgresMigrationPullRequest
	Readiness      *postgresrehearsal.PullRequestReadiness    `json:"readiness,omitempty"`
	FixSuggestions []postgresrehearsal.MigrationFixSuggestion `json:"fix_suggestions,omitempty"`
}

func (m *management) getPostgresMigrationPullRequest(ctx context.Context, args postgresMigrationPullRequestArgs) (any, error) {
	if !api.ValidAppSlug(args.App) || args.PR <= 0 || (args.BaseSHA == "") != (args.HeadSHA == "") {
		return nil, invalid("invalid_argument", "provide an app slug, a positive PR number, and both expected commits if either is supplied")
	}
	if args.RequireWriterPass && !api.ValidPostgresWriterMigrationPath(args.WriterMigration) || !args.RequireWriterPass && args.WriterMigration != "" {
		return nil, invalid("invalid_argument", "use require_writer_pass with writer_migration set to a repository-relative migrations/*.sql file")
	}
	gated := args.RequirePass || args.RequireTrafficPass || args.RequireWriterPass
	if gated && !postgresrehearsal.ValidExpectedPair(args.BaseSHA, args.HeadSHA) {
		return nil, invalid("invalid_argument", "required gates need both expected commits as full lowercase Git SHAs")
	}
	result, err := m.client.GetPostgresMigrationPullRequest(ctx, args.App, args.PR)
	if err != nil {
		return nil, err
	}
	if !result.Matches(args.App, args.PR, "", "") || !gated && !result.Matches(args.App, args.PR, args.BaseSHA, args.HeadSHA) {
		return nil, invalid("rehearsal_mismatch", "the result does not match the requested pull request and commits")
	}
	out := postgresMigrationPullRequestResult{
		PostgresMigrationPullRequest: result,
		FixSuggestions:               postgresrehearsal.MigrationFixSuggestions(result, args.BaseSHA, args.HeadSHA),
	}
	if gated {
		assessment := postgresrehearsal.AssessPullRequest(result, args.BaseSHA, args.HeadSHA)
		if args.RequireTrafficPass {
			assessment = assessment.RequireTrafficBudget()
		}
		if args.RequireWriterPass {
			assessment = assessment.RequireWriterCompatibility(args.WriterMigration)
		}
		out.PostgresMigrationPullRequest, out.Readiness = assessment.PostgresMigrationPullRequest, &assessment.Readiness
	}
	return out, nil
}

func inspectPostgresMigrationStatus(_ context.Context, args postgresMigrationStatusArgs) (any, error) {
	report, err := postgresrehearsal.Read(strings.NewReader(args.Report), args.RunID, args.BaseSHA, args.HeadSHA)
	if err != nil {
		return nil, invalid("invalid_migration_report", err.Error())
	}
	return report, nil
}
