package sandboxes

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const sandboxJobDebugLifetimeSec = 15 * 60

// DebugJob admits a fresh session. The client waits for it and uses the
// connected checkout route for repository source. Workspace snapshots are
// restored through the normal session provisioning path.
func (h *Handler) DebugJob(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) || !h.configured(w) {
		return
	}
	if _, ok := sandboxJobKey(w, r); !ok {
		return
	}
	out, err := h.debugJob(r, acct, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, out)
}

func (h *Handler) debugJob(r *http.Request, acct state.Account, id string) (api.SandboxJobDebugSession, error) {
	ctx := r.Context()
	var out api.SandboxJobDebugSession
	original, err := h.Jobs.SandboxJob(ctx, acct.ID, id)
	if err != nil {
		return out, err
	}
	stored := original.Request
	req := agentstore.SandboxJobInput{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{
			SandboxCheckoutRequest: stored.SandboxCheckoutRequest,
			SnapshotID:             stored.SnapshotID, Template: stored.Template, Network: stored.Network,
			Docker: stored.Docker, RegistryCredentials: stored.RegistryCredentials,
		},
		TemplateID: stored.TemplateID, TemplateBuild: stored.TemplateBuild, SourceSnapshot: stored.SourceSnapshot,
	}
	if req.Template != "" {
		if !h.JobTemplates {
			return out, api.ErrSandboxUnsupported("template", "sandbox job templates are unavailable on this control plane")
		}
		if req.TemplateBuild == nil || req.TemplateBuild.BuildID == "" || req.TemplateID == "" {
			return out, api.NewProblem(http.StatusConflict, api.CodeSandboxTemplateBuildUnavailable,
				"Sandbox job has no pinned template build", "debug a job that recorded its template build")
		}
	}
	checkout, err := h.jobDebugSource(ctx, acct, &req, original.Progress.Checkout)
	if err != nil {
		return out, err
	}
	plan := acct.Plan.PlanIndex()
	lifetime := min(sandboxJobDebugLifetimeSec, api.SandboxMaxLifetimeSec[plan])
	admission, prob := h.jobAdmission(ctx, acct, lifetime, &req)
	if prob != nil {
		return out, prob
	}
	// The job's registry logins, sealed again for this session and checked
	// against whoever opens it; its other secrets stay out of a debug session.
	if prob := h.jobCredentials(r, acct, &req, &admission, false); prob != nil {
		return out, prob
	}
	// A debug session is a session like any other to the pace.
	if prob := h.createPace(acct, 1); prob != nil {
		return out, prob
	}
	sb, err := h.Store.CreateSandbox(ctx, admission)
	if err != nil {
		h.unpace(acct, 1)
	}
	if errors.Is(err, agentstore.ErrSandboxTemplateBuildUnavailable) && req.TemplateBuild != nil {
		return out, api.ErrSandboxTemplateBuildUnavailable(req.Template, req.TemplateBuild.BuildID)
	}
	if err != nil {
		return out, err
	}
	h.audit(ctx, "sandbox.created", sb)
	out = api.SandboxJobDebugSession{
		JobID: original.ID, SandboxID: sb.ID, State: sb.State, ExpiresAt: sb.ExpiresAt,
		SnapshotID: req.SnapshotID, Checkout: checkout, Template: req.Template,
		MaxCommandSeconds: api.SandboxExecTimeoutMaxSec[plan],
	}
	if req.TemplateBuild != nil {
		out.TemplateBuildID = req.TemplateBuild.BuildID
	}
	return out, nil
}

func (h *Handler) jobDebugSource(ctx context.Context, acct state.Account, req *agentstore.SandboxJobInput, resolved *api.SandboxCheckout) (*api.SandboxCheckoutRequest, error) {
	if err := h.prepareJobSource(ctx, acct, req, 0); err != nil {
		return nil, err
	}
	if req.SnapshotID != "" {
		return nil, nil
	}
	if resolved == nil || !canonicalSandboxSHA(resolved.CommitSHA) {
		return nil, api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady,
			"Sandbox job has no resolved commit", "debug a job with a successful source checkout")
	}
	if h.CheckJobCheckout == nil {
		return nil, api.ErrCapacity("sandbox jobs cannot check repository access")
	}
	checkout := req.SandboxCheckoutRequest
	checkout.Ref = resolved.CommitSHA
	checked, prob := h.CheckJobCheckout(ctx, acct, checkout)
	if prob != nil {
		return nil, prob
	}
	checked.Ref = checkout.Ref
	return &checked, nil
}
