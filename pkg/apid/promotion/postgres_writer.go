package promotion

import (
	"context"
	"errors"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state"
)

// PostgresWriterTarget contains the deployments already selected by the
// promotion planner. A release graph pins its member; a legacy route must
// have a single full-traffic deployment.
type PostgresWriterTarget struct {
	App                 state.App
	Source, Destination state.Deployment
	SourceReleaseSetID  string
	TargetReleaseSetID  string
	ResolveSourceRoot   func(context.Context, state.Deployment) (string, bool)
}

// ResolvePostgresWriterEvidence uses the deployments selected by the planner
// to construct the same pinned manifest accepted by promotion admission.
func ResolvePostgresWriterEvidence(selection api.ProjectPromotionPostgresWriterSelection, target PostgresWriterTarget) api.ProjectPromotionPostgresWriterEvidence {
	evidence := api.ProjectPromotionPostgresWriterEvidence{
		SchemaVersion: 1, App: selection.App, PR: selection.PR, Migration: selection.Migration,
	}
	if api.ValidPromotionWriterCommit(target.Source.CommitSHA) {
		evidence.HeadSHA = target.Source.CommitSHA
	}
	if api.ValidPromotionWriterCommit(target.Destination.CommitSHA) {
		evidence.BaseSHA = target.Destination.CommitSHA
	}
	return evidence
}

// RetainedPostgresWriterReader reads the rehearsal for one already-tracked commit pair.
type RetainedPostgresWriterReader func(context.Context, state.App, state.GitHubBinding, int64, string, string) (api.PostgresMigrationPullRequest, error)

func CheckPostgresWriter(ctx context.Context, evidence api.ProjectPromotionPostgresWriterEvidence, target PostgresWriterTarget,
	bindingForApp func(context.Context, string, string) (state.GitHubBinding, error),
	readEvidence RetainedPostgresWriterReader,
) api.ProjectPromotionPostgresWriterGate {
	gate := api.ProjectPromotionPostgresWriterGate{
		Evidence:    evidence,
		Source:      writerReleaseIdentity(target.Source, target.SourceReleaseSetID),
		Destination: writerReleaseIdentity(target.Destination, target.TargetReleaseSetID),
	}
	decide := func(status, code, next string) api.ProjectPromotionPostgresWriterGate {
		gate.Status, gate.Code, gate.NextStep = status, code, next
		return gate
	}
	if target.App.ID == "" || target.App.Slug != evidence.App {
		return decide("blocked", "postgres_writer_workload_not_found", "Choose a workload included in this project promotion.")
	}
	if !writerReleasePinned(target.Source, target.App.ID, target.SourceReleaseSetID) ||
		!writerReleasePinned(target.Destination, target.App.ID, target.TargetReleaseSetID) {
		return decide("blocked", "postgres_writer_release_identity_unavailable",
			"Select one live GitHub deployment with a full commit SHA in each environment.")
	}
	if target.Source.CommitSHA != evidence.HeadSHA {
		return decide("stale", "postgres_writer_source_commit_mismatch",
			"Use writer evidence for the commit running in the source environment. A squash-merged release may have a different commit.")
	}
	if target.Destination.CommitSHA != evidence.BaseSHA {
		return decide("stale", "postgres_writer_destination_commit_mismatch",
			"Use writer evidence whose base commit is the release currently serving the destination.")
	}
	if evidence.BaseSHA == evidence.HeadSHA {
		return decide("blocked", "postgres_writer_same_release_commit", "Select source and destination releases at different commits.")
	}
	binding, err := bindingForApp(ctx, target.App.ID, target.App.AccountID)
	if err != nil || binding.AppID != target.App.ID || binding.AccountID != target.App.AccountID || !ci.ValidID(binding.BindingID) ||
		binding.RepoID <= 0 || binding.InstallID <= 0 || binding.RepoFullName == "" || binding.ProductionBranch == "" {
		return decide("insufficient_evidence", "postgres_writer_binding_unavailable",
			"Restore the workload's GitHub binding and rerun promotion preflight.")
	}
	if !writerReleaseRepositoryMatches(target.Source, binding.RepoFullName) ||
		!writerReleaseRepositoryMatches(target.Destination, binding.RepoFullName) {
		return decide("blocked", "postgres_writer_repository_mismatch",
			"Use source and destination releases built from the GitHub repository linked to this workload.")
	}
	sourceRoot, destinationRoot := target.Source.SourceRoot, target.Destination.SourceRoot
	if target.ResolveSourceRoot != nil {
		var sourceOK, destinationOK bool
		sourceRoot, sourceOK = target.ResolveSourceRoot(ctx, target.Source)
		destinationRoot, destinationOK = target.ResolveSourceRoot(ctx, target.Destination)
		if !sourceOK || !destinationOK {
			return decide("insufficient_evidence", "postgres_writer_source_root_unverified",
				"Verify the original GitHub deployments for both releases. A copied release needs its retained promotion history.")
		}
	}
	root := path.Clean(target.App.RootDir)
	if path.Clean(sourceRoot) != root || path.Clean(destinationRoot) != root ||
		path.Dir(evidence.Migration) != path.Join(root, "migrations") {
		return decide("blocked", "postgres_writer_source_root_mismatch",
			"Use releases built from the linked workload's source directory and a migration inside that directory.")
	}
	projection, err := readEvidence(ctx, target.App, binding, evidence.PR, evidence.BaseSHA, evidence.HeadSHA)
	if errors.Is(err, pgx.ErrNoRows) {
		return decide("insufficient_evidence", "postgres_writer_evidence_missing",
			"Run the hosted PostgreSQL writer rehearsal for this pull request and exact commit pair.")
	}
	if err != nil || projection.App != evidence.App || projection.PR != evidence.PR {
		return decide("insufficient_evidence", "postgres_writer_evidence_unavailable",
			"Check the linked PostgreSQL rehearsal and retry promotion preflight.")
	}
	if (projection.BaseSHA != evidence.BaseSHA || projection.HeadSHA != evidence.HeadSHA) &&
		api.ValidPromotionWriterCommit(projection.BaseSHA) && api.ValidPromotionWriterCommit(projection.HeadSHA) {
		gate.RehearsalBaseSHA, gate.RehearsalHeadSHA = projection.BaseSHA, projection.HeadSHA
	}
	assessment := postgresrehearsal.AssessPullRequest(projection, evidence.BaseSHA, evidence.HeadSHA).RequireWriterCompatibility(evidence.Migration)
	if writer := assessment.WriterCompatibility; writer != nil && writer.Path == evidence.Migration &&
		assessment.Run != nil && postgresrehearsal.ValidRunID(writer.RunID) &&
		writer.RunID == postgresrehearsal.WriterRehearsalID(assessment.Run.RunID) {
		gate.WriterRunID = writer.RunID
		if assessment.Readiness.Passed || assessment.Readiness.Code == "writer_cases_failed" {
			gate.Cases = writer.Cases
		}
	}
	status, code := assessment.Readiness.Status, assessment.Readiness.Code
	switch {
	case assessment.Readiness.Passed:
		return decide(status, code, "Continue with the promotion preflight for these releases.")
	case status == "pending":
		return decide(status, code, "Wait for the hosted rehearsal for this commit pair, then rerun promotion preflight.")
	case status == "stale":
		return decide(status, code, "Select a tracked pull request with retained writer evidence for these exact releases.")
	case status == "expired":
		return decide(status, code, "Run a new writer rehearsal for these releases and repeat promotion preflight.")
	case code == "writer_cases_failed":
		return decide(status, code, "Review the failed writer case and use its commit-pinned verification command.")
	default:
		return decide(status, code, "Review the tracked pull request's smoke checks and staged writer evidence.")
	}
}

func writerReleaseIdentity(deployment state.Deployment, releaseSetID string) *api.ProjectPromotionPostgresWriterRelease {
	if deployment.ID == "" {
		return nil
	}
	release := &api.ProjectPromotionPostgresWriterRelease{ReleaseSetID: releaseSetID, DeploymentID: deployment.ID}
	if api.ValidPromotionWriterCommit(deployment.CommitSHA) {
		release.CommitSHA = deployment.CommitSHA
	}
	return release
}

func writerReleasePinned(deployment state.Deployment, appID, releaseSetID string) bool {
	return deployment.ID != "" && deployment.AppID == appID && deployment.Status == state.DeployLive &&
		deployment.Kind == state.DeploymentKindGitHub && api.ValidPromotionWriterCommit(deployment.CommitSHA) &&
		(releaseSetID != "" || deployment.TrafficPercent == 100)
}

func writerReleaseRepositoryMatches(deployment state.Deployment, repository string) bool {
	sha := deployment.CommitSHA
	return strings.EqualFold(deployment.SourceURL, "github://"+repository+"@"+sha) ||
		strings.EqualFold(deployment.SourceURL, "https://codeload.github.com/"+repository+"/tar.gz/"+sha)
}
