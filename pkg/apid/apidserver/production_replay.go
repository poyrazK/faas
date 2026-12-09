package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/productionregression"
	"github.com/onebox-faas/faas/pkg/state"
)

const productionReplayLease = 10 * time.Minute
const productionReplayArtifactUnavailable = "production_replay_artifact_unavailable"

type productionReplayStore interface {
	state.APISandboxRunStore
	state.APISandboxOperationStore
	state.DeploymentPromotionReceiptStore
	state.DeploymentPromotionReceiptLookupStore
}

func (s *server) productionReplayAccess(w http.ResponseWriter, r *http.Request, acct state.Account, idParam string) (state.App, productionReplayStore, bool) {
	w.Header().Set("Cache-Control", "no-store")
	parent, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return parent, nil, false
	}
	if apiSandboxPathID(r, idParam) == "" || !api.ValidDeploymentAttemptID(r.PathValue("attempt_id")) {
		api.WriteProblem(w, api.ErrValidation("select a production promotion attempt and operation UUID"))
		return parent, nil, false
	}
	store, ok := s.store.(productionReplayStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("production replay history is unavailable"))
	}
	return parent, store, ok
}

func (s *server) startProductionReplay(w http.ResponseWriter, r *http.Request, acct state.Account) {
	parent, store, ok := s.productionReplayAccess(w, r, acct, "run")
	if !ok {
		return
	}
	ctx, attempt, id := r.Context(), r.PathValue("attempt_id"), r.PathValue("run")
	var input api.ProductionReplayRequest
	if decodeJSONSized(r, &input, api.APISandboxSeedMaxBytes+1024) != nil ||
		!api.ValidDeploymentResponseCheckID(input.DeploymentID) || len(input.Fixture) == 0 {
		api.WriteProblem(w, api.ErrValidation("select the exact deployment and supply a JSON fixture object"))
		return
	}
	seed, fixtureHash, problem := productionReplayFixture(input.Fixture)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}

	if app, err := s.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(id)); err == nil {
		s.writeProductionReplay(w, r, parent, store, app, input.DeploymentID, fixtureHash, http.StatusOK)
		return
	} else if !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not read the existing production replay"))
		return
	}
	regression, problem := s.productionReplayDiagnosis(ctx, store, parent, attempt)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if target := regression.ReplayTarget(); target == "" || !proofForDeploymentMatches(target, input.DeploymentID) {
		api.WriteProblem(w, productionReplayConflict("production_replay_gap_changed", "Run diagnosis again to select a missing check on a retained promotion."))
		return
	}
	source, err := s.store.DeploymentByID(ctx, regression.ReplayTarget())
	if errors.Is(err, state.ErrNotFound) || err == nil && source.AppID != parent.ID {
		api.WriteProblem(w, productionReplayConflict(productionReplayArtifactUnavailable, "The selected release's retained artifact is unavailable."))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the retained release"))
		return
	}
	if problem := s.verifyProductionReplayArtifact(ctx, source); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	scenario := productionReplayScenario(id, regression.CheckPath, seed)
	app, problem := s.buildProductionReplayApp(acct, parent, source, id, scenario, state.APISandboxReplayBinding{
		AttemptID: attempt, ArtifactPin: state.APISandboxArtifactPin(source), FixtureSHA256: fixtureHash,
	})
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	created, err := s.store.CreateAppIfUnderQuota(ctx, app, api.MustLimitsFor(acct.Plan))
	if errors.Is(err, state.ErrConflict) {
		if existing, readErr := s.store.AppBySlugIncludingDeleted(ctx, app.Slug); readErr == nil {
			s.writeProductionReplay(w, r, parent, store, existing, input.DeploymentID, fixtureHash, http.StatusOK)
			return
		}
	}
	if writeAPISandboxQuota(w, acct, err) {
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not reserve an isolated production replay"))
		return
	}
	s.emitAppCreated(ctx, created)
	s.audit.Emit(ctx, "production_check.replay_started", &acct.ID, map[string]any{"source_deployment_id": source.ID, "run_id": id})
	s.writeProductionReplay(w, r, parent, store, created, input.DeploymentID, fixtureHash, http.StatusAccepted)
}

func productionReplayFixture(raw json.RawMessage) (seed []byte, digest string, problem *api.Problem) {
	var fixture map[string]json.RawMessage
	invalid := api.ErrValidation("fixture must be a JSON object of up to 8192 bytes")
	if len(raw) > api.APISandboxSeedMaxBytes || json.Unmarshal(raw, &fixture) != nil || fixture == nil {
		return nil, "", invalid
	}
	seed, err := json.Marshal(fixture)
	if err != nil || len(seed) > api.APISandboxSeedMaxBytes {
		return nil, "", invalid
	}
	hash := sha256.Sum256(seed)
	return seed, hex.EncodeToString(hash[:]), nil
}

func (s *server) verifyProductionReplayArtifact(ctx context.Context, source state.Deployment) *api.Problem {
	if !state.APISandboxReplayShape(source) {
		return productionReplayConflict("production_replay_unsupported", "Replay requires a retained HTTP release with no release command or dependent workloads.")
	}
	if !state.APISandboxSingleProcessArtifact(source) {
		return productionReplayConflict(productionReplayArtifactUnavailable, "The retained release lacks an available single-process artifact.")
	}
	problem := s.verifyRollbackTargetArtifact(ctx, source)
	if problem != nil && problem.Status == http.StatusConflict {
		return productionReplayConflict(productionReplayArtifactUnavailable, "The selected release's attested artifact is unavailable.")
	}
	return problem
}

func (s *server) productionReplayDiagnosis(ctx context.Context, store productionReplayStore, parent state.App, attempt string) (productionregression.Result, *api.Problem) {
	var none productionregression.Result
	if !s.apiSandboxWorkerEnabled() || s.gatewayControlURL(ctx) == "" {
		return none, api.ErrCapacity("isolated production replay is unavailable")
	}
	if !apiSandboxHTTPSourceApp(parent) || !supportsReleaseAutomation(parent) ||
		parent.Manifest.ExecutionMode != "" && parent.Manifest.ExecutionMode != api.ExecutionModeRequest {
		return none, productionReplayConflict("production_replay_unsupported", "Replay requires a public single-workload HTTP request app.")
	}
	receipt, err := store.DeploymentPromotionReceipt(ctx, parent.ID, attempt)
	if errors.Is(err, state.ErrNotFound) {
		return none, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Promotion unavailable", "no such production promotion")
	}
	if err != nil {
		return none, api.ErrCapacity("could not read the production promotion")
	}
	proof, err := receipt.PromotionFailure(parent.ID, attempt)
	if err != nil {
		var problem *api.APIError
		if errors.As(err, &problem) {
			return none, &problem.Problem
		}
		return none, api.ErrCapacity("could not read the production check")
	}
	regression := productionregression.FindRetained(ctx, receipt, proof, func(ctx context.Context, deployment string) (*api.ReleasePromotionEvidence, error) {
		r, err := store.LatestDefaultDeploymentPromotion(ctx, parent.ID, deployment)
		if errors.Is(err, state.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &api.ReleasePromotionEvidence{AttemptID: r.AttemptID, AcceptedAt: r.AcceptedAt,
			PredecessorDeploymentID: r.ExpectedServingDeploymentID, Verification: r.ServingVerification}, nil
	})
	return regression, nil
}

func productionReplayScenario(revision, path string, seed []byte) *api.APISandboxScenario {
	return &api.APISandboxScenario{Revision: revision, APISandboxScenarioInput: api.APISandboxScenarioInput{
		Seed: seed, APISandboxScenarioGuide: api.APISandboxScenarioGuide{Name: "Production check replay",
			Requests: []api.APISandboxExampleRequest{{Title: "Replay GET", Method: http.MethodGet, Path: path, ExpectedStatus: http.StatusOK}}},
	}}
}

func (s *server) buildProductionReplayApp(acct state.Account, parent state.App, source state.Deployment, id string,
	scenario *api.APISandboxScenario, binding state.APISandboxReplayBinding) (state.App, *api.Problem) {
	app, problem := s.buildAPISandboxApp(acct, parent, source.ID, apiSandboxSlug(id))
	if problem != nil {
		return app, problem
	}
	expires := time.Now().UTC().Add(productionReplayLease)
	app.PreviewExpiresAt = &expires
	app.StartCommand = ""
	app.Manifest.Entrypoint = nil
	app.Manifest.BeforeCheckpoint, app.Manifest.AfterRestore = nil, nil
	app.Manifest.APISandboxRun = true
	app.Manifest.APISandboxReplay = &binding
	app.APISandboxRunID, app.APISandboxScenario = id, scenario
	return app, nil
}

func proofForDeploymentMatches(expected, observed string) bool {
	return (api.PromotionServingVerification{ExpectedDeploymentID: expected}).MatchesExpectedDeployment(observed)
}

func (s *server) getProductionReplay(w http.ResponseWriter, r *http.Request, acct state.Account) {
	parent, store, ok := s.productionReplayAccess(w, r, acct, "run")
	if !ok {
		return
	}
	app, err := s.store.AppBySlugIncludingDeleted(r.Context(), apiSandboxSlug(r.PathValue("run")))
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such production replay")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the production replay"))
		return
	}
	s.writeProductionReplay(w, r, parent, store, app, "", "", http.StatusOK)
}

func (s *server) writeProductionReplay(w http.ResponseWriter, r *http.Request, parent state.App, store productionReplayStore, app state.App, target, fixtureHash string, status int) {
	replay := app.Manifest.APISandboxReplay
	source := app.Manifest.APISandboxSourceDeploymentID
	if !productionReplayMatches(app, parent, r.PathValue("attempt_id")) || replay.ComparisonID != "" {
		s.notFound(w, "no such production replay")
		return
	}
	if target != "" && (!proofForDeploymentMatches(source, target) || replay.FixtureSHA256 != fixtureHash) {
		api.WriteProblem(w, productionReplayConflict("production_replay_id_conflict", "Retry with the original deployment and fixture or choose a new replay ID."))
		return
	}
	id := r.PathValue("run")
	out, _, problem := productionReplayReceipt(r.Context(), store, parent, app, id, id)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, status, out)
}

func productionReplayMatches(app, parent state.App, attempt string) bool {
	replay := app.Manifest.APISandboxReplay
	return replay != nil && app.Manifest.APISandboxRun && app.AccountID == parent.AccountID && app.OrgID == parent.OrgID &&
		app.PreviewOfSlug == state.APISandboxPreviewParent(parent.Slug) && replay.AttemptID == attempt
}

func productionReplayReceipt(ctx context.Context, store productionReplayStore, parent, app state.App, id, revision string) (api.ProductionReplay, json.RawMessage, *api.Problem) {
	replay := app.Manifest.APISandboxReplay
	source := app.Manifest.APISandboxSourceDeploymentID
	run, err := store.GetAPISandboxRun(ctx, id)
	if errors.Is(err, state.ErrNotFound) || (err == nil && (run.AppID != app.ID || run.SourceDeploymentID != source)) {
		return api.ProductionReplay{}, nil, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Replay unavailable", "no such production replay")
	}
	if err != nil {
		return api.ProductionReplay{}, nil, api.ErrCapacity("could not read the replay outcome")
	}
	op, err := store.GetAPISandboxOperation(ctx, app.ID)
	if err != nil || op.Scenario == nil || op.Scenario.Revision != revision || run.ScenarioRevision != revision || len(op.Scenario.Requests) != 1 {
		return api.ProductionReplay{}, nil, api.ErrCapacity("could not verify the isolated replay")
	}
	step := op.Scenario.Requests[0]
	out := api.ProductionReplay{ID: id, Kind: "replay", App: parent.Slug, PromotionAttemptID: replay.AttemptID,
		DeploymentID: source, ArtifactPin: replay.ArtifactPin, Method: http.MethodGet, Path: step.Path, Status: "pending"}
	switch {
	case run.Status == api.APISandboxRunPassed && len(run.Steps) == 1 && run.SandboxDeploymentID == op.DeploymentID &&
		run.SandboxDeploymentID != "" && run.SandboxDeploymentID != source && run.Steps[0].Kind == "production_replay" &&
		run.Steps[0].Method == http.MethodGet && run.Steps[0].Path == step.Path && run.Steps[0].ObservedAt != nil &&
		run.Steps[0].HTTPStatus >= 200 && run.Steps[0].HTTPStatus <= 599:
		out.Status, out.IsolatedDeploymentID = "replayed", run.SandboxDeploymentID
		out.HTTPStatus, out.CheckedAt = run.Steps[0].HTTPStatus, run.Steps[0].ObservedAt
	case run.Terminal():
		out.Status, out.Blocker = "unavailable", run.FailureCode
		if out.Blocker == "" {
			out.Blocker = "production_replay_evidence_unavailable"
		}
	case op.Failure != nil && op.Phase == state.APISandboxFailed:
		out.Status, out.Blocker = "unavailable", op.Failure.Code
	}
	return out, op.Scenario.Seed, nil
}

func productionReplayConflict(code, detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, code, "Production replay unavailable", detail)
}

func (s *server) runProductionReplayCheck(ctx context.Context, store state.APISandboxRunStore, run *state.APISandboxRun, app state.App, scenario *api.APISandboxScenario) error {
	if len(scenario.Requests) != 1 || scenario.Requests[0].Method != http.MethodGet ||
		!api.ValidDeploymentResponseCheckPath(scenario.Requests[0].Path) || run.SandboxDeploymentID == run.SourceDeploymentID {
		run.Status, run.FailureCode = api.APISandboxRunFailed, "production_replay_target_changed"
		return nil
	}
	path := scenario.Requests[0].Path
	request := api.DeploymentResponseCheckRequest{AppID: app.ID, Scope: api.DefaultEnvScope, Path: path, Method: http.MethodGet}
	probe := responsecheck.Service{Store: s.store, GatewayURL: s.gatewayControlURL(ctx)}
	result, problem := probe.Probe(ctx, app.Slug, run.SandboxDeploymentID, request)
	if problem == nil {
		now := time.Now().UTC()
		step := api.APISandboxRunStep{Index: 1, Title: "Replay GET", Kind: "production_replay", Method: http.MethodGet,
			Path: path, HTTPStatus: result.HTTPStatus, ObservedAt: &now}
		if err := store.AppendAPISandboxRunStep(ctx, *run, step, now); err != nil {
			return err
		}
		run.Status = api.APISandboxRunPassed
	} else {
		run.Status, run.FailureCode = api.APISandboxRunFailed, problem.Code
	}
	return nil
}
