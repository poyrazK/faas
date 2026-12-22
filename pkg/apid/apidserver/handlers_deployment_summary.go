package apidserver

import (
	"context"
	"errors"
	"net/http"
	"reflect"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// getAppDeploymentSummary serves the app-scoped release cockpit. The route
// deliberately includes both the app slug and deployment id: resolving the
// slug first keeps cross-account and mismatched deployment probes on the
// same 404 surface as the other app-scoped deployment reads.
func (s *server) getAppDeploymentSummary(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}

	id := r.PathValue("id")
	deployment, err := s.store.DeploymentByID(r.Context(), id)
	if err != nil || deployment.AppID != app.ID {
		s.notFound(w, "no such deployment")
		return
	}

	previous, err := s.previousAppDeployment(r.Context(), app.ID, deployment)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read previous deployment"))
		return
	}

	currentResponse := s.withRelease(r.Context(), s.withRolloutHold(r.Context(), s.deploymentResponse(r.Context(), deployment, app)), deployment)
	var previousResponse *api.DeploymentResponse
	if previous != nil {
		projected := s.deploymentResponse(r.Context(), *previous, app)
		previousResponse = &projected
	}

	rollbackTargetID, rollbackTargetRevision, err := s.rollbackTarget(r.Context(), app.ID, deployment)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read rollback target"))
		return
	}

	changes := make([]api.DeploymentChange, 0)
	if previousResponse != nil {
		changes = deploymentChanges(*previousResponse, currentResponse)
	}
	writeJSON(w, http.StatusOK, api.DeploymentSummaryResponse{
		Deployment:             currentResponse,
		Previous:               previousResponse,
		Changes:                changes,
		RollbackTargetID:       rollbackTargetID,
		RollbackTargetRevision: rollbackTargetRevision,
	})
}

// previousAppDeployment returns the nearest older deployment that served the
// app, by the same created_at cursor contract used by GET
// /v1/apps/{slug}/deployments. A failed or cancelled build and an aborted
// canary never served, so the summary skips them: on prod 2026-11-21 a
// redeploy summarized "Changes since v2" against a canary that redeploy had
// aborted, while v1 still served 99% of traffic.
//
// An older release that is still live is the one the current deployment
// replaces, so it wins over a newer superseded row: after a rollback to v1,
// a canary of v3 was summarized as "Changes since v2" while v1 served 99%,
// and the CLI offered a generic split hint instead of aborting the canary
// (prod hunt r49). This applies only while the summarized deployment is
// itself live: a superseded release keeps the predecessor its created_at
// history gives, so a later rollback does not rewrite older summaries.
func (s *server) previousAppDeployment(ctx context.Context, appID string, current state.Deployment) (*state.Deployment, error) {
	if current.Status == state.DeployLive {
		live, err := s.store.LiveDeployments(ctx, appID)
		if err != nil {
			return nil, err
		}
		for i := range live {
			d := live[i]
			if d.ID != current.ID && d.Scope == current.Scope && deploymentServed(d) &&
				(current.CreatedAt.IsZero() || d.CreatedAt.Before(current.CreatedAt)) {
				return &d, nil
			}
		}
	}
	if current.CreatedAt.IsZero() {
		// Zero timestamps only occur in narrow in-memory fixtures. Read two
		// rows so the current row can be skipped without returning itself.
		rows, err := s.store.ListDeploymentsForApp(ctx, appID, 2, 0)
		if err != nil {
			return nil, err
		}
		return firstServedDeployment(rows, current), nil
	}
	const page, maxPages = 20, 10
	before := current.CreatedAt
	for range maxPages {
		rows, err := s.listDeploymentsForAppBefore(ctx, appID, before, page)
		if err != nil {
			return nil, err
		}
		if found := firstServedDeployment(rows, current); found != nil || len(rows) < page {
			return found, nil
		}
		before = rows[len(rows)-1].CreatedAt
	}
	return nil, nil
}

// firstServedDeployment stays in current's environment: a staging release
// deployed in between is not what a production release replaced.
func firstServedDeployment(rows []state.Deployment, current state.Deployment) *state.Deployment {
	sameEnvironment := func(scope string) bool {
		return scope == current.Scope || state.ProductionDeploymentScope(scope) && state.ProductionDeploymentScope(current.Scope)
	}
	for i := range rows {
		if rows[i].ID != current.ID && sameEnvironment(rows[i].Scope) && deploymentServed(rows[i]) {
			return &rows[i]
		}
	}
	return nil
}

// deploymentServed reports whether d ever carried the app's traffic as its
// release: it went live and its rollout was not aborted.
func deploymentServed(d state.Deployment) bool {
	return (d.Status == state.DeployLive || d.Status == state.DeploySuperseded) && d.RolloutState != "aborted"
}

// rollbackTarget reports the target the existing app rollback operation would
// select today, as both its id and its ADR-198 revision. Only superseded rows
// are eligible; a missing target is a normal first-deploy state and is
// represented by empty/zero values.
//
// The revision rides along so the CLI can print a rollback command a human can
// retype. A pre-ADR-198 row has revision 0, which callers must treat as "no
// revision" and fall back to the id.
func (s *server) rollbackTarget(ctx context.Context, appID string, current state.Deployment) (string, int, error) {
	currentID := current.ID
	if _, split := s.trafficSplitEarlierRelease(ctx, appID, current.Scope); split {
		// A plain rollback refuses during a split (H10-10); there is no
		// target to advertise.
		return "", 0, nil
	}
	// The summary advertises `rollback --to`, so the target is the previous
	// release of the summarized deployment's own environment.
	target, err := s.store.LatestSupersededDeployment(ctx, appID, current.Scope)
	if errors.Is(err, state.ErrNotFound) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	if target.ID == currentID {
		return "", 0, nil
	}
	return target.ID, target.Revision, nil
}

// deploymentChanges compares only non-secret release metadata. The field
// names are intentionally stable so dashboards can render a compact diff
// without knowing the full DeploymentResponse implementation.
func deploymentChanges(before, after api.DeploymentResponse) []api.DeploymentChange {
	candidates := []struct {
		field         string
		before, after any
	}{
		{field: "status", before: before.Status, after: after.Status},
		{field: "kind", before: before.Kind, after: after.Kind},
		{field: "build_id", before: before.BuildID, after: after.BuildID},
		{field: "image_digest", before: before.ImageDigest, after: after.ImageDigest},
		{field: "source_url", before: before.SourceURL, after: after.SourceURL},
		{field: "commit_sha", before: before.CommitSHA, after: after.CommitSHA},
		{field: "source_root", before: before.SourceRoot, after: after.SourceRoot},
		{field: "source_sha256", before: before.SourceSHA256, after: after.SourceSHA256},
		{field: "scope", before: before.Scope, after: after.Scope},
		{field: "build_plan", before: before.BuildPlan, after: after.BuildPlan},
		{field: "min_instances", before: before.MinInstances, after: after.MinInstances},
		{field: "traffic_percent", before: before.TrafficPercent, after: after.TrafficPercent},
		{field: "has_overrides", before: before.HasOverrides, after: after.HasOverrides},
		{field: "canary_preset", before: before.CanaryPreset, after: after.CanaryPreset},
		{field: "rollout_state", before: before.RolloutState, after: after.RolloutState},
	}
	changes := make([]api.DeploymentChange, 0, len(candidates))
	for _, candidate := range candidates {
		if reflect.DeepEqual(candidate.before, candidate.after) {
			continue
		}
		changes = append(changes, api.DeploymentChange{
			Field:  candidate.field,
			Before: candidate.before,
			After:  candidate.after,
		})
	}
	return changes
}
