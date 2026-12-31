package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appvolumes"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// appVolumesCapability is the product flag of volumes apps read
// (ADR-20261228093500).
const appVolumesCapability = "app-volumes"

// appVolumesOn reports whether apps may read named volumes: apid's switch,
// and the named volumes they read.
func (s *server) appVolumesOn() bool {
	return s.sandboxAPI != nil && s.sandboxAPI.Persistent && s.sandboxAPI.NamedVolumes && strings.TrimSpace(os.Getenv("FAAS_APP_VOLUMES")) == "1"
}

func (s *server) appVolumes() *appvolumes.Handler {
	h := &appvolumes.Handler{Enabled: s.appVolumesOn(), Actor: actorAccount, Log: s.log,
		App: func(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool) {
			return s.loadApp(w, r, acct, r.PathValue("slug"))
		},
		Allowed: func(acct state.Account, app state.App) bool {
			return s.capabilityEnabledFor(appVolumesCapability, acct, app)
		},
		Redeploy: s.redeployLiveSource}
	if store, ok := s.agentStore(); ok {
		h.Store = store
	}
	if s.sandboxAPI != nil {
		h.Audit = s.sandboxAPI.Audit
	}
	return h
}

// redeployLiveSource deploys an app's live production source again as a new
// release, under the checks a retry has.
func (s *server) redeployLiveSource(ctx context.Context, app state.App) (api.DeploymentResponse, *api.Problem) {
	live, err := s.store.LiveDeployments(ctx, app.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return api.DeploymentResponse{}, api.ErrCapacity("could not read the app's live deployment")
	}
	live = state.ProductionRoutingDeployments(live)
	i := slices.IndexFunc(live, func(d state.Deployment) bool { return d.TrafficPercent == 100 })
	switch {
	case len(live) == 0:
		return api.DeploymentResponse{}, api.NewProblem(http.StatusConflict, api.CodeConflict, "Nothing to refresh",
			"the app has no live production deployment; its next deploy reads the newest versions")
	case i < 0:
		return api.DeploymentResponse{}, api.NewProblem(http.StatusConflict, api.CodeConflict, "Traffic is split",
			"more than one deployment serves the app. Finish or roll back the rollout, then refresh")
	}
	created, err := s.enqueueAgain(ctx, app, live[i], state.StageSourceDownload)
	if err != nil {
		var problem *api.Problem
		if errors.As(err, &problem) {
			return api.DeploymentResponse{}, problem
		}
		logCustomerFailure(s.log, "refresh app volumes", err)
		return api.DeploymentResponse{}, api.ErrInternal("Could not enqueue the deployment.")
	}
	return s.deploymentResponse(ctx, created, app), nil
}

// refreshAppVolumes is Refresh behind the checks every deploy passes.
func (s *server) refreshAppVolumes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.admitAccountDeploy(w, r, acct) {
		s.appVolumes().Refresh(w, r, acct)
	}
}

func (s *server) appVolumesRoute(next func(*appvolumes.Handler, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) { next(s.appVolumes(), w, r, acct) }
}

// applySourceVolumes applies a gregale.yaml volumes block of a deploy that
// apid itself reads (a repository push, a source ref, a project apply). nil
// leaves the app's volumes alone. staged, when given, records the change for
// rollbackSourceVolumes.
func (s *server) applySourceVolumes(ctx context.Context, acct state.Account, app state.App, mounts []gregalemanifest.VolumeMount, staged *sourceRefManifestStaged) *api.Problem {
	if mounts == nil {
		return nil
	}
	h := s.appVolumes()
	if !h.Enabled || h.Store == nil || !h.Allowed(acct, app) {
		if len(mounts) == 0 {
			return nil
		}
		return api.ErrAppVolumesUnavailable()
	}
	before, err := h.Store.AppVolumes(ctx, app.ID)
	if err != nil {
		return api.ErrCapacity("could not read the app's volumes")
	}
	if !appvolumes.Differ(before, gregalemanifest.AppVolumes(mounts)) {
		return nil
	}
	// A push names no account, so in a company app it counts as a
	// teammate's: it adds none of the creator's volumes.
	org, err := s.store.OrgByID(ctx, app.OrgID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return api.ErrCapacity("could not read the app's organization")
	}
	if problem := h.Set(ctx, acct.Plan, app, gregalemanifest.AppVolumes(mounts), err == nil && !org.Personal); problem != nil {
		return problem
	}
	if staged != nil {
		after, err := h.Store.AppVolumes(ctx, app.ID)
		if err != nil {
			return api.ErrCapacity("could not read the app's volumes")
		}
		staged.volumesChanged, staged.previousVolumes, staged.appliedVolumes = true, before, after
	}
	return nil
}

func (s *server) sourceVolumesDiffer(ctx context.Context, app state.App, mounts []gregalemanifest.VolumeMount) (bool, *api.Problem) {
	store, ok := s.agentStore()
	if !ok {
		return false, nil
	}
	current, err := store.AppVolumes(ctx, app.ID)
	if err != nil {
		return false, api.ErrCapacity("could not read the app's volumes")
	}
	return appvolumes.Differ(current, gregalemanifest.AppVolumes(mounts)), nil
}

// rollbackSourceVolumes puts back what a failed deploy replaced, unless the
// volumes changed again since.
func (s *server) rollbackSourceVolumes(ctx context.Context, staged sourceRefManifestStaged) error {
	if !staged.volumesChanged {
		return nil
	}
	h := s.appVolumes()
	if h.Store == nil {
		return nil
	}
	current, err := h.Store.AppVolumes(ctx, staged.appID)
	if err != nil {
		return fmt.Errorf("rollback manifest volumes: %w", err)
	}
	if appvolumes.Differ(current, appvolumes.Attached(staged.appliedVolumes)) {
		return nil
	}
	previous := make([]agentstore.SandboxVolumeAttach, len(staged.previousVolumes))
	for i, v := range staged.previousVolumes {
		previous[i] = agentstore.SandboxVolumeAttach{Volume: v.VolumeID, MountPath: v.MountPath, Mode: agentstore.SandboxVolumeRO, Version: v.VersionID}
	}
	if err := h.Store.SetAppVolumes(ctx, agentstore.AppVolumesSet{AccountID: staged.accountID, AppID: staged.appID, Volumes: previous}); err != nil {
		return fmt.Errorf("rollback manifest volumes: %w", err)
	}
	return nil
}
