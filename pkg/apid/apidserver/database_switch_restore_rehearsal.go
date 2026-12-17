package apidserver

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// inspectRestoreSwitchRehearsal compares a private receipt with the proposed
// switch. The restore switch still performs its own admission checks.
func (s *server) inspectRestoreSwitchRehearsal(ctx context.Context, parent state.App, selection restoreSwitchSelection, id string, expected *api.DatabaseRestoreSwitchTarget) (api.DatabaseRestoreSwitchRehearsal, error) {
	evidence := api.DatabaseRestoreSwitchRehearsal{RunID: id}
	block := func(code, detail, action string) (api.DatabaseRestoreSwitchRehearsal, error) {
		evidence.Status, evidence.Code, evidence.Detail, evidence.NextAction = "blocked", code, detail, action
		return evidence, nil
	}
	const rerun = "Plan and run a new app recovery rehearsal for the current release, binding and restore point."
	store, ok := s.store.(appRehearsalStore)
	if !ok {
		return evidence, errors.New("app rehearsal store unavailable")
	}
	copyApp, err := s.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(id))
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return evidence, err
	}
	if err != nil || !ownsPostgresAppRehearsal(parent, copyApp) {
		return block("restore_rehearsal_not_found", "No rehearsal with this ID is available for the selected app.", "Use the run ID from this app's rehearsal receipt.")
	}
	replay := copyApp.Manifest.APISandboxReplay
	pin := replay.PostgresRehearsal
	req := pin.Request
	sw := selection.intent
	scope := req.SourceScope()
	switch {
	case expected != nil && (!sameReleaseEvidenceID(expected.AppID, req.AppID) ||
		!sameReleaseEvidenceID(expected.DeploymentID, req.DeploymentID) ||
		expected.ProjectID != req.ProjectID || expected.EnvironmentID != req.EnvironmentID):
		problem := restoreSwitchPlanChanged()
		return block(problem.Code, problem.Detail, problem.Hint)
	case scope != sw.Scope:
		return block("restore_rehearsal_scope_changed", "The rehearsal used a different environment scope.", rerun)
	case req.SourceDatabaseID != sw.SourceDatabaseID:
		return block("restore_rehearsal_source_changed", "The rehearsal used a different source database.", rerun)
	case !req.PointInTime.Equal(sw.RestorePoint):
		return block("restore_rehearsal_point_changed", "The rehearsal used a different restore point.", rerun)
	case !sameReleaseEvidenceID(req.DeploymentID, sw.FromDeploymentID) || replay.ArtifactPin == "":
		return block("restore_rehearsal_release_changed", "The rehearsal used a different serving release.", rerun)
	}
	if problem := s.matchPostgresAppRehearsalSource(ctx, store, parent, replay, selection.source, selection.bindings); problem != nil {
		if problem.Status >= 500 {
			return evidence, problem
		}
		return block("restore_"+problem.Code, problem.Detail, rerun)
	}
	run, err := s.readPostgresAppRehearsal(ctx, store, parent, copyApp, id)
	if err != nil {
		return evidence, err
	}
	if run.SourceStatus == "unavailable" {
		return evidence, errors.New("could not confirm the rehearsal's current source environment")
	}
	if run.SourceStatus == "changed" {
		return block("restore_"+run.SourceCode, "The rehearsal's reviewed environment, release or configuration changed during the preview.", rerun)
	}
	evidence.RunStatus, evidence.HTTPStatus, evidence.BodyMatched = run.Status, run.HTTPStatus, run.BodyMatched
	evidence.Cleanup, evidence.FinishedAt = run.Cleanup, run.FinishedAt
	switch {
	case !(api.APISandboxRunReport{Status: run.Status}).Terminal():
		return block("restore_rehearsal_pending", "The rehearsal is still in progress.", "Wait for this rehearsal's verdict and cleanup, then preview again.")
	case !run.HTTPCheckPassed() || run.FinishedAt == nil:
		return block("restore_rehearsal_check_failed", "The selected rehearsal did not produce a passing HTTP check.", rerun)
	case run.Cleanup != "complete":
		return block("restore_rehearsal_cleanup_pending", "The HTTP check passed. The rehearsal is still cleaning up.", "Wait for this rehearsal's cleanup, then preview again.")
	}
	evidence.Status, evidence.Code, evidence.Detail = "matched", "restore_rehearsal_matched", "The HTTP check passed for the reviewed release, binding and restore point."
	return evidence, nil
}

func ownsPostgresAppRehearsal(parent, copy state.App) bool {
	return state.IsPostgresAppRehearsal(copy) && copy.AccountID == parent.AccountID && copy.OrgID == parent.OrgID &&
		copy.Manifest.APISandboxReplay.ParentAppID == parent.ID && copy.Manifest.APISandboxReplay.PostgresRehearsal.Request.AppID == parent.ID
}

// matchPostgresAppRehearsalSource verifies the original release, source data
// identity and runtime binding for both switch preview and evidence freshness.
func (s *server) matchPostgresAppRehearsalSource(ctx context.Context, store state.ReleaseReviewStore, parent state.App, replay *state.APISandboxReplayBinding, source managedpostgres.Database, bindings []managedpostgres.Binding) *api.Problem {
	pin := replay.PostgresRehearsal
	req := pin.Request
	review, problem := readPostgresRehearsalReview(ctx, store, req.Target())
	if problem != nil {
		return problem
	}
	release, err := s.store.DeploymentByID(ctx, review.ServingDeploymentIDs[0])
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return api.ErrCapacity("could not read the retained artifact for the serving release")
	}
	if err != nil || replay.ArtifactPin == "" || state.APISandboxArtifactPin(release) != replay.ArtifactPin {
		return rehearsalConflict("rehearsal_release_changed", "The retained artifact for the serving release changed.")
	}
	if problem := s.matchPostgresRehearsalRuntime(ctx, parent.AccountID, release.ID, pin); problem != nil {
		return problem
	}
	if source.ID != req.SourceDatabaseID || managedpostgres.RestoreSwitchSourceHash(source, nil) != pin.DatabaseHash {
		return rehearsalConflict("rehearsal_source_changed", "The source database's reviewed identity or generation changed.")
	}
	const bindingChanged = "rehearsal_binding_changed"
	var runtimeBinding *managedpostgres.Binding
	for _, binding := range bindings {
		if binding.ID == req.SourceBindingID {
			runtimeBinding = &binding
			break
		}
	}
	if runtimeBinding == nil || managedpostgres.RestoreSwitchSourceHash(source, []managedpostgres.Binding{*runtimeBinding}) != pin.BindingHash {
		return rehearsalConflict(bindingChanged, "The rehearsal's runtime PostgreSQL binding or credential generation changed.")
	}
	inventory, err := s.managedPostgresBindings.ListForApp(ctx, parent.AccountID, parent.ID, req.SourceScope())
	if err != nil {
		return api.ErrCapacity("could not verify the runtime PostgreSQL binding inventory")
	}
	count := 0
	for _, binding := range inventory {
		if binding.Access == string(managedpostgres.CredentialMigration) {
			continue
		}
		if binding.BindingID != req.SourceBindingID || binding.CredentialGeneration != runtimeBinding.CredentialGeneration ||
			binding.RotationPending || binding.State != string(managedpostgres.BindingStateReady) {
			return rehearsalConflict(bindingChanged, "The app's runtime PostgreSQL binding inventory changed.")
		}
		count++
	}
	if count != 1 {
		return rehearsalConflict(bindingChanged, "The app's runtime PostgreSQL binding inventory changed.")
	}
	return nil
}
