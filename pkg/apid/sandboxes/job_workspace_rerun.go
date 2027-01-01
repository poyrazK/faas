package sandboxes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// WorkspaceCaptureStore holds a capture receipt independently of job
// admission, using the same reservation and retention as other keyed calls.
type WorkspaceCaptureStore interface {
	GetIdempotent(context.Context, string, string) (int, []byte, error)
	ReserveIdempotentRequest(context.Context, string, string, []byte, time.Duration) (state.IdempotencyReservation, error)
	PutIdempotent(context.Context, string, string, int, []byte) error
	ReleaseIdempotent(context.Context, string, string) error
	ReclaimIdempotent(context.Context, string, string, int, []byte) (bool, error)
	ReplaceIdempotentResponse(context.Context, string, string, int, []byte, int, []byte) (bool, error)
}

type workspaceCaptureReceipt struct {
	Request          api.SandboxJobWorkspaceRerunRequest
	SnapshotID       string
	AttemptID        string
	StartSnapshotID  string
	Checkout         *api.SandboxCheckout
	CheckoutRecorded bool
}

func workspaceCaptureKey(origin, key string) string {
	return "sandbox workspace capture\n" + origin + "\n" + key
}

func readWorkspaceCapture(status int, body []byte, req api.SandboxJobWorkspaceRerunRequest) (workspaceCaptureReceipt, error) {
	var receipt workspaceCaptureReceipt
	if (status != http.StatusCreated && status != http.StatusAccepted) || json.Unmarshal(body, &receipt) != nil ||
		uuid.Validate(receipt.SnapshotID) != nil || (status == http.StatusAccepted && (uuid.Validate(receipt.AttemptID) != nil ||
		receipt.SnapshotID != sandboxproto.JobArchiveSnapshotID(receipt.Request.SandboxID, receipt.AttemptID))) {
		return receipt, api.ErrCapacity("the sandbox workspace capture receipt is unavailable")
	}
	if receipt.Request.SandboxJobWorkspaceSource != req.SandboxJobWorkspaceSource ||
		!slices.Equal(receipt.Request.Secrets, req.Secrets) {
		return receipt, agentstore.ErrSandboxJobKeyReused
	}
	return receipt, nil
}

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
	async := strings.EqualFold(strings.TrimSpace(r.Header.Get("Prefer")), api.SandboxWorkspaceCapturePreference)
	retry := r.URL.Query().Get(api.SandboxWorkspaceCapturePollParam) == ""
	tick := time.NewTicker(workspaceCapturePollInterval)
	defer tick.Stop()
	for {
		snapshot, err := h.captureJobWorkspace(r, acct, origin, key, req, retry)
		if err != nil {
			api.WriteProblem(w, h.sandboxJobProblem(acct, err))
			return
		}
		if snapshot != "" {
			httpkit.WriteJSON(w, http.StatusCreated, api.CaptureSandboxJobWorkspaceResponse{SnapshotID: snapshot})
			return
		}
		if async {
			w.Header().Set("Retry-After", "1")
			httpkit.WriteJSON(w, http.StatusAccepted, api.CaptureSandboxJobWorkspaceResponse{Pending: true})
			return
		}
		retry = false
		select {
		case <-r.Context().Done():
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Capture in progress",
				"retry with the same key to recover the workspace capture").WithHeader("Retry-After", "1"))
			return
		case <-tick.C:
		}
	}
}

func (h *Handler) captureJobWorkspace(r *http.Request, acct state.Account, origin, key string, req api.SandboxJobWorkspaceRerunRequest, retry bool) (string, error) {
	job, exists, err := h.workspaceRerunByKey(r, acct, origin, key, req)
	if err != nil {
		return "", err
	}
	if exists {
		return job.Request.SnapshotID, nil
	}
	if h.WorkspaceCaptures == nil {
		return "", api.ErrCapacity("the sandbox workspace capture store is unavailable")
	}

	ctx, cancel := context.WithTimeout(r.Context(), api.SandboxWorkspaceCaptureTimeout)
	defer cancel()
	captureKey := workspaceCaptureKey(origin, key)
	reservation, err := h.WorkspaceCaptures.ReserveIdempotentRequest(ctx, acct.ID, captureKey, nil, 2*api.SandboxWorkspaceCaptureTimeout)
	if err != nil {
		return "", err
	}
	if reservation.InFlight {
		return "", workspaceCaptureBusy("the workspace capture is being admitted; retry with the same key")
	}
	if !reservation.Reserved {
		receipt, err := readWorkspaceCapture(reservation.Status, reservation.Body, req)
		if err != nil {
			return "", err
		}
		return h.advanceWorkspaceCapture(ctx, acct, receipt, retry)
	}

	// Validate and record the attempt before dispatching any write. A new
	// request can recover the agentd snapshot by its predetermined ID.
	attempt := uuid.NewString()
	receipt := workspaceCaptureReceipt{Request: req, AttemptID: attempt,
		SnapshotID: sandboxproto.JobArchiveSnapshotID(req.SandboxID, attempt)}
	if err := h.prepareWorkspaceCapture(r.WithContext(ctx), acct, origin, &receipt); err != nil {
		h.releaseWorkspaceCapture(ctx, acct.ID, captureKey)
		return "", err
	}
	body, err := json.Marshal(receipt)
	if err == nil {
		err = h.WorkspaceCaptures.PutIdempotent(ctx, acct.ID, captureKey, http.StatusAccepted, body)
	}
	if err != nil {
		// No remote work has started. Release only an uncommitted reservation.
		h.releaseWorkspaceCapture(ctx, acct.ID, captureKey)
		return "", err
	}
	return h.advanceWorkspaceCapture(ctx, acct, receipt, retry)
}

func (h *Handler) releaseWorkspaceCapture(ctx context.Context, account, key string) {
	save, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	_ = h.WorkspaceCaptures.ReleaseIdempotent(save, account, key)
}

func (h *Handler) prepareWorkspaceCapture(r *http.Request, acct state.Account, origin string, receipt *workspaceCaptureReceipt) error {
	ctx := r.Context()
	original, err := h.Jobs.SandboxJob(ctx, acct.ID, origin)
	if err != nil {
		return err
	}
	input, err := workspaceRerunInput(original, receipt.Request)
	if err != nil {
		return err
	}
	if prob := h.JobSecrets.bind(r, acct.ID, &input); prob != nil {
		return prob
	}
	source := receipt.Request.SandboxJobWorkspaceSource
	_, receipt.StartSnapshotID, err = h.workspaceCaptureToken(ctx, acct, source)
	if err != nil {
		return err
	}
	if original.Request.SnapshotID == "" {
		receipt.Checkout, err = h.workspaceCheckout(ctx, acct.ID, source)
		if err != nil {
			return err
		}
		receipt.CheckoutRecorded = true
	}
	return nil
}

func (h *Handler) workspaceCaptureToken(ctx context.Context, acct state.Account, source api.SandboxJobWorkspaceSource) (token, snapshotID string, err error) {
	if h.JobClient == nil {
		return "", "", api.ErrCapacity("sandbox jobs cannot access the compute service")
	}
	sb, err := h.Store.Sandbox(ctx, acct.ID, source.SandboxID)
	if err != nil {
		return "", "", err
	}
	if sb.RequiresAppRead {
		return "", "", linkedAppAccessDenied()
	}
	if sb.TenantID != "" {
		return "", "", api.ErrSandboxUnsupported("workspace source", "workspace reruns require an account sandbox")
	}
	if prob := h.CheckJobSandboxAccess(ctx, acct.ID, sb.ID); prob != nil {
		return "", "", prob
	}
	if sb.CloseRequestedAt != nil || agentstore.SandboxTerminal(sb.State) {
		return "", "", agentstore.ErrSandboxNotLive
	}
	if sb.State != agentstore.SandboxReady && sb.State != agentstore.SandboxFrozen {
		return "", "", api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox not ready",
			"wait for the source sandbox to be ready before capturing its workspace")
	}
	token = h.view(acct, sb, true).Token
	if token == "" {
		return "", "", api.ErrCapacity("could not authorize the sandbox workspace")
	}
	return token, sb.WorkspaceSnapshotID, nil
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
	if h.WorkspaceCaptures == nil {
		return job, api.ErrCapacity("the sandbox workspace capture store is unavailable")
	}
	status, body, err := h.WorkspaceCaptures.GetIdempotent(r.Context(), acct.ID, workspaceCaptureKey(origin, key))
	if errors.Is(err, state.ErrNotFound) {
		return job, api.NewProblem(http.StatusNotFound, api.CodeSandboxSnapshotNotFound,
			"Workspace capture unavailable", "capture this workspace with the same job key before submitting the rerun")
	}
	if err != nil {
		return job, err
	}
	receipt, err := readWorkspaceCapture(status, body, req.SandboxJobWorkspaceRerunRequest)
	if err != nil {
		return job, err
	}
	if receipt.SnapshotID != req.SnapshotID {
		return job, agentstore.ErrSandboxJobKeyReused
	}
	input.SnapshotID = receipt.SnapshotID
	input.WorkspaceStartSnapshotID = receipt.StartSnapshotID
	input.WorkspaceCheckout = receipt.Checkout
	if original.Request.SnapshotID == "" && !receipt.CheckoutRecorded {
		// Receipts written before checkout provenance was pinned can still
		// use the checkout receipt while it is available.
		input.WorkspaceCheckout, err = h.workspaceCheckout(r.Context(), acct.ID, receipt.Request.SandboxJobWorkspaceSource)
		if err != nil {
			return job, err
		}
	}
	return h.admitPacedJob(r, acct, key, input)
}

// workspaceCheckout loads provenance for the exact captured session and directory.
func (h *Handler) workspaceCheckout(ctx context.Context, account string, source api.SandboxJobWorkspaceSource) (*api.SandboxCheckout, error) {
	status, body, err := h.WorkspaceCaptures.GetIdempotent(ctx, account, workspaceCheckoutKey(source))
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var checkout api.SandboxCheckout
	if status != http.StatusOK || json.Unmarshal(body, &checkout) != nil ||
		checkout.SandboxID != source.SandboxID || checkout.Workdir != source.Workdir {
		return nil, api.ErrCapacity("the sandbox checkout receipt is unavailable")
	}
	return &checkout, nil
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
	if (len(stored.Cache) > 0 || stored.OutputFile != "" || stored.JUnitFile != "") && len(req.Secrets) > 0 {
		return agentstore.SandboxJobInput{}, api.ErrValidation("job caches and structured outputs cannot be combined with job secrets")
	}
	if stored.Template != "" && (stored.TemplateBuild == nil || stored.TemplateBuild.BuildID == "" || stored.TemplateID == "") {
		return agentstore.SandboxJobInput{}, api.NewProblem(http.StatusConflict, api.CodeSandboxTemplateBuildUnavailable,
			"Sandbox job has no pinned template build", "rerun a job that recorded its template build")
	}
	input := agentstore.SandboxJobInput{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{
			RAMMB:   stored.RAMMB,
			Command: stored.Command, Artifact: stored.Artifact, Network: stored.Network, TimeoutSeconds: stored.TimeoutSeconds,
			Steps: stored.Steps, Artifacts: stored.Artifacts, OnFailure: stored.OnFailure,
			Cache: stored.Cache, Concurrency: stored.Concurrency,
			OutputFile: stored.OutputFile, JUnitFile: stored.JUnitFile, TestGate: stored.TestGate, Assertions: stored.Assertions,
			Template: stored.Template, Secrets: req.Secrets, Docker: stored.Docker,
			RegistryCredentials: stored.RegistryCredentials,
		},
		TemplateID: stored.TemplateID, TemplateBuild: stored.TemplateBuild, RerunOf: original.ID,
		Definition: stored.Definition, RequestedRevision: stored.RequestedRevision,
		WorkspaceSource: &req.SandboxJobWorkspaceSource,
		PreviousOutputs: stored.PreviousOutputs, Matrix: stored.Matrix,
		GitHubEvent: rerunGitHubEvent(&original),
	}
	if original.Progress.TimeoutSeconds > 0 {
		input.TimeoutSeconds = original.Progress.TimeoutSeconds
	}
	return input, nil
}
