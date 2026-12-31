package sandboxes

// adr: 20261027090013 item 16 — batch create: N sessions alike in one call,
// for eval harnesses. One admission check against the plan, one round trip,
// and all or nothing: the store admits the whole batch in one transaction
// under the account's lock, so a cap reached partway admits none.

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// BatchStore admits sessions in batches; *agentstore.Store implements it.
type BatchStore interface {
	CreateSandboxes(ctx context.Context, a agentstore.SandboxAdmission, n int) ([]agentstore.Sandbox, error)
}

// batchBody is a create request plus the batch's size.
type batchBody struct {
	createBody
	Count int `json:"count"`
}

// BatchCreate handles POST /v1/sandboxes:batch_create. It answers 201 with
// the queued sessions, each with its session token.
func (h *Handler) BatchCreate(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	store, ok := h.Store.(BatchStore)
	if !ok {
		api.WriteProblem(w, api.ErrSandboxUnsupported("batch_create", "batch create is unavailable on this control-plane host; create sessions one at a time"))
		return
	}
	var body batchBody
	if !httpkit.DecodeJSONLimit(w, r, &body, int64(api.SandboxCreateRequestMaxBytes)) {
		return
	}
	if body.Checkpoint != "" {
		// ADR-20261209094558 §1.4: N sessions from a checkpoint is a start.
		api.WriteProblem(w, api.ErrValidation("checkpoint is not a batch_create option; start N sessions from a checkpoint with POST /v1/sandbox-checkpoints/{id}/start {count}"))
		return
	}
	if body.GetOrCreate {
		api.WriteProblem(w, api.ErrValidation("get_or_create is not a batch_create option: it finds one session; create the sessions one at a time"))
		return
	}
	if prob := batchCount(acct.Plan, body.Count); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := api.ValidateSandboxNames(body.Name, body.Count); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := batchVolumesProblem(body.Count, body.Volumes); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	admission, prob := h.createAdmission(r, acct, &body.createBody)
	if prob == nil {
		prob = h.createPace(acct, body.Count)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	admission.Name = body.Name
	created, err := store.CreateSandboxes(r.Context(), admission, body.Count)
	if err != nil {
		h.unpace(acct, body.Count)
		api.WriteProblem(w, h.problem(acct, "sandbox.batch_create", err))
		return
	}
	out := api.CreateSandboxesResponse{Sandboxes: make([]api.Sandbox, 0, len(created))}
	for _, sb := range created {
		h.audit(r.Context(), "sandbox.created", sb)
		out.Sandboxes = append(out.Sandboxes, h.view(acct, sb, true))
	}
	httpkit.WriteJSON(w, http.StatusCreated, out)
}

// batchCount checks a batch's size against the plan.
func batchCount(plan api.Plan, count int) *api.Problem {
	max := api.SandboxBatchCreateMax[plan.PlanIndex()]
	switch {
	case count < 1:
		return api.ErrValidation("count must be at least 1")
	case count > max:
		return api.ErrAgentLimit(plan, "SandboxBatchCreateMax", max, count)
	}
	return nil
}
