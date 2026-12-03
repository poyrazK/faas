// adr: 20261021101117 — release diff.
package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasediff"
	"github.com/onebox-faas/faas/pkg/state"
)

type releaseDiffHistory interface {
	ReleaseDiffPredecessorID(ctx context.Context, appID, scope string, before time.Time) (string, error)
}

// getReleaseDiff serves GET /v1/deployments/{id}/diff: what changed between
// a release and its baseline, ?against= another release of the app, or
// ?activation= a committed project switch to this deployment.
func (s *server) getReleaseDiff(w http.ResponseWriter, r *http.Request, acct state.Account) {
	to, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	from, baseline, problem := s.releaseDiffBase(r.Context(), app, to, strings.TrimSpace(r.URL.Query().Get("against")), strings.TrimSpace(r.URL.Query().Get("activation")))
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if from == nil {
		if diff, ok := s.retainedActivationDiff(r.Context(), app, to, baseline); ok {
			writeJSON(w, http.StatusOK, diff)
			return
		}
	}
	var featureFlags *api.ReleaseDiffFeatureFlags
	if from != nil && s.releaseDiffFlagAccess(r, acct, app) {
		featureFlags = s.releaseDiffFeatureFlags(r.Context(), app, from.ID, to.ID, baseline)
	}
	writeJSON(w, http.StatusOK, s.computeReleaseDiff(r.Context(), app, from, to, baseline, true, featureFlags))
}

// releaseDiffBase prefers the recorded serving baseline when no pair was selected.
func (s *server) releaseDiffBase(ctx context.Context, app state.App, to state.Deployment, against, activation string) (*state.Deployment, api.ReleaseDiffBaseline, *api.Problem) {
	if activation != "" {
		if against != "" {
			return nil, api.ReleaseDiffBaseline{}, api.ErrValidation("choose either against or activation")
		}
		if _, err := uuid.Parse(activation); err != nil {
			return nil, api.ReleaseDiffBaseline{}, api.ErrValidation("activation must be a UUID")
		}
	}
	if against != "" {
		baseline := api.ReleaseDiffBaseline{Source: api.ReleaseDiffExplicitPair}
		d, err := s.store.DeploymentByID(ctx, against)
		if err != nil || d.AppID != app.ID {
			return nil, baseline, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such deployment of this app")
		}
		if d.ID == to.ID {
			return nil, baseline, api.ErrValidation("compare a release with a different release")
		}
		return &d, baseline, nil
	}
	if graphs, ok := s.store.(state.DeploymentProjectActivationStore); ok && app.ProjectID != "" {
		baseline, err := graphs.DeploymentProjectActivation(ctx, app.AccountID, app.ID, to.ID, activation)
		if err == nil {
			return s.releaseDiffRecordedBase(ctx, app, to, baseline)
		}
		if !errors.Is(err, state.ErrNotFound) {
			return nil, baseline, s.releaseDiffBaselineError(err)
		}
	}
	if activation != "" {
		return nil, api.ReleaseDiffBaseline{}, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such project activation for this deployment")
	}
	if traffic, ok := s.store.(state.DeploymentFirstTrafficStore); ok {
		baseline, err := traffic.DeploymentFirstTraffic(ctx, to.ID)
		if err == nil {
			return s.releaseDiffRecordedBase(ctx, app, to, baseline)
		}
		if !errors.Is(err, state.ErrNotFound) {
			return nil, baseline, s.releaseDiffBaselineError(err)
		}
	}
	baseline := api.ReleaseDiffBaseline{Source: api.ReleaseDiffInferredFromHistory}
	prev, err := s.releaseDiffPredecessor(ctx, to)
	if err != nil {
		return nil, baseline, s.releaseDiffBaselineError(err)
	}
	return prev, baseline, nil
}

func (s *server) releaseDiffRecordedBase(ctx context.Context, app state.App, to state.Deployment, baseline api.ReleaseDiffBaseline) (*state.Deployment, api.ReleaseDiffBaseline, *api.Problem) {
	id := baseline.PriorDeploymentID()
	if id == "" || id == to.ID {
		return nil, baseline, nil
	}
	d, err := s.store.DeploymentByID(ctx, id)
	if errors.Is(err, state.ErrNotFound) || (err == nil && (d.AppID != app.ID || baseline.ProjectActivation != nil && d.DeletedAt != nil)) {
		return nil, baseline, nil
	}
	if err != nil {
		return nil, baseline, s.releaseDiffBaselineError(err)
	}
	return &d, baseline, nil
}

func (s *server) retainedActivationDiff(ctx context.Context, app state.App, to state.Deployment, baseline api.ReleaseDiffBaseline) (api.ReleaseDiff, bool) {
	store, ok := s.store.(state.ProjectActivationBaselineSnapshotStore)
	priorID := baseline.PriorDeploymentID()
	if !ok || baseline.ProjectActivation == nil || priorID == "" || priorID == to.ID {
		return api.ReleaseDiff{}, false
	}
	snapshot, err := store.ProjectActivationBaselineSnapshot(ctx, app.AccountID, app.ID, to.ID, baseline.ProjectActivation.ID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			logCustomerFailure(s.log, "read retained release diff evidence", err)
		}
		return api.ReleaseDiff{}, false
	}
	if snapshot.Version != 1 || snapshot.DeploymentID != priorID {
		return api.ReleaseDiff{}, false
	}
	in := releasediff.Inputs{
		App: app, To: to, Baseline: &baseline, Retained: &snapshot,
		ToReleaseRun: s.releaseDiffDatabaseRun(ctx, to), ToRuntimeConfig: s.releaseDiffRuntimeConfig(ctx, to.ID),
	}
	in.FromRuntimeConfig = snapshot.Config
	in.FromConfigEvidence = releaseDiffConfigEvidence(state.Deployment{Scope: snapshot.Scope}, snapshot.Config, nil)
	in.ToConfigEvidence = releaseDiffConfigEvidence(to, in.ToRuntimeConfig, nil)
	if in.FromRuntimeConfig == nil || in.ToRuntimeConfig == nil {
		in.ConfigNote = "Comparable startup configuration was not retained for both releases."
	}
	return releasediff.Compare(in), true
}

func (s *server) releaseDiffBaselineError(err error) *api.Problem {
	logCustomerFailure(s.log, "resolve release diff baseline", err)
	return api.ErrInternal("Gregale could not read this app's releases.").WithHint("Retry in a moment.")
}

func (s *server) releaseDiffPredecessor(ctx context.Context, to state.Deployment) (*state.Deployment, error) {
	if history, ok := s.store.(releaseDiffHistory); ok {
		id, err := history.ReleaseDiffPredecessorID(ctx, to.AppID, to.Scope, to.CreatedAt)
		if errors.Is(err, state.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		prev, err := s.store.DeploymentByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return &prev, nil
	}
	// In-memory and embedded stores can resolve the same baseline from their
	// deployment rows. PostgreSQL uses the indexed lookup above.
	rows, err := s.store.ListDeploymentsForApp(ctx, to.AppID, 0, 0)
	if err != nil {
		return nil, err
	}
	if prev, ok := releasediff.Predecessor(rows, to); ok {
		return &prev, nil
	}
	return nil, nil
}

// computeReleaseDiff loads both releases' configuration, packages and release
// task evidence. Missing history makes a section unknown, never an error.
func (s *server) computeReleaseDiff(ctx context.Context, app state.App, from *state.Deployment, to state.Deployment, baseline api.ReleaseDiffBaseline, includeDeploymentEvidence bool, featureFlags *api.ReleaseDiffFeatureFlags) api.ReleaseDiff {
	in := releasediff.Inputs{App: app, From: from, To: to, Baseline: &baseline, ToReleaseRun: s.releaseDiffDatabaseRun(ctx, to), FeatureFlags: featureFlags}
	in.ToRuntimeConfig = s.releaseDiffRuntimeConfig(ctx, to.ID)
	in.ToMigration = s.releaseDiffTaskPostgres(ctx, to)
	if from != nil {
		if includeDeploymentEvidence {
			in.APIContract = s.releaseDiffAPIContract(ctx, app, *from, to)
			in.RoutePolicy = s.releaseDiffRoutePolicy(ctx, app, *from, to)
		}
		in.FromReleaseRun = s.releaseDiffDatabaseRun(ctx, *from)
		in.FromRuntimeConfig = s.releaseDiffRuntimeConfig(ctx, from.ID)
		in.FromMigration = s.releaseDiffTaskPostgres(ctx, *from)
		s.loadReleaseDiffConfig(ctx, app, &in)
		fromPkgs, fromNote := s.releaseDiffPackages(ctx, *from)
		toPkgs, toNote := s.releaseDiffPackages(ctx, to)
		in.FromPkgs, in.ToPkgs = fromPkgs, toPkgs
		in.PkgsKnown = fromPkgs != nil && toPkgs != nil
		in.PkgsNote = firstNonEmpty(fromNote, toNote)
	}
	return releasediff.Compare(in)
}

func (s *server) releaseDiffTaskPostgres(ctx context.Context, d state.Deployment) state.ReleasePostgresBindings {
	if len(d.ReleaseCommand) == 0 {
		return state.ReleasePostgresBindings{}
	}
	store, ok := s.store.(state.ReleaseTaskPostgresStore)
	if !ok {
		return nil
	}
	bindings, err := store.ReleaseTaskPostgresBindings(ctx, d.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		logCustomerFailure(s.log, "read migration bindings for release diff", err)
	}
	return bindings
}

func (s *server) releaseDiffDatabaseRun(ctx context.Context, d state.Deployment) *api.ReleaseDiffDatabaseRun {
	run := &api.ReleaseDiffDatabaseRun{Status: api.ReleaseDiffRunNotConfigured}
	if len(d.ReleaseCommand) == 0 {
		return run
	}
	task, err := s.store.ReleaseAppTaskByDeployment(ctx, d.ID)
	switch {
	case err == nil:
		run.Status = api.ReleaseDiffDatabaseRunStatus(task.Status)
		run.TaskID = task.ID
		if task.StartedAt != nil {
			run.StartedAt = task.StartedAt.UTC().Format(time.RFC3339Nano)
		}
		if task.FinishedAt != nil {
			run.FinishedAt = task.FinishedAt.UTC().Format(time.RFC3339Nano)
		}
	case !errors.Is(err, state.ErrNotFound):
		logCustomerFailure(s.log, "read release task for diff", err)
		run.Status = api.ReleaseDiffRunUnavailable
	case d.ErrorCode == api.CodeReleasePhaseUnavailable || d.ErrorCode == api.CodeReleaseCommandFailed ||
		d.Status == state.DeployLive || d.Status == state.DeploySuperseded:
		// Active releases and known task failures normally have a durable task.
		// Missing evidence there cannot establish that the command never ran.
		run.Status = api.ReleaseDiffRunUnavailable
	case d.Status == state.DeployFailed || d.Status == state.DeployCancelled:
		run.Status = api.ReleaseDiffRunNotRun
	default:
		run.Status = api.ReleaseDiffRunPending
	}
	return run
}

// loadReleaseDiffConfig prefers two startup observations. Retained history
// covers app-scoped inputs only, so compare two history revisions together
// rather than comparing that subset with full startup evidence.
func (s *server) loadReleaseDiffConfig(ctx context.Context, app state.App, in *releasediff.Inputs) {
	from, to := *in.From, in.To
	fromRuntime, toRuntime := in.FromRuntimeConfig, in.ToRuntimeConfig
	if fromRuntime != nil && toRuntime != nil {
		in.FromConfigEvidence = releaseDiffConfigEvidence(from, fromRuntime, nil)
		in.ToConfigEvidence = releaseDiffConfigEvidence(to, toRuntime, nil)
		return
	}
	in.FromConfig, in.ToConfig, in.ConfigNote = s.releaseDiffConfigHistory(ctx, app, from, to)
	if in.FromConfig != nil && in.ToConfig != nil {
		in.FromConfigEvidence = releaseDiffConfigEvidence(from, nil, in.FromConfig)
		in.ToConfigEvidence = releaseDiffConfigEvidence(to, nil, in.ToConfig)
		return
	}
	in.FromConfigEvidence = releaseDiffConfigEvidence(from, fromRuntime, in.FromConfig)
	in.ToConfigEvidence = releaseDiffConfigEvidence(to, toRuntime, in.ToConfig)
	if fromRuntime != nil || toRuntime != nil {
		in.ConfigNote = "comparable configuration evidence is unavailable for these releases"
	}
}

func (s *server) releaseDiffRuntimeConfig(ctx context.Context, deploymentID string) *state.DeploymentRuntimeConfig {
	store, ok := s.store.(state.DeploymentRuntimeConfigStore)
	if !ok {
		return nil
	}
	snapshot, err := store.DeploymentRuntimeConfig(ctx, deploymentID)
	if err == nil {
		return &snapshot
	}
	if !errors.Is(err, state.ErrNotFound) {
		logCustomerFailure(s.log, "read startup configuration for release diff", err)
	}
	return nil
}

func releaseDiffConfigEvidence(d state.Deployment, snapshot *state.DeploymentRuntimeConfig, revision *state.ConfigRevision) *api.ReleaseDiffConfigEvidence {
	evidence := &api.ReleaseDiffConfigEvidence{Scope: deploymentScope(d.Scope), Source: api.ReleaseDiffConfigUnavailable}
	switch {
	case snapshot != nil:
		evidence.Source = api.ReleaseDiffConfigRecorded
		evidence.ObservedAt = snapshot.RecordedAt.UTC().Format(time.RFC3339Nano)
	case revision != nil:
		evidence.Source = api.ReleaseDiffConfigInferred
		evidence.ObservedAt = revision.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	return evidence
}

// releaseDiffConfigHistory estimates the app-scoped configuration at creation.
func (s *server) releaseDiffConfigHistory(ctx context.Context, app state.App, from, to state.Deployment) (*state.ConfigRevision, *state.ConfigRevision, string) {
	store, ok := s.store.(state.ConfigRevisionStore)
	if !ok {
		return nil, nil, "config history is unavailable"
	}
	fromScope, toScope := deploymentScope(from.Scope), deploymentScope(to.Scope)
	fromRevisions, err := store.ListConfigRevisions(ctx, app.ID, fromScope, api.ConfigRevisionsRetained+1)
	if err != nil {
		logCustomerFailure(s.log, "list config revisions for release diff", err)
		return nil, nil, "config history could not be read"
	}
	toRevisions := fromRevisions
	if toScope != fromScope {
		toRevisions, err = store.ListConfigRevisions(ctx, app.ID, toScope, api.ConfigRevisionsRetained+1)
		if err != nil {
			logCustomerFailure(s.log, "list config revisions for release diff", err)
			return nil, nil, "config history could not be read"
		}
	}
	fromRev, fromOK := releasediff.ConfigAt(fromRevisions, from.CreatedAt)
	toRev, toOK := releasediff.ConfigAt(toRevisions, to.CreatedAt)
	switch {
	case !fromOK && !toOK:
		return nil, nil, "config history does not reach either release"
	case !fromOK:
		return nil, toRev, "config history does not reach the baseline release"
	case !toOK:
		return fromRev, nil, "config history does not reach the target release"
	}
	return fromRev, toRev, ""
}

// releaseDiffPackages reads a release's build SBOM; nil with a note when the
// release has none.
func (s *server) releaseDiffPackages(ctx context.Context, d state.Deployment) ([]releasediff.Package, string) {
	if d.BuildID == "" {
		return nil, "image releases have no build SBOM"
	}
	prov, err := s.store.BuildProvenanceByBuildID(ctx, d.BuildID)
	if err != nil || prov.SBOMStorageKey == "" {
		return nil, "one of these builds has no SBOM"
	}
	key, ok := cleanSBOMKey(prov.SBOMStorageKey)
	if !ok {
		return nil, "one of these builds has no SBOM"
	}
	f, err := s.openBuildSBOM(ctx, key)
	if err != nil {
		return nil, "one of these builds' SBOM could not be read"
	}
	defer func() { _ = f.Close() }()
	pkgs, err := releasediff.ParseSBOM(f, api.ReleaseDiffSBOMMaxBytes)
	if err != nil {
		return nil, "one of these builds' SBOM could not be read"
	}
	if pkgs == nil {
		pkgs = []releasediff.Package{}
	}
	return pkgs, ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
