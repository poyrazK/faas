package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type SandboxJobStore interface {
	SandboxJobByKey(context.Context, string, string) (agentstore.SandboxJob, error)
	CreateSandboxJob(context.Context, agentstore.SandboxAdmission, string, agentstore.SandboxJobInput, time.Time) (agentstore.SandboxJob, error)
	SandboxJob(context.Context, string, string) (agentstore.SandboxJob, error)
	ListSandboxJobs(context.Context, string, api.SandboxJobListParams) (api.SandboxJobList, error)
	CancelSandboxJob(context.Context, string, string) (agentstore.SandboxJob, error)
	ClaimSandboxJob(context.Context) (agentstore.SandboxJob, error)
	ClaimSandboxJobWithoutArchiving(context.Context) (agentstore.SandboxJob, error)
	RenewSandboxJobLease(context.Context, string, string) error
	SaveSandboxJob(context.Context, agentstore.SandboxJob, time.Duration, bool) error
	ReleaseSandboxJob(context.Context, string, string, string) error
	PruneSandboxJobs(context.Context) error
}

func (h *Handler) CreateJob(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) || !h.configured(w) {
		return
	}
	ctx := r.Context()
	key, ok := sandboxJobKey(w, r)
	if !ok {
		return
	}
	var req api.CreateSandboxJobRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	if prob := req.Validate(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if req.SnapshotID != "" {
		id, _ := uuid.Parse(req.SnapshotID)
		req.SnapshotID = id.String()
	}
	input := agentstore.SandboxJobInput{CreateSandboxJobRequest: req}
	job, err := h.Jobs.SandboxJobByKey(ctx, acct.ID, key)
	if err == nil {
		if !job.SameRequest(input) {
			api.WriteProblem(w, sandboxJobKeyReused())
			return
		}
		httpkit.WriteJSON(w, http.StatusAccepted, job.View())
		return
	}
	if !errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, h.problem(acct, "sandbox.job.lookup", err))
		return
	}
	job, err = h.admitJob(r, acct, key, input)
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, job.View())
}

// ReplayJobLocalSource recovers a submission without requiring its old
// snapshot to exist or admitting work for a missing key.
func (h *Handler) ReplayJobLocalSource(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) || !h.configured(w) {
		return
	}
	key, ok := sandboxJobKey(w, r)
	if !ok {
		return
	}
	var req api.SandboxJobLocalSourceReplayRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	if req.SourceBytes <= 0 || !validSandboxSourceDigest(req.SourceSHA256) {
		api.WriteProblem(w, api.ErrValidation("give positive archive bytes and a lowercase SHA-256"))
		return
	}
	if req.SnapshotID != "" || req.SandboxCheckoutRequest != (api.SandboxCheckoutRequest{}) {
		api.WriteProblem(w, api.ErrValidation("local source replay requires only the archive bytes and digest"))
		return
	}
	if prob := req.ValidateCommand(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	job, err := h.Jobs.SandboxJobByKey(r.Context(), acct.ID, key)
	if err != nil {
		h.writeJob(w, acct, job, err, http.StatusOK)
		return
	}
	snapshot := job.Request.SourceSnapshot
	req.SnapshotID = job.Request.SnapshotID
	if snapshot == nil || snapshot.SandboxID != "" || snapshot.Bytes != req.SourceBytes || snapshot.SHA256 != req.SourceSHA256 ||
		!job.SameRequest(agentstore.SandboxJobInput{CreateSandboxJobRequest: req.CreateSandboxJobRequest}) {
		api.WriteProblem(w, sandboxJobKeyReused())
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, job.View())
}

func (h *Handler) admitJob(r *http.Request, acct state.Account, key string, req agentstore.SandboxJobInput) (agentstore.SandboxJob, error) {
	admission, _, err := h.prepareJob(r, acct, &req, 0, false)
	if err != nil {
		return agentstore.SandboxJob{}, err
	}
	retain := time.Duration(api.SandboxSnapshotRetentionDays[acct.Plan.PlanIndex()]) * 24 * time.Hour
	job, err := h.Jobs.CreateSandboxJob(r.Context(), admission, key, req, admission.ExpiresAt.Add(retain))
	if req.TemplateBuild != nil && errors.Is(err, agentstore.ErrSandboxTemplateBuildUnavailable) {
		return job, api.ErrSandboxTemplateBuildUnavailable(req.Template, req.TemplateBuild.BuildID)
	}
	return job, err
}

// prepareJob resolves admission metadata without reserving resources or
// opening a checkout. localSourceBytes is only set for a pending CLI upload;
// check marks a dry run, which opens and seals no credential.
func (h *Handler) prepareJob(r *http.Request, acct state.Account, req *agentstore.SandboxJobInput, localSourceBytes int64,
	check bool) (agentstore.SandboxAdmission, int, error) {
	var admission agentstore.SandboxAdmission
	if prob := h.JobSecrets.bind(r, acct.ID, req); prob != nil {
		return admission, 0, prob
	}
	ctx := r.Context()
	if req.Template != "" && !h.JobTemplates {
		return admission, 0, api.ErrSandboxUnsupported("template", "sandbox job templates are unavailable on this control plane")
	}
	idx := acct.Plan.PlanIndex()
	if h.JobClient == nil {
		return admission, 0, api.ErrCapacity("sandbox jobs cannot access the compute service")
	}
	if err := h.prepareJobSource(ctx, acct, req, localSourceBytes); err != nil {
		return admission, 0, err
	}
	maxTimeout := api.SandboxExecTimeoutMaxSec[idx]
	if req.TimeoutSeconds > maxTimeout {
		return admission, 0, api.ErrAgentLimit(acct.Plan, "SandboxExecTimeoutMaxSec", maxTimeout, req.TimeoutSeconds)
	}
	if req.Artifact != "" && h.Files == nil {
		return admission, 0, api.ErrCapacity("sandbox job archive storage is unavailable")
	}
	timeout := maxTimeout
	if req.TimeoutSeconds > 0 {
		timeout = req.TimeoutSeconds
	}
	lifetime := timeout + 300
	if req.Artifact != "" {
		lifetime += api.SandboxPersistTimeoutSec
	}
	lifetime = min(api.SandboxMaxLifetimeSec[idx], lifetime)
	admission, prob := h.jobAdmission(ctx, acct, lifetime, req)
	if prob != nil {
		return admission, 0, prob
	}
	if prob := h.jobCredentials(r, acct, req, &admission, check); prob != nil {
		return admission, 0, prob
	}
	// An explicit allow rule fully covered by a deny rule cannot reach even
	// its own hostname. A rerun still inherits stricter policy on its old job.
	if req.RerunOf == "" && req.Network != nil {
		for _, domain := range req.Network.Allow {
			if api.SandboxEgressRuleDenied(domain, admission.EgressDeny) {
				return admission, 0, api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxJobDomainDenied,
					"Sandbox job domain denied", fmt.Sprintf("network.allow rule %q is blocked by the effective deny rules; remove the rule or adjust the deny policy", domain))
			}
		}
	}
	req.EffectiveNetwork = &api.SandboxNetwork{Mode: admission.NetworkMode, Allow: admission.EgressAllow, Deny: admission.EgressDeny}
	if admission.EgressProxyID != "" {
		req.EffectiveNetwork.EgressProxy = req.Network.EgressProxy
	}
	return admission, timeout, nil
}

func (h *Handler) prepareJobSource(ctx context.Context, acct state.Account, req *agentstore.SandboxJobInput, localSourceBytes int64) error {
	idx := acct.Plan.PlanIndex()
	switch {
	case localSourceBytes > 0:
		if h.SourceSnapshots == nil || h.Files == nil {
			return api.ErrCapacity("sandbox source storage is unavailable")
		}
		if _, prob := sandboxSourceQuota(acct.Plan, localSourceBytes); prob != nil {
			return prob
		}
	case req.SnapshotID == "":
		if h.OpenCheckout == nil || h.PublishCheckout == nil {
			return api.ErrCapacity("sandbox jobs cannot access the checkout service")
		}
		if api.AgentCheckoutArchiveMaxBytes[idx] <= 0 {
			return api.ErrSandboxUnsupported("checkout", "connected repository checkout is unavailable on this plan")
		}
	default:
		snapshot, err := h.readySnapshot(ctx, acct.ID, req.SnapshotID)
		if errors.Is(err, agentstore.ErrNotFound) {
			return agentstore.ErrSnapshotUnavailable
		}
		if err != nil {
			return err
		}
		if snapshot.RequiresAppRead {
			return agentstore.ErrSnapshotUnavailable
		}
		if snapshot.SandboxID != uuid.Nil.String() {
			confidential, err := h.sandboxJobUsesSecrets(ctx, acct.ID, snapshot.SandboxID)
			if err != nil {
				return err
			}
			if confidential {
				return agentstore.ErrSnapshotUnavailable
			}
		}
		if req.WorkspaceSource != nil && snapshot.SandboxID != req.WorkspaceSource.SandboxID {
			return agentstore.ErrSnapshotUnavailable
		}
		if req.SourceSnapshot != nil && snapshot.SHA256 != req.SourceSnapshot.SHA256 {
			return agentstore.ErrSnapshotUnavailable
		}
		if err := h.checkSandboxJobSnapshot(ctx, acct.Plan, snapshot); err != nil {
			return err
		}
		view := snapshotView(snapshot)
		req.SourceSnapshot = &view
	}
	return nil
}

func (h *Handler) jobAdmission(ctx context.Context, acct state.Account, lifetime int, req *agentstore.SandboxJobInput) (agentstore.SandboxAdmission, *api.Problem) {
	body := createBody{CreateSandboxRequest: api.CreateSandboxRequest{
		Kind: api.SandboxKindEphemeral, LifetimeS: lifetime, SnapshotID: req.SnapshotID, Template: req.Template, Network: req.Network,
		Docker: req.Docker,
	}}
	if req.Template == "" {
		body.Preset = "codex"
	}
	if prob := h.platformImage(&body); prob != nil {
		return agentstore.SandboxAdmission{}, prob
	}
	a, prob := h.admission(ctx, acct, body)
	if prob != nil || req.Template == "" {
		return a, prob
	}
	if req.TemplateBuild == nil {
		t, prob := h.readyTemplate(ctx, acct, req.Template)
		if prob != nil {
			return a, prob
		}
		req.TemplateID = t.ID
		req.TemplateBuild = &agentstore.SandboxJobTemplateBuild{BuildID: t.LiveDeploymentID, SandboxTemplateSpec: t.SandboxTemplateSpec}
	}
	// The store checks that the recorded build still belongs to the template.
	a.ImageRef = api.SandboxTemplateRefPrefix + req.Template
	a.TemplateID, a.TemplateBuild = req.TemplateID, req.TemplateBuild
	return a, nil
}

func (h *Handler) ListJobs(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) {
		return
	}
	q := r.URL.Query()
	params := api.SandboxJobListParams{Repository: q.Get("repo"), State: q.Get("state"), Before: q.Get("before")}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			api.WriteProblem(w, api.ErrValidation("limit must be between 1 and "+strconv.Itoa(api.AgentListPageMax)))
			return
		}
		params.Limit = n
	}
	if prob := params.Validate(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if params.Before != "" {
		cursor, _ := uuid.Parse(params.Before)
		params.Before = cursor.String()
	}
	page, err := h.Jobs.ListSandboxJobs(r.Context(), acct.ID, params)
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, page)
}

func (h *Handler) RerunJob(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) || !h.configured(w) {
		return
	}
	key, ok := sandboxJobKey(w, r)
	if !ok {
		return
	}
	origin, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, agentstore.ErrNotFound))
		return
	}
	job, err := h.rerunJob(r, acct, origin.String(), key)
	h.writeJob(w, acct, job, err, http.StatusAccepted)
}

func (h *Handler) rerunJob(r *http.Request, acct state.Account, origin, key string) (agentstore.SandboxJob, error) {
	ctx := r.Context()
	job, err := h.Jobs.SandboxJobByKey(ctx, acct.ID, key)
	if err == nil {
		if !job.SameRequest(agentstore.SandboxJobInput{RerunOf: origin}) {
			return agentstore.SandboxJob{}, agentstore.ErrSandboxJobKeyReused
		}
		return job, nil
	}
	if !errors.Is(err, agentstore.ErrNotFound) {
		return job, err
	}
	original, err := h.Jobs.SandboxJob(ctx, acct.ID, origin)
	if err != nil {
		return job, err
	}
	// Keep the original request. Admission resolves its effective network
	// again using the account policy in force for this new job.
	input := original.Request
	// Manual reruns have their own lifetime, even after the workflow ends.
	input.WorkflowRunID = ""
	input.RerunOf = original.ID
	input.WorkspaceSource = nil
	if input.SnapshotID == "" {
		checkout := original.Progress.Checkout
		if checkout == nil || !canonicalSandboxSHA(checkout.CommitSHA) {
			return job, api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox job has no resolved commit",
				"rerun a job with a successful source checkout")
		}
		input.Ref = checkout.CommitSHA
	}
	if original.Progress.TimeoutSeconds > 0 {
		input.TimeoutSeconds = original.Progress.TimeoutSeconds
	}
	return h.admitJob(r, acct, key, input)
}

func sandboxJobKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := r.Header.Get("Idempotency-Key")
	if !api.ValidSandboxJobKey(key) {
		api.WriteProblem(w, api.ErrValidation("Idempotency-Key must contain 1 to 128 printable ASCII characters without spaces"))
		return "", false
	}
	return key, true
}

func (h *Handler) GetJob(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) {
		return
	}
	job, err := h.Jobs.SandboxJob(r.Context(), acct.ID, r.PathValue("id"))
	h.writeJob(w, acct, job, err, http.StatusOK)
}

func (h *Handler) CancelJob(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) {
		return
	}
	job, err := h.Jobs.CancelSandboxJob(r.Context(), acct.ID, r.PathValue("id"))
	h.writeJob(w, acct, job, err, http.StatusAccepted)
}

func (h *Handler) JobLogs(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) {
		return
	}
	stdout, err1 := sandboxJobLogOffset(r.URL.Query().Get("stdout_offset"))
	stderr, err2 := sandboxJobLogOffset(r.URL.Query().Get("stderr_offset"))
	if err1 != nil || err2 != nil {
		api.WriteProblem(w, api.ErrValidation("log offsets must be nonnegative byte positions"))
		return
	}
	job, err := h.Jobs.SandboxJob(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	if len(job.Request.SecretBindings) != 0 {
		if prob := h.JobSecrets.authorize(r); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	logs := job.Progress.Logs
	out, stdout := sandboxJobLogPage(logs.Stdout, stdout, api.SandboxMCPStreamMaxBytes)
	errout, stderr := sandboxJobLogPage(logs.Stderr, stderr, api.SandboxMCPStreamMaxBytes-len(out))
	view := job.View()
	httpkit.WriteJSON(w, http.StatusOK, api.SandboxJobLogs{
		Phase: view.Phase, Stdout: out, Stderr: errout, StdoutOffset: stdout, StderrOffset: stderr, Truncated: logs.Truncated,
		Done: view.Done() && stdout >= int64(len(logs.Stdout)) && stderr >= int64(len(logs.Stderr)),
	})
}

func sandboxJobLogOffset(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if value < 0 {
		return 0, errors.New("negative log offset")
	}
	return value, err
}

func sandboxJobLogPage(data []byte, offset int64, maxBytes int) ([]byte, int64) {
	if offset >= int64(len(data)) {
		return nil, offset
	}
	end := min(offset+int64(maxBytes), int64(len(data)))
	return slices.Clone(data[offset:end]), end
}

func (h *Handler) jobStoreAvailable(w http.ResponseWriter) bool {
	if h.Jobs == nil {
		api.WriteProblem(w, api.ErrCapacity("sandbox jobs are unavailable on this control-plane host"))
		return false
	}
	return true
}

func (h *Handler) writeJob(w http.ResponseWriter, acct state.Account, job agentstore.SandboxJob, err error, status int) {
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	httpkit.WriteJSON(w, status, job.View())
}

func (h *Handler) sandboxJobProblem(acct state.Account, err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Sandbox job not found", "the account has no such sandbox job")
	case errors.Is(err, agentstore.ErrSandboxJobWorkflowUnavailable):
		return api.ErrValidation("workflow_run_id must reference an active code workflow in this account")
	case errors.Is(err, agentstore.ErrSandboxJobKeyReused):
		return sandboxJobKeyReused()
	default:
		return h.problem(acct, "sandbox.job", err)
	}
}

func sandboxJobKeyReused() *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeIdempotencyKeyReused,
		"Idempotency-Key reused", "send the original sandbox job request or use a new key")
}
