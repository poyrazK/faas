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
	if prob := check.Validate(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if check.SnapshotID != "" {
		id, _ := uuid.Parse(check.SnapshotID)
		check.SnapshotID = id.String()
	}
	req := agentstore.SandboxJobInput{CreateSandboxJobRequest: check.CreateSandboxJobRequest}
	admission, timeout, err := h.prepareJob(r, acct, &req, check.LocalSourceBytes)
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	if check.LocalSourceUnpackedBytes != nil && *check.LocalSourceUnpackedBytes > sandboxJobSourceLimit(acct.Plan) {
		api.WriteProblem(w, sandboxJobSourceTooLarge(acct.Plan))
		return
	}
	out := api.SandboxJobCheck{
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
