package promotion

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPromotionPostgresWriterEvidence(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	const appID, accountID, repository = "app-1", "account-1", "acme/orders"
	const root = "apps/orders"
	const primary = "3226f622-5923-4b47-b5f6-b1a645274070"
	request := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: "orders", PR: 42, Migration: root + "/migrations/002.sql", BaseSHA: base, HeadSHA: head,
	}
	for _, tc := range []struct {
		name, status, code string
		lookup             bool
		edit               func(*PostgresWriterTarget, *api.PostgresMigrationPullRequest)
		lookupErr          error
	}{
		{"pass", "passed", "writer_cases_passed", true, nil, nil},
		{"squash changed the source", "stale", "postgres_writer_source_commit_mismatch", false, func(t *PostgresWriterTarget, _ *api.PostgresMigrationPullRequest) {
			t.Source.CommitSHA = strings.Repeat("c", 40)
		}, nil},
		{"different destination release", "stale", "postgres_writer_destination_commit_mismatch", false, func(t *PostgresWriterTarget, _ *api.PostgresMigrationPullRequest) {
			t.Destination.CommitSHA = strings.Repeat("c", 40)
		}, nil},
		{"uploaded artifact", "blocked", "postgres_writer_release_identity_unavailable", false, func(t *PostgresWriterTarget, _ *api.PostgresMigrationPullRequest) {
			t.Source.Kind = state.DeploymentKindTarball
		}, nil},
		{"legacy split traffic", "blocked", "postgres_writer_release_identity_unavailable", false, func(t *PostgresWriterTarget, _ *api.PostgresMigrationPullRequest) {
			t.TargetReleaseSetID = ""
			t.Destination.TrafficPercent = 50
		}, nil},
		{"other repository", "blocked", "postgres_writer_repository_mismatch", false, func(t *PostgresWriterTarget, _ *api.PostgresMigrationPullRequest) {
			t.Destination.SourceURL = "https://codeload.github.com/acme/other/tar.gz/" + base
		}, nil},
		{"other source root", "blocked", "postgres_writer_source_root_mismatch", false, func(t *PostgresWriterTarget, _ *api.PostgresMigrationPullRequest) {
			t.Source.SourceRoot = "apps/other"
		}, nil},
		{"receipt missing", "insufficient_evidence", "postgres_writer_evidence_missing", true, nil, pgx.ErrNoRows},
		{"receipt read unavailable", "insufficient_evidence", "postgres_writer_evidence_unavailable", true, nil, errors.New("private details")},
		{"stale retained pair", "stale", "commit_pair_changed", true, func(_ *PostgresWriterTarget, r *api.PostgresMigrationPullRequest) {
			r.HeadSHA = strings.Repeat("c", 40)
			r.Run.HeadSHA = r.HeadSHA
		}, nil},
		{"other migration", "blocked", "writer_migration_mismatch", true, func(_ *PostgresWriterTarget, r *api.PostgresMigrationPullRequest) {
			r.WriterCompatibility.Path = root + "/migrations/003.sql"
		}, nil},
		{"failed writer case", "failed", "writer_cases_failed", true, func(_ *PostgresWriterTarget, r *api.PostgresMigrationPullRequest) {
			r.WriterCompatibility.Status, r.WriterCompatibility.Code = "failed", "writer_cases_failed"
			r.WriterCompatibility.Cases[0].Status = "failed"
			r.WriterCompatibility.Cases[0].Code = "writer_parity_mismatch"
			r.WriterCompatibility.Cases[0].Check = "parity"
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := PostgresWriterTarget{
				App: state.App{ID: appID, AccountID: accountID, Slug: "orders", RootDir: root},
				Source: state.Deployment{ID: "source-deployment", AppID: appID, Kind: state.DeploymentKindGitHub,
					Status: state.DeployLive, SourceRoot: root, SourceURL: "github://" + repository + "@" + head, CommitSHA: head},
				Destination: state.Deployment{ID: "target-deployment", AppID: appID, Kind: state.DeploymentKindGitHub,
					Status: state.DeployLive, SourceRoot: root, SourceURL: "https://codeload.github.com/" + repository + "/tar.gz/" + base, CommitSHA: base},
				SourceReleaseSetID: "source-set", TargetReleaseSetID: "target-set",
			}
			smoke := &api.PostgresMigrationSmoke{Status: "passed"}
			report := api.PostgresMigrationPullRequest{
				App: request.App, PR: request.PR, BaseSHA: base, HeadSHA: head, AppRoot: root, Status: "passed",
				Run: &api.PostgresMigrationRehearsal{RunID: primary, BaseSHA: base, HeadSHA: head,
					Status: "passed", Step: "complete", BaseSmoke: smoke, HeadSmoke: smoke, TestedPostgresMajor: 16},
				WriterCompatibility: &api.PostgresMigrationWriterCompatibility{
					Status: "passed", Code: postgresrehearsal.WriterGatePassed, Path: request.Migration,
					FixturePath: root + "/rehearsal/writers/002.json", RunID: postgresrehearsal.WriterRehearsalID(primary), PostgresMajor: 16,
					Cases: []api.PostgresMigrationWriterCase{{PostgresMigrationWriterCaseResult: api.PostgresMigrationWriterCaseResult{
						Name: "checkout", Status: "passed", Code: "writer_case_passed", RowsAffected: 1,
					}}},
				},
			}
			if tc.edit != nil {
				tc.edit(&target, &report)
			}
			binding := state.GitHubBinding{AppID: appID, AccountID: accountID, BindingID: "9926f622-5923-4b47-b5f6-b1a645274070",
				RepoFullName: repository, RepoID: 3, InstallID: 4, ProductionBranch: "main"}
			called := false
			result := CheckPostgresWriter(t.Context(), request, target,
				func(_ context.Context, app, owner string) (state.GitHubBinding, error) {
					if app != appID || owner != accountID {
						t.Fatalf("wrong binding scope: %s/%s", owner, app)
					}
					return binding, nil
				},
				func(_ context.Context, app state.App, linked state.GitHubBinding, pr int64, wantBase, wantHead string) (api.PostgresMigrationPullRequest, error) {
					called = true
					if app.ID != appID || linked.BindingID != binding.BindingID || pr != request.PR || wantBase != base || wantHead != head {
						t.Fatalf("wrong writer lookup identity: %s #%d %s %s", app.ID, pr, wantBase, wantHead)
					}
					return report, tc.lookupErr
				})
			if result.Status != tc.status || result.Code != tc.code || called != tc.lookup || result.Matches(request) != (tc.status == "passed") {
				t.Fatalf("lookup=%t unexpected verdict %+v", called, result)
			}
			if tc.status == "passed" && (result.Source.ReleaseSetID != "source-set" || result.Destination.DeploymentID != "target-deployment") {
				t.Fatalf("missing release identity: %+v", result)
			}
			if tc.code == "writer_cases_failed" && (len(result.Cases) != 1 || !slices.Contains(result.Cases[0].VerifyArgs, head) ||
				!slices.Contains(result.Cases[0].VerifyArgs, base)) {
				t.Fatalf("missing pinned rerun: %+v", result)
			}
		})
	}
}

func TestResolvePostgresWriterEvidenceUsesTheLiveDestination(t *testing.T) {
	base, head, moved := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	const repo = "acme/orders"
	app := state.App{ID: "app-1", AccountID: "account-1", Slug: "orders"}
	deployment := func(id, sha string) state.Deployment {
		return state.Deployment{ID: id, AppID: app.ID, CommitSHA: sha, SourceURL: "github://" + repo + "@" + sha,
			Kind: state.DeploymentKindGitHub, Status: state.DeployLive, TrafficPercent: 100}
	}
	target := PostgresWriterTarget{App: app, Source: deployment("source", head), Destination: deployment("destination", moved)}
	selection := api.ProjectPromotionPostgresWriterSelection{App: app.Slug, PR: 42, Migration: "migrations/002.sql"}
	evidence := ResolvePostgresWriterEvidence(selection, target)
	if !evidence.Valid() || evidence.Selection() != selection || evidence.BaseSHA != moved || evidence.HeadSHA != head {
		t.Fatalf("incorrect resolved evidence: %+v", evidence)
	}
	result := CheckPostgresWriter(t.Context(), evidence, target,
		func(context.Context, string, string) (state.GitHubBinding, error) {
			return state.GitHubBinding{AppID: app.ID, AccountID: app.AccountID, RepoFullName: repo, RepoID: 3, InstallID: 4,
				BindingID: "9926f622-5923-4b47-b5f6-b1a645274070", ProductionBranch: "main"}, nil
		},
		func(_ context.Context, _ state.App, _ state.GitHubBinding, pr int64, requestedBase, requestedHead string) (api.PostgresMigrationPullRequest, error) {
			if pr != selection.PR || requestedBase != moved || requestedHead != head {
				t.Fatalf("lookup used the wrong release pair: PR %d %s..%s", pr, requestedBase, requestedHead)
			}
			return api.PostgresMigrationPullRequest{App: app.Slug, PR: pr, BaseSHA: base, HeadSHA: head,
				Status: "stale", Code: "commit_pair_changed"}, nil
		},
	)
	if result.Status != "stale" || result.Code != "commit_pair_changed" || result.Destination.CommitSHA != moved ||
		result.RehearsalBaseSHA != base || result.RehearsalHeadSHA != head || result.Matches(evidence) {
		t.Fatalf("destination drift did not report both pairs: %+v", result)
	}
}
