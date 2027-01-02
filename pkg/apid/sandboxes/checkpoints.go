package sandboxes

// adr: 20261209094558 §1 — checkpoints: a running session's memory and
// disk, captured once, for any number of sessions to start from until the
// checkpoint is deleted. apid records the checkpoint and asks for the
// capture; agentd takes it as a fork capture. A session from a checkpoint
// has its source's shape, so a create that names one takes no preset,
// image, size or network of its own.

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// CheckpointStore keeps checkpoints.
type CheckpointStore interface {
	CreateSandboxCheckpoint(ctx context.Context, a agentstore.SandboxCheckpointCreate) (agentstore.SandboxCheckpoint, error)
	SandboxCheckpoint(ctx context.Context, accountID, ref string) (agentstore.SandboxCheckpoint, error)
	SandboxCheckpoints(ctx context.Context, accountID string) ([]agentstore.SandboxCheckpoint, error)
	DeleteSandboxCheckpoint(ctx context.Context, accountID, ref string) error
	StartSandboxCheckpoint(ctx context.Context, a agentstore.SandboxCheckpointStart) ([]agentstore.Sandbox, error)
}

// checkpoints returns the store when checkpoints are on, or writes
// sandbox_unsupported.
func (h *Handler) checkpoints(w http.ResponseWriter) (CheckpointStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, ok := h.Store.(CheckpointStore)
	if !ok || !h.Persistent || !h.Checkpoints {
		api.WriteProblem(w, api.ErrSandboxUnsupported("checkpoint", "sandbox checkpoints are not available on this platform yet"))
		return nil, false
	}
	return store, true
}

// CreateCheckpoint handles POST /v1/sandboxes/{id}/checkpoints: it records
// the checkpoint, saving, and agentd captures the session. The checkpoint
// is ready once the shared store holds the capture; read it to see.
func (h *Handler) CreateCheckpoint(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.checkpoints(w)
	if !ok {
		return
	}
	var body api.CreateSandboxCheckpointRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if prob := checkpointCreateProblem(acct, body); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// A session linked to an app is checkpointed only by a caller who may
	// read the app, as it is forked.
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.checkpoint.create")
	if !ok {
		return
	}
	if prob := identityCopyProblem(sb, "checkpointed"); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if len(sb.Buckets) > 0 {
		api.WriteProblem(w, api.ErrSandboxBucketAttached("checkpointed"))
		return
	}
	k, err := store.CreateSandboxCheckpoint(r.Context(), agentstore.SandboxCheckpointCreate{AccountID: acct.ID,
		SessionID: r.PathValue("id"), Name: body.Name, Labels: body.Labels,
		Max: api.SandboxCheckpointsMax[acct.Plan.PlanIndex()]})
	if err != nil {
		api.WriteProblem(w, h.checkpointProblem(acct, "sandbox.checkpoint.create", body.Name, err))
		return
	}
	h.auditCheckpoint(r.Context(), "sandbox.checkpoint.created", k)
	httpkit.WriteJSON(w, http.StatusAccepted, checkpointView(k))
}

// checkpointCreateProblem checks a checkpoint's name, labels and the plan.
func checkpointCreateProblem(acct state.Account, body api.CreateSandboxCheckpointRequest) *api.Problem {
	if !api.ValidSandboxCheckpointName(body.Name) {
		return api.ErrValidation("name must be 1-63 lowercase letters, digits and inner hyphens")
	}
	if api.SandboxCheckpointsMax[acct.Plan.PlanIndex()] == 0 {
		return api.ErrAgentLimit(acct.Plan, "SandboxCheckpointsMax", 0, 1)
	}
	return sessionLabels(body.Labels)
}

// ListCheckpoints handles GET /v1/sandbox-checkpoints, newest first.
func (h *Handler) ListCheckpoints(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.checkpoints(w)
	if !ok {
		return
	}
	ks, err := store.SandboxCheckpoints(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.checkpoint.list", err))
		return
	}
	out := api.SandboxCheckpointList{Items: make([]api.SandboxCheckpoint, 0, len(ks))}
	for _, k := range ks {
		out.Items = append(out.Items, checkpointView(k))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetCheckpoint handles GET /v1/sandbox-checkpoints/{id}; the id may be the
// checkpoint's name.
func (h *Handler) GetCheckpoint(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.checkpoints(w)
	if !ok {
		return
	}
	ref := r.PathValue("id")
	k, err := store.SandboxCheckpoint(r.Context(), acct.ID, ref)
	if err != nil {
		api.WriteProblem(w, h.checkpointProblem(acct, "sandbox.checkpoint.read", ref, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, checkpointView(k))
}

// DeleteCheckpoint handles DELETE /v1/sandbox-checkpoints/{id}: sessions
// already started from it keep running; its capture is swept once none is
// still starting from it. A checkpoint of a session linked to an app is
// deleted only by a caller who could take or start it.
func (h *Handler) DeleteCheckpoint(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.checkpoints(w)
	if !ok {
		return
	}
	ref := r.PathValue("id")
	k, err := store.SandboxCheckpoint(r.Context(), acct.ID, ref)
	if err == nil && k.RequiresAppRead && !CanAccessLinkedApp(r, acct) {
		api.WriteProblem(w, linkedAppAccessDenied())
		return
	}
	if err == nil {
		err = store.DeleteSandboxCheckpoint(r.Context(), acct.ID, k.ID)
	}
	if err != nil {
		api.WriteProblem(w, h.checkpointProblem(acct, "sandbox.checkpoint.delete", ref, err))
		return
	}
	h.auditCheckpoint(r.Context(), "sandbox.checkpoint.deleted", k)
	w.WriteHeader(http.StatusNoContent)
}

// StartCheckpoint handles POST /v1/sandbox-checkpoints/{id}/start: count
// sessions from the checkpoint, admitted whole or not at all.
func (h *Handler) StartCheckpoint(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.checkpoints(w)
	if !ok {
		return
	}
	var body api.StartSandboxCheckpointRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	sessions, prob := h.startCheckpoint(r, acct, store, r.PathValue("id"), body, 0, 0)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	out := api.StartSandboxCheckpointResponse{Sessions: make([]api.Sandbox, 0, len(sessions))}
	for _, sb := range sessions {
		h.audit(r.Context(), "sandbox.created", sb)
		out.Sessions = append(out.Sessions, h.view(acct, sb, true))
	}
	httpkit.WriteJSON(w, http.StatusAccepted, out)
}

// createFromCheckpoint is POST /v1/sandboxes {checkpoint}: one session from
// the checkpoint. The request names no shape of its own.
func (h *Handler) createFromCheckpoint(w http.ResponseWriter, r *http.Request, acct state.Account, body createBody) {
	in := body.CreateSandboxRequest
	// Every other field is refused, not dropped: the session is the
	// checkpoint's.
	rest := in
	rest.Name, rest.GetOrCreate = "", false
	rest.Checkpoint, rest.Kind, rest.Labels, rest.IdleTimeoutS, rest.LifetimeS = "", "", nil, 0, 0
	if !unsetFields(&rest) || len(body.Manifest) > 0 || len(body.Env) > 0 {
		api.WriteProblem(w, api.ErrValidation("a session from a checkpoint takes the checkpoint's shape: give only checkpoint, name, get_or_create, kind, labels, idle_timeout_s and lifetime_s"))
		return
	}
	if !h.capabilityOn(r, acct, checkpointsCapability) {
		api.WriteProblem(w, api.ErrSandboxUnsupported("checkpoint", "sandbox checkpoints are not available to this account yet"))
		return
	}
	store, ok := h.checkpoints(w)
	if !ok {
		return
	}
	if in.GetOrCreate && h.answerNamedFrom(w, r, acct, store, body) {
		return
	}
	sessions, prob := h.startCheckpoint(r, acct, store, in.Checkpoint,
		api.StartSandboxCheckpointRequest{Name: in.Name, Count: 1, Kind: in.Kind, Labels: in.Labels}, in.IdleTimeoutS, in.LifetimeS)
	if prob != nil && prob.Code == api.CodeSandboxNameTaken {
		// Another create took the name after the lookup.
		if in.GetOrCreate && h.answerNamedFrom(w, r, acct, store, body) {
			return
		}
		prob = api.ErrSandboxNameTaken(in.Name)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	h.audit(r.Context(), "sandbox.created", sessions[0])
	httpkit.WriteJSON(w, http.StatusCreated, h.view(acct, sessions[0], true))
}

// answerNamedFrom is answerNamed for a get_or_create from a checkpoint, whose
// session has the tenant of the checkpoint's source. A deleted checkpoint has
// none: a session without a tenant is still found by its name.
func (h *Handler) answerNamedFrom(w http.ResponseWriter, r *http.Request, acct state.Account, store CheckpointStore, body createBody) bool {
	k, err := store.SandboxCheckpoint(r.Context(), acct.ID, body.Checkpoint)
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, h.checkpointProblem(acct, "sandbox.checkpoint.read", body.Checkpoint, err))
		return true
	}
	return h.answerNamed(w, r, acct, body, k.TenantID)
}

// CheckpointStartable says whether the caller may start sessions from the
// checkpoint ref now: the feature is on for the account, the checkpoint is
// ready, its linked app's access is the caller's and the calling key is
// within its budget. Context suites (ADR-20261218233807 §7.3) check it
// before recording a suite.
func (h *Handler) CheckpointStartable(r *http.Request, acct state.Account, ref string) *api.Problem {
	store, ok := h.Store.(CheckpointStore)
	if !ok || !h.Persistent || !h.Checkpoints {
		return api.ErrSandboxUnsupported("checkpoint", "sandbox checkpoints are not available on this platform yet")
	}
	if !h.capabilityOn(r, acct, checkpointsCapability) {
		return api.ErrSandboxUnsupported("checkpoint", "sandbox checkpoints are not available to this account yet")
	}
	k, err := store.SandboxCheckpoint(r.Context(), acct.ID, ref)
	switch {
	case err != nil:
		return h.checkpointProblem(acct, "sandbox.checkpoint.read", ref, err)
	case k.RequiresAppRead && !CanAccessLinkedApp(r, acct):
		return linkedAppAccessDenied()
	case k.State != agentstore.SandboxCheckpointReady:
		return api.ErrSandboxCheckpointNotReady(ref, k.State)
	}
	// The trials' sessions are started later by a worker, without the
	// caller's key; an agent key at its budget starts none now.
	return h.budgetGate(r.Context(), acct)
}

// startCheckpoint admits sessions from the checkpoint ref against the plan:
// the count, their kind, the checkpoint's shape and their timeouts.
func (h *Handler) startCheckpoint(r *http.Request, acct state.Account, store CheckpointStore, ref string,
	body api.StartSandboxCheckpointRequest, idle, lifetime int) ([]agentstore.Sandbox, *api.Problem) {
	ctx := r.Context()
	k, err := store.SandboxCheckpoint(ctx, acct.ID, ref)
	if err != nil {
		return nil, h.checkpointProblem(acct, "sandbox.checkpoint.read", ref, err)
	}
	if k.RequiresAppRead && !CanAccessLinkedApp(r, acct) {
		// Its sessions hold the linked app's access, as the source did.
		return nil, linkedAppAccessDenied()
	}
	if k.State != agentstore.SandboxCheckpointReady {
		return nil, api.ErrSandboxCheckpointNotReady(ref, k.State)
	}
	a, prob := h.checkpointStartAdmission(acct, k, body, idle, lifetime)
	if prob == nil {
		// New sessions, as a fork's: an agent key at its budget starts none
		// (ADR-20261209153953 §4), and each records the key starting it.
		prob = h.budgetGate(ctx, acct)
	}
	if prob == nil {
		a.Caps, prob = h.creatorCaps(ctx, acct)
	}
	if prob == nil {
		prob = h.createPace(acct, a.Count)
	}
	if prob != nil {
		return nil, prob
	}
	a.CreatedByKeyID = creatorKeyID(ctx)
	if a.Rules, err = h.startRules(ctx, acct.ID, k.SourceID, true); err != nil {
		return nil, h.checkpointProblem(acct, "sandbox.checkpoint.start", ref, err)
	}
	sessions, err := store.StartSandboxCheckpoint(ctx, a)
	if err != nil {
		h.unpace(acct, a.Count)
		return nil, h.checkpointProblem(acct, "sandbox.checkpoint.start", ref, err)
	}
	return sessions, nil
}

// checkpointStartAdmission checks a start against the plan, as a fork's.
func (h *Handler) checkpointStartAdmission(acct state.Account, k agentstore.SandboxCheckpoint, body api.StartSandboxCheckpointRequest,
	idle, lifetime int) (agentstore.SandboxCheckpointStart, *api.Problem) {
	idx := acct.Plan.PlanIndex()
	a := agentstore.SandboxCheckpointStart{AccountID: acct.ID, Ref: k.ID, Count: body.Count, Name: body.Name, Kind: body.Kind, Labels: body.Labels,
		QueuedMax: api.AgentRunQueuedPerAccount[idx], PersistentMax: api.SandboxPersistentMax[idx]}
	if a.Count == 0 {
		a.Count = 1
	}
	if a.Kind == "" {
		a.Kind = api.SandboxKindEphemeral
	}
	if a.Labels == nil {
		a.Labels = maps.Clone(k.Labels)
	}
	switch max := api.SandboxForkMax[idx]; {
	case a.Count < 0:
		return a, api.ErrValidation("count must be at least 1")
	case a.Count > max:
		return a, api.ErrAgentLimit(acct.Plan, "SandboxForkMax", max, a.Count)
	case a.Kind != api.SandboxKindEphemeral && a.Kind != api.SandboxKindPersistent:
		return a, api.ErrValidation("kind must be ephemeral or persistent")
	case a.Kind == api.SandboxKindPersistent && a.PersistentMax == 0:
		return a, api.ErrAgentLimit(acct.Plan, "SandboxPersistentMax", 0, a.Count)
	case k.RAMMB > api.AgentRunRAMMBMax[idx]:
		// A downgraded account cannot start a checkpoint above its plan.
		return a, api.ErrAgentLimit(acct.Plan, "AgentRunRAMMBMax", api.AgentRunRAMMBMax[idx], k.RAMMB)
	case k.Browser && !h.Browser:
		return a, api.ErrSandboxUnsupported("browser", "the sandbox browser is not available on this platform yet")
	}
	if prob := sessionLabels(a.Labels); prob != nil {
		return a, prob
	}
	if prob := api.ValidateSandboxNames(a.Name, a.Count); prob != nil {
		return a, prob
	}
	persistent := a.Kind == api.SandboxKindPersistent
	switch {
	case k.Docker && !h.Docker:
		return a, api.ErrSandboxUnsupported("docker", "Docker in sandboxes is not on for this control plane yet")
	case !persistent:
		src := agentstore.Sandbox{RAMMB: k.RAMMB, VCPU: k.VCPU, VolumeGB: k.VolumeGB}
		if prob := ephemeralForkShape(acct.Plan, h.ephemeralShape(acct.Plan), src); prob != nil {
			return a, prob
		}
	case k.VCPU > api.SandboxPersistentVCPUMax[idx]:
		// A downgraded account cannot start a checkpoint above its plan.
		return a, api.ErrAgentLimit(acct.Plan, "SandboxPersistentVCPUMax", api.SandboxPersistentVCPUMax[idx], k.VCPU)
	case k.VolumeGB > api.SandboxVolumeMaxGB[idx]:
		return a, api.ErrAgentLimit(acct.Plan, "SandboxVolumeMaxGB", api.SandboxVolumeMaxGB[idx], k.VolumeGB)
	}
	idleSec, lifetimeSec, prob := bounds(acct.Plan, idle, lifetime, persistent)
	if prob != nil {
		return a, prob
	}
	if idle > 0 {
		a.IdleTimeoutSec = idleSec
	}
	a.ExpiresAt = h.now().UTC().Add(time.Duration(lifetimeSec) * time.Second)
	return a, nil
}

// checkpointProblem maps checkpoint store errors; others go to problem.
func (h *Handler) checkpointProblem(acct state.Account, operation, ref string, err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrCheckpointExists):
		return api.ErrSandboxCheckpointExists(ref)
	case errors.Is(err, agentstore.ErrCheckpointNotReady):
		return api.ErrSandboxCheckpointNotReady(ref, "not ready")
	case errors.Is(err, agentstore.ErrSandboxNotCheckpointable):
		return api.ErrSandboxNotCheckpointable()
	case errors.Is(err, agentstore.ErrNotFound) && operation != "sandbox.checkpoint.create":
		return api.ErrSandboxCheckpointNotFound(ref)
	}
	return h.problem(acct, operation, err)
}

func checkpointView(k agentstore.SandboxCheckpoint) api.SandboxCheckpoint {
	out := api.SandboxCheckpoint{ID: k.ID, Name: k.Name, State: k.State, SourceSandboxID: k.SourceID, Labels: k.Labels,
		StoredBytes: k.StoredBytes, CreatedAt: k.CreatedAt, ReadyAt: k.ReadyAt,
		Shape: api.SandboxCheckpointShape{Kind: k.Kind, Preset: k.Preset, Image: k.ImageRef, RAMMB: k.RAMMB, VCPU: k.VCPU,
			NetworkMode: k.NetworkMode, VolumeGB: k.VolumeGB, Browser: k.Browser, Docker: k.Docker}}
	if k.OutcomeCode != "" {
		out.Error = &api.SandboxCheckpointError{Code: k.OutcomeCode, Message: k.OutcomeMessage}
	}
	return out
}

func (h *Handler) auditCheckpoint(ctx context.Context, action string, k agentstore.SandboxCheckpoint) {
	if h.Audit != nil {
		h.Audit(ctx, action, k.AccountID, map[string]any{"checkpoint_id": k.ID, "checkpoint": k.Name, "source_sandbox_id": k.SourceID})
	}
}

// unsetFields reports whether every field of req is unset. An empty list or
// map, or an empty object, counts as unset: an SDK may always send one.
func unsetFields(req *api.CreateSandboxRequest) bool {
	v := reflect.ValueOf(req).Elem()
	for i := range v.NumField() {
		if !unsetValue(v.Field(i)) {
			return false
		}
	}
	return true
}

func unsetValue(f reflect.Value) bool {
	switch f.Kind() {
	case reflect.Slice, reflect.Map:
		return f.Len() == 0
	case reflect.Pointer:
		return f.IsNil() || unsetValue(f.Elem())
	case reflect.Struct:
		for i := range f.NumField() {
			if !unsetValue(f.Field(i)) {
				return false
			}
		}
		return true
	default:
		return f.IsZero()
	}
}
