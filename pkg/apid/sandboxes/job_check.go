package sandboxes

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (h *Handler) CheckJob(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) || !h.configured(w) {
		return
	}
	var check api.SandboxJobCheckRequest
	if !httpkit.DecodeJSONLimit(w, r, &check, requestMaxBytes) {
		return
	}
	h.checkResolvedJob(w, r, acct, check, nil)
}

func (h *Handler) checkResolvedJob(w http.ResponseWriter, r *http.Request, acct state.Account, check api.SandboxJobCheckRequest, definition *api.SandboxJobDefinitionRef) {
	if prob := check.Validate(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if check.LocalSourceSHA256 != "" && !validSandboxSourceDigest(check.LocalSourceSHA256) {
		api.WriteProblem(w, api.ErrValidation("local_source_sha256 must be the lowercase SHA-256 of the compressed archive"))
		return
	}
	if check.SnapshotID != "" {
		id, _ := uuid.Parse(check.SnapshotID)
		check.SnapshotID = id.String()
	}
	req := agentstore.SandboxJobInput{CreateSandboxJobRequest: check.CreateSandboxJobRequest, Definition: definition}
	admission, timeout, err := h.prepareJob(r, acct, &req, check.LocalSourceBytes, true)
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	if check.LocalSourceUnpackedBytes != nil && *check.LocalSourceUnpackedBytes > sandboxJobSourceLimit(acct.Plan) {
		api.WriteProblem(w, sandboxJobSourceTooLarge(acct.Plan))
		return
	}
	out := api.SandboxJobCheck{
		Definition: definition, OutputFile: req.OutputFile, JUnitFile: req.JUnitFile, TestGate: req.TestGate, Assertions: req.Assertions,
		Steps:  (agentstore.SandboxJob{State: api.SandboxJobQueued, Request: req}).StepResults(),
		Preset: admission.Preset, Template: req.Template, Network: *req.EffectiveNetwork,
		Secrets: req.Secrets, RAMMB: admission.RAMMB, TimeoutSeconds: timeout,
		MaxTimeoutSeconds: api.SandboxExecTimeoutMaxSec[acct.Plan.PlanIndex()],
	}
	if req.TemplateBuild != nil {
		out.TemplateBuildID = req.TemplateBuild.BuildID
	}
	switch {
	case check.LocalSourceBytes > 0:
		out.Source = api.SandboxJobCheckSource{Kind: api.SandboxJobSourceLocal, Bytes: check.LocalSourceBytes}
		if check.LocalSourceSHA256 != "" {
			if prob := h.checkLocalSourceQuota(r, acct, check); prob != nil {
				api.WriteProblem(w, prob)
				return
			}
			out.Source.QuotaChecked = true
		}
	case req.SourceSnapshot != nil:
		out.Source = api.SandboxJobCheckSource{Kind: api.SandboxJobSourceSnapshot, SnapshotID: req.SourceSnapshot.ID, Bytes: req.SourceSnapshot.Bytes}
	default:
		if h.CheckJobCheckout == nil {
			api.WriteProblem(w, api.ErrCapacity("sandbox jobs cannot check repository access"))
			return
		}
		checkout, prob := h.CheckJobCheckout(r.Context(), acct, req.SandboxCheckoutRequest)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		out.Source = api.SandboxJobCheckSource{Kind: api.SandboxJobSourceRepository, Repository: checkout.Repository, Ref: checkout.Ref}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) checkLocalSourceQuota(r *http.Request, acct state.Account, check api.SandboxJobCheckRequest) *api.Problem {
	existing, err := h.SourceSnapshots.CheckSandboxSourceSnapshot(r.Context(), agentstore.SnapshotReservation{
		AccountID: acct.ID, MaxBytes: check.LocalSourceBytes, QuotaBytes: api.SandboxSnapshotBytesPerAccount[acct.Plan.PlanIndex()],
	}, check.LocalSourceSHA256)
	if err != nil {
		return h.sandboxJobProblem(acct, err)
	}
	if existing.ID == "" {
		return nil
	}
	expected := existing.Bytes
	if existing.State == agentstore.SandboxSnapshotPending {
		expected = existing.ReservedBytes
	}
	if expected != check.LocalSourceBytes {
		return api.ErrValidation("local_source_bytes does not match the existing source archive")
	}
	return nil
}
