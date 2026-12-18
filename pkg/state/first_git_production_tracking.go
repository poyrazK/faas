package state

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const firstGitTrackingBindingPrefix = "first-git-production-"

func IsFirstGitTrackingBinding(id string) bool {
	return strings.HasPrefix(id, firstGitTrackingBindingPrefix)
}

func (b GitHubBinding) FirstGitTrackingActivationID() string {
	id, ok := strings.CutPrefix(b.BindingID, firstGitTrackingBindingPrefix)
	if !ok || !api.ValidDeploymentResponseCheckID(id) {
		return ""
	}
	return id
}

// FirstGitTrackingStore records approval on the activated deployment in the
// same transaction that creates the app's native GitHub binding.
type FirstGitTrackingStore interface {
	EnableFirstGitTracking(context.Context, GitHubBinding, api.FirstGitProductionTracking, api.AppReleaseReview) (api.FirstGitProductionTracking, error)
}

func (d Deployment) FirstGitTracking() (api.FirstGitProductionTracking, error) {
	var stage struct {
		Tracking api.FirstGitProductionTracking `json:"first_git_production_tracking"`
	}
	err := json.Unmarshal(d.StageState, &stage)
	return stage.Tracking, err
}

func prepareFirstGitTracking(app App, dep Deployment, b GitHubBinding, view api.FirstGitProductionTracking, expected, actual api.AppReleaseReview) (GitHubBinding, api.FirstGitProductionTracking, error) {
	a, err := dep.FirstGitActivation()
	tracking, trackingErr := dep.FirstGitTracking()
	if err != nil || trackingErr != nil || tracking.BindingID != "" || a.Status != api.FirstGitActivationVerified ||
		a.Proof == nil || !a.Proof.VerifiesExpectedDeployment() || a.Proof.ObservedDeploymentID != dep.ID || a.Proof.URL != a.URL ||
		!a.matches(app, dep) || app.Status != AppActive || app.Visibility != api.AppVisibilityPublic || app.ProjectID != "" ||
		b.AccountID != app.AccountID || b.AppID != app.ID || b.InstallID <= 0 || b.OwnerID <= 0 || b.RepoID <= 0 ||
		!strings.EqualFold(b.RepoFullName, view.Repository) || b.ProductionBranch != view.Branch ||
		!api.ValidGitHubPushBranch(view.Branch) || !api.ValidSourceConfigurationCommit(view.HeadSHA) ||
		view.ActivationDeploymentID != dep.ID || view.ServingCommitSHA != dep.CommitSHA || view.ProductionURL != a.URL ||
		dep.TrafficPercent != 100 || len(actual.ServingDeploymentIDs) != 1 || actual.ServingDeploymentIDs[0] != dep.ID {
		return GitHubBinding{}, api.FirstGitProductionTracking{}, ErrReleaseReviewChanged
	}
	if err := checkReleaseReview(expected, actual); err != nil {
		return GitHubBinding{}, api.FirstGitProductionTracking{}, err
	}
	b.BindingID = firstGitTrackingBindingPrefix + dep.ID
	b.LinkedAt = time.Now().UTC()
	b.PreviewsOff = true
	view.Status, view.BindingID, view.EnabledAt = "tracking", b.BindingID, &b.LinkedAt
	return b, view, nil
}

func (s *PgStore) EnableFirstGitTracking(ctx context.Context, b GitHubBinding, view api.FirstGitProductionTracking, expected api.AppReleaseReview) (api.FirstGitProductionTracking, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return view, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Installation disconnect and app binding both serialize with this write.
	var install int64
	if err := tx.QueryRow(ctx, `select installation_id from github_installations
		where account_id = $1 and installation_id = $2 for key share`, b.AccountID, b.InstallID).Scan(&install); err != nil {
		return view, mapErr(err)
	}
	var unbound bool
	if err := tx.QueryRow(ctx, `select github_install_id is null and github_install_binding_id is null
		from apps where id = $1 and account_id = $2 for update`, b.AppID, b.AccountID).Scan(&unbound); err != nil {
		return view, mapErr(err)
	}
	if !unbound {
		return view, ErrReleaseReviewChanged
	}
	app, err := appByIDDB(ctx, tx, b.AppID)
	if err != nil {
		return view, err
	}
	dep, err := pgFirstGitActivationDeployment(ctx, tx, view.ActivationDeploymentID)
	if err != nil {
		return view, err
	}
	actual, err := readReleaseReview(ctx, tx, app.ID, api.DefaultEnvScope)
	if err != nil {
		return view, err
	}
	b, view, err = prepareFirstGitTracking(app, dep, b, view, expected, actual)
	if err != nil {
		return view, err
	}
	// The webhook inbox and the binding use the same database clock.
	if err := tx.QueryRow(ctx, `select clock_timestamp()`).Scan(&b.LinkedAt); err != nil {
		return view, err
	}
	view.EnabledAt = &b.LinkedAt
	raw, err := json.Marshal(view)
	if err != nil {
		return view, err
	}
	if err := writeGitHubInstallBinding(ctx, tx, b); err != nil {
		return view, err
	}
	if _, err := tx.Exec(ctx, `update apps set github_preview_enabled = false where id = $1`, b.AppID); err != nil {
		return view, err
	}
	if _, err := tx.Exec(ctx, `update deployments set stage_state = jsonb_set(stage_state,
		'{first_git_production_tracking}', $2::jsonb) where id = $1`, dep.ID, raw); err != nil {
		return view, err
	}
	return view, tx.Commit(ctx)
}

func (m *MemStore) EnableFirstGitTracking(ctx context.Context, b GitHubBinding, view api.FirstGitProductionTracking, expected api.AppReleaseReview) (api.FirstGitProductionTracking, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return view, err
	}
	if _, ok := m.githubInstalls[b.AccountID+"\x00"+strconv.FormatInt(b.InstallID, 10)]; !ok {
		return view, ErrNotFound
	}
	if _, bound := m.githubBindings[b.AppID]; bound {
		return view, ErrReleaseReviewChanged
	}
	app, dep := m.apps[b.AppID], m.deployments[view.ActivationDeploymentID]
	actual, err := m.releaseReviewLocked(app.ID, api.DefaultEnvScope)
	if err != nil {
		return view, err
	}
	b, view, err = prepareFirstGitTracking(app, dep, b, view, expected, actual)
	if err != nil {
		return view, err
	}
	var stages map[string]json.RawMessage
	if err := json.Unmarshal(dep.StageState, &stages); err != nil {
		return view, err
	}
	stages["first_git_production_tracking"], err = json.Marshal(view)
	if err != nil {
		return view, err
	}
	dep.StageState, err = json.Marshal(stages)
	if err != nil {
		return view, err
	}
	m.githubBindings[b.AppID] = b
	m.putDeploymentLocked(dep.ID, dep)
	m.invalidateChangedLifecycleSuccessorsLocked()
	return view, nil
}
