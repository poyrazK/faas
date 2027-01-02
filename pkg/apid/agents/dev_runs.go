package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Dev runs (ADR-20261223120000 §7) run an agent as a gregale.yaml on the
// caller's machine declares it, with their local working files.

// DevRunStore is the store side of dev runs; *agentstore.Store implements it.
type DevRunStore interface {
	AdmitDevRun(ctx context.Context, a agentstore.Admission, target agentstore.DeployTarget, declared agentstore.DeployedAgent) (agentstore.Run, error)
	ReserveDevSource(ctx context.Context, accountID string, source agentstore.RunSource, quota int64) (bool, error)
	CompleteDevSource(ctx context.Context, accountID, sha256 string) error
	RunInputUntrusted(ctx context.Context, accountID, runID string) (bool, error)
	SweepDevSources(ctx context.Context, accountID string, cutoff time.Time, limit int, remove agentstore.DevSourceRemover) (int, error)
}

// CreateDevRun handles POST /v1/agents/{agent}/dev-runs.
func (h *Handler) CreateDevRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.Store.(DevRunStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("dev runs are unavailable on this control-plane host"))
		return
	}
	var body api.CreateAgentDevRunRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentDevRunRequestMaxBytes) {
		return
	}
	if prob := replayRequest(&body); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if len(body.Definition) > 0 && (h.CodeAllowed == nil || !h.CodeAllowed(acct)) {
		api.WriteProblem(w, api.ErrValidation("agents written in TypeScript are not available for this account"))
		return
	}
	declared, prob := h.devAgent(r.PathValue("agent"), body, acct.Plan)
	if prob == nil {
		prob = h.outcomeChecksProblem(acct, declared.Spec)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	admission, prob := devAdmission(body)
	if prob == nil && body.ReplayOf != "" {
		prob = h.replayAdmission(r.Context(), store, acct, declared.Name, body.ReplayOf, &admission)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	target, prob := h.devTarget(r.Context(), acct, body.App)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := h.environmentProblem(acct, declared.Spec.Harness); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := h.devImage(r.Context(), acct, declared.Spec, body); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	admission.AccountID, admission.Agent, admission.Limits = acct.ID, declared.Name, agentstore.PlanLimits(acct.Plan)
	run, err := store.AdmitDevRun(r.Context(), admission, target, declared)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.dev_run", err))
		return
	}
	h.Audit(r.Context(), "agent_run.created", acct.ID, map[string]any{"run_id": run.ID, "agent_id": run.AgentID,
		"version": run.AgentVersion, "trigger": run.Trigger})
	httpkit.WriteJSON(w, http.StatusAccepted, runJSON(run))
}

// devAgent reads one agent of the request's manifest with the checks of a
// deploy. Triggers are dropped: only a release starts runs. Deliveries are
// dropped too unless the caller asks for them, and so are keep_workspace and
// checkpoints: nothing can continue a run of the hidden agent.
func (h *Handler) devAgent(name string, body api.CreateAgentDevRunRequest, plan api.Plan) (agentstore.DeployedAgent, *api.Problem) {
	invalid := func(err error) (agentstore.DeployedAgent, *api.Problem) {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	m, err := gregalemanifest.ParseBytes([]byte(body.Manifest))
	if err != nil {
		return invalid(err)
	}
	if err := m.ValidateForPlan(plan); err != nil {
		return invalid(err)
	}
	for i := range m.Agents {
		if m.Agents[i].Name != name {
			continue
		}
		declared, prob := h.devDeclared(m.Agents[i], body, plan)
		if prob != nil {
			return agentstore.DeployedAgent{}, prob
		}
		declared.Spec.Triggers, declared.Spec.Rollout = nil, nil
		// Nor does it teach the agent anything (ADR-20261224201500).
		declared.Spec.KeepWorkspace, declared.Spec.Checkpoints, declared.Spec.Memory = false, false, nil
		if body.Test != nil {
			if body.Deliver {
				return agentstore.DeployedAgent{}, api.ErrValidation("a test run makes no deliveries")
			}
			declared.Spec.CapabilityPolicy = agenttests.Policy(declared.Spec.CapabilityPolicy, body.Test.AllowTools)
		}
		if body.Test == nil || len(body.AllowTools) > 0 {
			if prob := allowDevTools(&declared.Spec, body); prob != nil {
				return agentstore.DeployedAgent{}, prob
			}
		}
		if !body.Deliver {
			declared.Spec.Deliveries = nil
		}
		return declared, nil
	}
	return agentstore.DeployedAgent{}, api.NewProblem(http.StatusNotFound, api.CodeAgentNotFound, "Agent not found",
		fmt.Sprintf("gregale.yaml declares no agent named %q", name))
}

// allowDevTools leaves a dev run the agent's own tools that it may use.
func allowDevTools(spec *agentstore.VersionSpec, body api.CreateAgentDevRunRequest) *api.Problem {
	if body.Test != nil {
		return api.ErrValidation("a test run names its tools in test.allow_tools")
	}
	for _, name := range body.AllowTools {
		if _, ok := spec.CapabilityPolicy.CodeTool(name); !ok {
			return api.ErrValidation(fmt.Sprintf("allow_tools: the agent's code has no tool %q", name))
		}
	}
	spec.CapabilityPolicy = agenttests.DevPolicy(spec.CapabilityPolicy, body.AllowTools)
	return nil
}

// devDeclared reads the agent's settings: from the manifest, or for an agent
// in code from what its build on the caller's machine wrote. The release
// reads them again in its own build.
func (h *Handler) devDeclared(a gregalemanifest.AgentConfig, body api.CreateAgentDevRunRequest, plan api.Plan) (agentstore.DeployedAgent, *api.Problem) {
	invalid := func(err error) (agentstore.DeployedAgent, *api.Problem) {
		return agentstore.DeployedAgent{}, api.ErrValidation(err.Error())
	}
	if a.Code != "" {
		if !agentimage.ValidDigest(body.BuildDigest) || len(body.Definition) == 0 {
			return invalid(errors.New("an agent in code needs build_digest and definition; update the gregale CLI"))
		}
		declared, prob := h.definedAgent(a.Name, a.Code, body.BuildDigest, body.Definition, plan)
		declared.Spec.Tests = nil
		return declared, prob
	}
	// Test cases run by name (gregale agent test), never with a dev run.
	a.Tests = nil
	one := gregalemanifest.Manifest{Agents: []gregalemanifest.AgentConfig{a}}
	if err := one.ResolveAgents(func(string, int) ([]byte, error) { return []byte(body.Prompt), nil }); err != nil {
		return invalid(err)
	}
	if err := one.ResolveAgentBuilds(map[string]string{one.Agents[0].BuildDir(): body.BuildDigest}); err != nil {
		return invalid(err)
	}
	declared, prob := h.deployedAgent(&one.Agents[0], plan)
	if prob != nil {
		prob.Detail = fmt.Sprintf("agents.%s: %s", a.Name, prob.Detail)
	}
	return declared, prob
}

func devAdmission(body api.CreateAgentDevRunRequest) (agentstore.Admission, *api.Problem) {
	a, prob := runRequest(api.CreateAgentRunRequest{Inputs: body.Inputs, Checkout: body.Checkout, GitHub: body.GitHub})
	if prob != nil {
		return a, prob
	}
	a.Trigger = api.AgentRunTriggerDev
	if body.SourceSHA256 == "" {
		return a, nil
	}
	if body.Checkout != nil {
		return a, api.ErrValidation("a dev run takes working files or a checkout, not both")
	}
	if !validDigest(body.SourceSHA256) {
		return a, api.ErrValidation("source_sha256 must be a lowercase SHA-256")
	}
	a.Source = &agentstore.RunSource{SHA256: body.SourceSHA256}
	return a, nil
}

// devTarget is the app whose buckets the manifest names.
func (h *Handler) devTarget(ctx context.Context, acct state.Account, slug string) (agentstore.DeployTarget, *api.Problem) {
	target := agentstore.DeployTarget{AccountID: acct.ID, Scope: api.DefaultEnvScope}
	if slug == "" {
		return target, nil
	}
	if h.AppBySlug == nil {
		return target, api.ErrCapacity("could not read the app")
	}
	app, err := h.AppBySlug(ctx, slug)
	if errors.Is(err, state.ErrNotFound) || err == nil && app.AccountID != acct.ID {
		return target, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "App not found", "the account has no such app")
	}
	if err != nil {
		return target, api.ErrCapacity("could not read the app")
	}
	target.AppID = app.ID
	if h.InProductionRelease != nil {
		released, err := h.InProductionRelease(ctx, app)
		if err != nil {
			return target, api.ErrCapacity("could not read the app's production release")
		}
		if released {
			target.Scope = "production"
		}
	}
	return target, nil
}

// UploadDevSource handles PUT /v1/agents/{agent}/dev-sources/{sha256}. The
// archive is stored as the input drive a checkout uses, without reading its
// contents: only the run's VM unpacks it.
func (h *Handler) UploadDevSource(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.Store.(DevRunStore)
	if !ok || h.Files == nil {
		api.WriteProblem(w, api.ErrCapacity("storage for working files is unavailable on this control-plane host"))
		return
	}
	source, prob := devSource(r, acct.Plan)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.SandboxSourceUploadTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline.Add(5 * time.Second))
	ready, err := h.reserveDevSource(ctx, store, acct, source)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent.dev_source", err))
		return
	}
	status := http.StatusOK
	if !ready {
		status = http.StatusCreated
		if prob := h.storeDevSource(ctx, acct.ID, source, http.MaxBytesReader(w, r.Body, source.Bytes)); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		if err := store.CompleteDevSource(ctx, acct.ID, source.SHA256); err != nil {
			api.WriteProblem(w, h.problem(acct, "agent.dev_source", err))
			return
		}
	}
	httpkit.WriteJSON(w, status, api.AgentDevSource{SHA256: source.SHA256, Bytes: source.Bytes})
}

// reserveDevSource makes room when the account's archives are at their limit
// by removing the ones no unfinished run needs.
func (h *Handler) reserveDevSource(ctx context.Context, store DevRunStore, acct state.Account, source agentstore.RunSource) (bool, error) {
	quota := api.AgentDevSourceBytesPerAccount[acct.Plan.PlanIndex()]
	ready, err := store.ReserveDevSource(ctx, acct.ID, source, quota)
	var limit *agentstore.LimitError
	if !errors.As(err, &limit) {
		return ready, err
	}
	if _, err := store.SweepDevSources(ctx, acct.ID, time.Now(), api.AgentDevSourceSweepBatch, devSourceRemover(h.Files)); err != nil {
		return false, err
	}
	return store.ReserveDevSource(ctx, acct.ID, source, quota)
}

func devSource(r *http.Request, plan api.Plan) (agentstore.RunSource, *api.Problem) {
	source := agentstore.RunSource{SHA256: r.PathValue("sha256"), Bytes: r.ContentLength}
	limit := api.AgentCheckoutArchiveMaxBytes[plan.PlanIndex()]
	switch {
	case limit == 0:
		return source, api.ErrAgentLimit(plan, "AgentCheckoutArchiveMaxBytes", 0, 1)
	case !validDigest(source.SHA256):
		return source, api.ErrValidation("name the archive by its lowercase SHA-256")
	case source.Bytes <= 0:
		return source, api.ErrValidation("the working files require a positive Content-Length")
	case source.Bytes > limit:
		return source, api.ErrRequestBodyTooLarge(limit, source.Bytes)
	}
	return source, nil
}

// storeDevSource checks the archive against its declared size and digest in
// a temporary file before anything reaches the store.
func (h *Handler) storeDevSource(ctx context.Context, accountID string, source agentstore.RunSource, body io.Reader) *api.Problem {
	file, err := os.CreateTemp("", "gregale-agent-dev-*")
	if err != nil {
		return api.ErrCapacity("could not stage the working files")
	}
	defer func() { _ = file.Close(); _ = os.Remove(file.Name()) }()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), body)
	var local *os.PathError
	if errors.As(err, &local) {
		return api.ErrCapacity("could not stage the working files")
	}
	var sum [sha256.Size]byte
	copy(sum[:], hash.Sum(nil))
	if err != nil || n != source.Bytes || hex.EncodeToString(sum[:]) != source.SHA256 {
		return api.ErrValidation("the working files do not match their declared size and SHA-256")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return api.ErrCapacity("could not read the staged working files")
	}
	if err := h.putInputImage(ctx, accountID, source, file, sum); err != nil {
		h.Log.Warn("agents: store working files", "account_id", accountID, "err", err)
		return api.ErrCapacity("could not store the working files")
	}
	return nil
}

func (h *Handler) putInputImage(ctx context.Context, accountID string, source agentstore.RunSource, archive io.Reader, sum [sha256.Size]byte) error {
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(agentrunproto.WriteInputImage(pw, archive, source.Bytes, sum)) }()
	err := h.Files.Put(ctx, agentrunproto.InputImageKey(accountID, source.SHA256), pr)
	_ = pr.Close()
	return err
}

// StoreInputArchive stores an archive the caller made as a run's input drive.
func (h *Handler) StoreInputArchive(ctx context.Context, accountID string, source agentstore.RunSource, archive io.Reader) error {
	if h.Files == nil {
		return errors.New("agents: this host stores no run files")
	}
	var sum [sha256.Size]byte
	if n, err := hex.Decode(sum[:], []byte(source.SHA256)); err != nil || n != len(sum) {
		return fmt.Errorf("agents: %q is not an archive digest", source.SHA256)
	}
	return h.putInputImage(ctx, accountID, source, archive, sum)
}

// RemoveInputArchive deletes what StoreInputArchive stored.
func (h *Handler) RemoveInputArchive(ctx context.Context, accountID, digest string) error {
	if h.Files == nil {
		return errors.New("agents: this host stores no run files")
	}
	return devSourceRemover(h.Files)(ctx, accountID, digest)
}

func validDigest(digest string) bool {
	raw, err := hex.DecodeString(digest)
	return err == nil && len(raw) == sha256.Size && bytes.Equal([]byte(hex.EncodeToString(raw)), []byte(digest))
}

func devSourceRemover(files storage.StorageBackend) agentstore.DevSourceRemover {
	return func(ctx context.Context, accountID, digest string) error {
		mark, err := files.Get(ctx, agentrunproto.CommitMarkKey(accountID, digest))
		if err == nil {
			return mark.Close() // also a commit's archive, which runs on it need
		}
		if !storage.IsNotFound(err) {
			return fmt.Errorf("read whether a commit shares the archive: %w", err)
		}
		if err := files.Delete(ctx, agentrunproto.InputImageKey(accountID, digest)); err != nil && !storage.IsNotFound(err) {
			return err
		}
		return nil
	}
}

// RunDevSourceSweeper removes working files past their retention until ctx
// ends. Replicas share the work: each skips rows another holds.
func (h *Handler) RunDevSourceSweeper(ctx context.Context) {
	ticker := time.NewTicker(api.AgentDevSourceSweepInterval)
	defer ticker.Stop()
	for {
		h.sweepDevSources(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) sweepDevSources(ctx context.Context, now time.Time) {
	store, ok := h.Store.(DevRunStore)
	if !ok || h.Files == nil {
		return
	}
	for ctx.Err() == nil {
		n, err := store.SweepDevSources(ctx, "", now.Add(-api.AgentDevSourceRetention), api.AgentDevSourceSweepBatch, devSourceRemover(h.Files))
		if err != nil {
			h.Log.Warn("agents: remove old working files", slog.Any("err", err))
			return
		}
		if n < api.AgentDevSourceSweepBatch {
			return
		}
	}
}
