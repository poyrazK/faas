package sandboxes

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// CaptureJobWorkspace is the independently replayable capture step. Its
// response lets a client retry admission even if the original session ends.
func (h *Handler) CaptureJobWorkspace(w http.ResponseWriter, r *http.Request, acct state.Account) {
	origin, key, ok := h.workspaceRerunIDs(w, r, acct)
	if !ok {
		return
	}
	var req api.SandboxJobWorkspaceRerunRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	if prob := req.Normalize(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	snapshot, err := h.captureJobWorkspace(r, acct, origin, key, req)
	if err != nil {
		// A readiness or capacity refusal can clear with the same key.
		httpkit.SkipIdempotentReplay(w)
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, api.CaptureSandboxJobWorkspaceResponse{SnapshotID: snapshot})
}

func (h *Handler) captureJobWorkspace(r *http.Request, acct state.Account, origin, key string, req api.SandboxJobWorkspaceRerunRequest) (string, error) {
	job, exists, err := h.workspaceRerunByKey(r, acct, origin, key, req)
	if err != nil {
		return "", err
	}
	if exists {
		return job.Request.SnapshotID, nil
	}
	original, err := h.Jobs.SandboxJob(r.Context(), acct.ID, origin)
	if err != nil {
		return "", err
	}
	input, err := workspaceRerunInput(original, req)
	if err != nil {
		return "", err
	}
	if prob := h.JobSecrets.bind(r, acct.ID, &input); prob != nil {
		return "", prob
	}
	return h.captureWorkspaceSource(r, acct, req.SandboxJobWorkspaceSource)
}

func (h *Handler) captureWorkspaceSource(r *http.Request, acct state.Account, source api.SandboxJobWorkspaceSource) (string, error) {
	ctx := r.Context()
	if h.JobClient == nil {
		return "", api.ErrCapacity("sandbox jobs cannot access the compute service")
	}
	sb, err := h.Store.Sandbox(ctx, acct.ID, source.SandboxID)
	if err != nil {
		return "", err
	}
	if sb.RequiresAppRead {
		return "", linkedAppAccessDenied()
	}
	if sb.TenantID != "" {
		return "", api.ErrSandboxUnsupported("workspace source", "workspace reruns require an account sandbox")
	}
	if prob := h.CheckJobSandboxAccess(ctx, acct.ID, sb.ID); prob != nil {
		return "", prob
	}
	if sb.CloseRequestedAt != nil || agentstore.SandboxTerminal(sb.State) {
		return "", agentstore.ErrSandboxNotLive
	}
	if sb.State != agentstore.SandboxReady && sb.State != agentstore.SandboxFrozen {
		return "", api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox not ready",
			"wait for the source sandbox to be ready before capturing its workspace")
	}
	token := h.view(acct, sb, true).Token
	if token == "" {
		return "", api.ErrCapacity("could not authorize the sandbox workspace")
	}
	snap, err := h.JobClient.PersistSandboxWorkspace(ctx, sb.ID, token, source.Workdir)
	if err != nil {
		var remote *api.APIError
		if errors.As(err, &remote) {
			return "", &remote.Problem
		}
		return "", err
	}
	id, err := uuid.Parse(snap.SnapshotID)
	if err != nil {
		return "", api.ErrCapacity("the workspace capture did not return a snapshot ID")
	}
	return id.String(), nil
}

// SubmitWorkspaceRerun admits a new job using the captured source and the
// parent job's recorded settings.
func (h *Handler) SubmitWorkspaceRerun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	origin, key, ok := h.workspaceRerunIDs(w, r, acct)
	if !ok {
		return
	}
	var req api.SubmitSandboxJobWorkspaceRerunRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	if prob := req.Normalize(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	snapshot, err := uuid.Parse(req.SnapshotID)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("snapshot_id must be a captured workspace snapshot ID"))
		return
	}
	req.SnapshotID = snapshot.String()
	job, err := h.submitWorkspaceRerun(r, acct, origin, key, req)
	h.writeJob(w, acct, job, err, http.StatusAccepted)
}

func (h *Handler) submitWorkspaceRerun(r *http.Request, acct state.Account, origin, key string, req api.SubmitSandboxJobWorkspaceRerunRequest) (agentstore.SandboxJob, error) {
	job, exists, err := h.workspaceRerunByKey(r, acct, origin, key, req.SandboxJobWorkspaceRerunRequest)
	if err != nil {
		return job, err
	}
	if exists {
		if job.Request.SnapshotID != req.SnapshotID {
			return job, agentstore.ErrSandboxJobKeyReused
		}
		return job, nil
	}
	original, err := h.Jobs.SandboxJob(r.Context(), acct.ID, origin)
	if err != nil {
		return job, err
	}
	input, err := workspaceRerunInput(original, req.SandboxJobWorkspaceRerunRequest)
	if err != nil {
		return job, err
	}
	input.SnapshotID = req.SnapshotID
	return h.admitJob(r, acct, key, input)
}

func (h *Handler) workspaceRerunIDs(w http.ResponseWriter, r *http.Request, acct state.Account) (string, string, bool) {
	if !h.jobStoreAvailable(w) || !h.configured(w) {
		return "", "", false
	}
	key, ok := sandboxJobKey(w, r)
	if !ok {
		return "", "", false
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, agentstore.ErrNotFound))
		return "", "", false
	}
	return id.String(), key, true
}

func (h *Handler) workspaceRerunByKey(r *http.Request, acct state.Account, origin, key string, req api.SandboxJobWorkspaceRerunRequest) (agentstore.SandboxJob, bool, error) {
	var empty agentstore.SandboxJob
	if len(req.Secrets) > 0 {
		if prob := h.JobSecrets.authorize(r); prob != nil {
			return empty, false, prob
		}
	}
	job, err := h.Jobs.SandboxJobByKey(r.Context(), acct.ID, key)
	if errors.Is(err, agentstore.ErrNotFound) {
		return empty, false, nil
	}
	if err != nil {
		return empty, false, err
	}
	if !job.SameWorkspaceRerun(origin, req.SandboxJobWorkspaceSource, req.Secrets) {
		return empty, false, agentstore.ErrSandboxJobKeyReused
	}
	return job, true, nil
}

func workspaceRerunInput(original agentstore.SandboxJob, req api.SandboxJobWorkspaceRerunRequest) (agentstore.SandboxJobInput, error) {
	stored := original.Request
	if stored.Template != "" && (stored.TemplateBuild == nil || stored.TemplateBuild.BuildID == "" || stored.TemplateID == "") {
		return agentstore.SandboxJobInput{}, api.NewProblem(http.StatusConflict, api.CodeSandboxTemplateBuildUnavailable,
			"Sandbox job has no pinned template build", "rerun a job that recorded its template build")
	}
	input := agentstore.SandboxJobInput{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{
			Command: stored.Command, Artifact: stored.Artifact, Network: stored.Network, TimeoutSeconds: stored.TimeoutSeconds,
			Template: stored.Template, Secrets: req.Secrets,
		},
		TemplateID: stored.TemplateID, TemplateBuild: stored.TemplateBuild, RerunOf: original.ID,
		WorkspaceSource: &req.SandboxJobWorkspaceSource,
	}
	if original.Progress.TimeoutSeconds > 0 {
		input.TimeoutSeconds = original.Progress.TimeoutSeconds
	}
	return input, nil
}
