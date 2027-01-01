// Package appvolumes serves the named volumes an app reads
// (ADR-20261228093500 §1). A change applies from the app's next deployment:
// Postgres fixes each deployment's versions when it is created.
package appvolumes

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const bodyLimit = 16 << 10

// Store keeps the volumes apps read.
type Store interface {
	AppVolumes(ctx context.Context, appID string) ([]agentstore.AppVolume, error)
	SetAppVolumes(ctx context.Context, in agentstore.AppVolumesSet) error
}

// Handler serves GET and PUT /v1/apps/{slug}/volumes.
type Handler struct {
	// Enabled is apid's FAAS_APP_VOLUMES switch, set only once every vmmd,
	// schedd and guest-init carry app volumes and named volumes are on.
	Enabled bool
	Store   Store
	// App loads the app the request names for acct, or answers it.
	App func(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool)
	// Actor is the account that sent the request; acct owns the app.
	Actor func(r *http.Request, acct state.Account) state.Account
	// Allowed reports the account's product flag.
	Allowed func(acct state.Account, app state.App) bool
	// Redeploy deploys the app's live production source again, for Refresh.
	Redeploy func(ctx context.Context, app state.App) (api.DeploymentResponse, *api.Problem)
	Audit    func(ctx context.Context, action, accountID string, data map[string]any)
	Log      *slog.Logger
}

func (h *Handler) app(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, bool) {
	if h == nil || !h.Enabled || h.Store == nil {
		api.WriteProblem(w, api.ErrAppVolumesUnavailable())
		return state.App{}, false
	}
	app, ok := h.App(w, r, acct)
	if !ok {
		return state.App{}, false
	}
	if !h.Allowed(acct, app) {
		api.WriteProblem(w, api.ErrAppVolumesUnavailable())
		return state.App{}, false
	}
	return app, true
}

// List handles GET /v1/apps/{slug}/volumes.
func (h *Handler) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := h.app(w, r, acct)
	if !ok {
		return
	}
	h.write(w, r, app)
}

// Put handles PUT /v1/apps/{slug}/volumes.
func (h *Handler) Put(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := h.app(w, r, acct)
	if !ok {
		return
	}
	var body api.PutAppVolumesRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, bodyLimit) {
		return
	}
	if problem := h.Set(r.Context(), acct.Plan, app, body.Volumes, h.Actor(r, acct).ID != app.AccountID); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	h.write(w, r, app)
}

// Set replaces the volumes app reads. teammate marks a change by someone other
// than the account that owns the app and its volumes: it adds none.
func (h *Handler) Set(ctx context.Context, plan api.Plan, app state.App, want []api.AppVolumeAttach, teammate bool) *api.Problem {
	volumes, problem := valid(plan, want)
	if problem != nil {
		return problem
	}
	if err := h.Store.SetAppVolumes(ctx, agentstore.AppVolumesSet{AccountID: app.AccountID, AppID: app.ID, Teammate: teammate, Volumes: volumes}); err != nil {
		return h.problem(ctx, app, err)
	}
	if h.Audit != nil {
		h.Audit(ctx, "app.volumes.updated", app.AccountID, map[string]any{"app_id": app.ID, "volumes": len(volumes)})
	}
	return nil
}

// Refresh handles POST /v1/apps/{slug}/volumes/refresh: a deployment keeps the
// versions it started with, so newer ones take a new deployment.
func (h *Handler) Refresh(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := h.app(w, r, acct)
	if !ok {
		return
	}
	var body api.RefreshAppVolumesRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, bodyLimit) {
		return
	}
	vols, err := h.Store.AppVolumes(r.Context(), app.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(r.Context(), app, err))
		return
	}
	if len(vols) == 0 {
		api.WriteProblem(w, api.ErrValidation("the app reads no volumes"))
		return
	}
	if !body.Force && !stale(vols) {
		httpkit.WriteJSON(w, http.StatusOK, api.RefreshAppVolumesResponse{UpToDate: true})
		return
	}
	dep, problem := h.Redeploy(r.Context(), app)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, api.RefreshAppVolumesResponse{Deployment: &dep})
}

// stale reports whether a new deployment would read something else than the
// live one does.
func stale(vols []agentstore.AppVolume) bool {
	return slices.ContainsFunc(vols, func(v agentstore.AppVolume) bool {
		want := v.VersionID
		if want == "" {
			want = v.LatestVersionID
		}
		return want != v.DeployedVersionID
	})
}

func (h *Handler) write(w http.ResponseWriter, r *http.Request, app state.App) {
	rows, err := h.Store.AppVolumes(r.Context(), app.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(r.Context(), app, err))
		return
	}
	out := api.AppVolumeList{Volumes: make([]api.AppVolume, len(rows))}
	for i, v := range rows {
		out.Volumes[i] = api.AppVolume{VolumeID: v.VolumeID, Name: v.Name, MountPath: v.MountPath, Version: v.VersionID,
			LatestVersion: v.LatestVersionID, DeployedVersion: v.DeployedVersionID}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// valid checks the list against the plan's count and the mount path rules.
func valid(plan api.Plan, in []api.AppVolumeAttach) ([]agentstore.SandboxVolumeAttach, *api.Problem) {
	if maxN := api.SandboxVolumeAttachMax[plan.PlanIndex()]; len(in) > maxN {
		return nil, api.ErrAgentLimit(plan, "SandboxVolumeAttachMax", maxN, len(in))
	}
	if detail := api.AppVolumesProblem(in); detail != "" {
		return nil, api.ErrValidation(detail)
	}
	out := make([]agentstore.SandboxVolumeAttach, 0, len(in))
	for _, v := range in {
		out = append(out, agentstore.SandboxVolumeAttach{Volume: v.Volume, MountPath: v.MountPath, Mode: agentstore.SandboxVolumeRO, Version: v.Version})
	}
	return out, nil
}

func (h *Handler) problem(ctx context.Context, app state.App, err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
	case errors.Is(err, agentstore.ErrNamedVolumeNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxVolumeNotFound, "Volume not found",
			"the account has no such volume; list them with GET /v1/sandbox-volumes")
	case errors.Is(err, agentstore.ErrNamedVolumeVersionNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxVolumeVersionNotFound, "Volume version not found",
			"the volume has no stored version of that ID; list them with GET /v1/sandbox-volumes/{id}/versions")
	case errors.Is(err, agentstore.ErrNamedVolumeTwice):
		return api.ErrValidation("an app attaches a volume once; two entries name the same one")
	case errors.Is(err, agentstore.ErrAppVolumeNotShared):
		return api.ErrVolumeNotShared()
	}
	if h.Log != nil {
		h.Log.ErrorContext(ctx, "app volumes", "app_id", app.ID, "err", err)
	}
	return api.ErrCapacity("could not read or save the app's volumes")
}

// Attached is a stored list in the form a request has.
func Attached(vols []agentstore.AppVolume) []api.AppVolumeAttach {
	out := make([]api.AppVolumeAttach, len(vols))
	for i, v := range vols {
		out[i] = api.AppVolumeAttach{Volume: v.VolumeID, MountPath: v.MountPath, Version: v.VersionID}
	}
	return out
}

// Differ reports whether want, which names volumes by name or ID, is another
// list than an app has.
func Differ(current []agentstore.AppVolume, want []api.AppVolumeAttach) bool {
	return !slices.EqualFunc(current, want, func(c agentstore.AppVolume, w api.AppVolumeAttach) bool {
		return (w.Volume == c.Name || w.Volume == c.VolumeID) && w.MountPath == c.MountPath && w.Version == c.VersionID
	})
}
