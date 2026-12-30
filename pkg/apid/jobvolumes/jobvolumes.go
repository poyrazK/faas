// Package jobvolumes serves the named volumes a job attaches
// (ADR-20261228093500 §4). A change applies from the job's next run: Postgres
// fixes what a run reads when it is created.
package jobvolumes

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const bodyLimit = 16 << 10

// Store keeps the volumes jobs attach.
type Store interface {
	JobVolumes(ctx context.Context, jobIDs ...string) (map[string][]agentstore.JobVolume, error)
	JobRunVolumes(ctx context.Context, runID string) ([]agentstore.JobRunVolume, error)
	SetJobVolumes(ctx context.Context, accountID, jobID string, vols []agentstore.SandboxVolumeAttach) error
}

// Handler serves /v1/jobs/{name}/volumes and /v1/jobs/{name}/runs/{id}/volumes.
type Handler struct {
	// Enabled is apid's FAAS_APP_VOLUMES switch, which volumes of apps and
	// jobs share.
	Enabled bool
	Store   Store
	// Job and Run load what the request names for acct, or answer it.
	Job func(w http.ResponseWriter, r *http.Request, acct state.Account) (state.Job, bool)
	Run func(w http.ResponseWriter, r *http.Request, acct state.Account) (state.JobRun, bool)
	// FansOut reports a job whose runs have a task per object of a bucket
	// prefix.
	FansOut func(ctx context.Context, job state.Job) bool
	// Allowed reports the account's product flag.
	Allowed func(acct state.Account) bool
	Audit   func(ctx context.Context, action, accountID string, data map[string]any)
	Log     *slog.Logger
}

func (h *Handler) on(w http.ResponseWriter, acct state.Account) bool {
	if h == nil || !h.Enabled || h.Store == nil || !h.Allowed(acct) {
		api.WriteProblem(w, api.ErrJobVolumesUnavailable())
		return false
	}
	return true
}

// List handles GET /v1/jobs/{name}/volumes.
func (h *Handler) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.on(w, acct) {
		return
	}
	if job, ok := h.Job(w, r, acct); ok {
		h.write(w, r, job)
	}
}

// Put handles PUT /v1/jobs/{name}/volumes.
func (h *Handler) Put(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.on(w, acct) {
		return
	}
	job, ok := h.Job(w, r, acct)
	if !ok {
		return
	}
	var body api.PutJobVolumesRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, bodyLimit) {
		return
	}
	vols, problem := h.valid(r.Context(), acct.Plan, job, body.Volumes)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if err := h.Store.SetJobVolumes(r.Context(), job.AccountID, job.ID, vols); err != nil {
		api.WriteProblem(w, h.problem(r.Context(), job.ID, err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "job.volumes.updated", job.AccountID, map[string]any{"job_id": job.ID, "volumes": len(vols)})
	}
	h.write(w, r, job)
}

// RunList handles GET /v1/jobs/{name}/runs/{id}/volumes.
func (h *Handler) RunList(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.on(w, acct) {
		return
	}
	run, ok := h.Run(w, r, acct)
	if !ok {
		return
	}
	rows, err := h.Store.JobRunVolumes(r.Context(), run.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(r.Context(), run.JobID, err))
		return
	}
	out := api.JobRunVolumeList{Volumes: make([]api.JobRunVolume, len(rows))}
	for i, v := range rows {
		out.Volumes[i] = api.JobRunVolume{VolumeID: v.VolumeID, Name: v.Name, MountPath: v.MountPath, Mode: v.Mode, Version: v.VersionID,
			PublishedVersion: v.PublishedVersionID}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) write(w http.ResponseWriter, r *http.Request, job state.Job) {
	byJob, err := h.Store.JobVolumes(r.Context(), job.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(r.Context(), job.ID, err))
		return
	}
	rows := byJob[job.ID]
	out := api.JobVolumeList{Volumes: make([]api.JobVolume, len(rows))}
	for i, v := range rows {
		out.Volumes[i] = api.JobVolume{VolumeID: v.VolumeID, Name: v.Name, MountPath: v.MountPath, Mode: v.Mode, Version: v.VersionID}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// valid checks the list against the plan's count, the mount path rules and
// the job's own runs.
func (h *Handler) valid(ctx context.Context, plan api.Plan, job state.Job, in []api.JobVolumeAttach) ([]agentstore.SandboxVolumeAttach, *api.Problem) {
	if maxN := api.SandboxVolumeAttachMax[plan.PlanIndex()]; len(in) > maxN {
		return nil, api.ErrAgentLimit(plan, "SandboxVolumeAttachMax", maxN, len(in))
	}
	if detail := api.JobVolumesProblem(in); detail != "" {
		return nil, api.ErrValidation(detail)
	}
	out := make([]agentstore.SandboxVolumeAttach, 0, len(in))
	for _, v := range in {
		mode := agentstore.SandboxVolumeRO
		if v.Mode == api.SandboxVolumeModeRW {
			if h.FansOut(ctx, job) {
				return nil, api.ErrValidation("a job with an input prefix runs many tasks, and one task at a time writes a volume; attach it ro")
			}
			mode = agentstore.SandboxVolumeRW
		}
		out = append(out, agentstore.SandboxVolumeAttach{Volume: v.Volume, MountPath: v.MountPath, Mode: mode, Version: v.Version})
	}
	return out, nil
}

func (h *Handler) problem(ctx context.Context, jobID string, err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such job")
	case errors.Is(err, agentstore.ErrNamedVolumeNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxVolumeNotFound, "Volume not found",
			"the account has no such volume; list them with GET /v1/sandbox-volumes")
	case errors.Is(err, agentstore.ErrNamedVolumeVersionNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxVolumeVersionNotFound, "Volume version not found",
			"the volume has no stored version of that ID; list them with GET /v1/sandbox-volumes/{id}/versions")
	case errors.Is(err, agentstore.ErrNamedVolumeNoVersion):
		return api.NewProblem(http.StatusConflict, api.CodeVolumeNoVersion, "Volume has no stored version",
			"a job reads a stored version, and one of these volumes has none yet. Write to it first, from a sandbox or a job that attaches it rw")
	case errors.Is(err, agentstore.ErrNamedVolumeTwice):
		return api.ErrValidation("a job attaches a volume once; two entries name the same one")
	}
	if h.Log != nil {
		h.Log.ErrorContext(ctx, "job volumes", "job_id", jobID, "err", err)
	}
	return api.ErrCapacity("could not read or save the job's volumes")
}
