package sandboxes

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// CheckPipeline previews exactly the planner used by the first handoff. It
// does not create a workflow run, retain pins, enqueue work or start a VM.
func (h *Handler) CheckPipeline(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.jobStoreAvailable(w) || !h.configured(w) {
		return
	}
	store, ok := h.Jobs.(sandboxWorkflowStore)
	if !ok || !h.JobPipelines || !h.JobSteps || h.JobApp == nil {
		api.WriteProblem(w, api.ErrSandboxUnsupported("pipeline", "sandbox pipelines are unavailable on this control plane"))
		return
	}
	var body api.SandboxPipelineCheckRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	id, err := uuid.Parse(body.AppID)
	if err != nil || id == uuid.Nil || id.String() != body.AppID {
		api.WriteProblem(w, api.ErrValidation("app_id must be a canonical application UUID"))
		return
	}
	if !h.pipelineAppAvailable(w, r, acct, body.AppID) {
		return
	}
	// A check may name stages with secrets if its credential can read them. Only
	// a trigger can start them.
	refuseSecrets := ""
	if !h.JobTriggerSecrets {
		refuseSecrets = agentstore.SandboxJobPullRequestDefinitionSecrets
	}
	plan, err := h.planPipeline(r, acct, store, body.AppID, body.Workflow, nil, refuseSecrets) //nolint:contextcheck // The planner reads ctx from r, which carries the caller's context.
	if err != nil {
		if errors.Is(err, agentstore.ErrSandboxPipelineBudget) {
			api.WriteProblem(w, api.ErrValidation(err.Error()))
			return
		}
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	capacity, err := store.SandboxPipelineCapacity(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	plan.Check.Capacity = &capacity
	daily, err := store.SandboxPipelineDailyUsage(r.Context(), acct.ID, body.AppID, body.Workflow.Name, plan.Check.UsagePolicy)
	if err != nil {
		api.WriteProblem(w, h.sandboxJobProblem(acct, err))
		return
	}
	plan.Check.DailyUsage = &daily
	if plan.Check.MaxComputeMBSeconds > 0 {
		plan.Check.UsageViolations = daily.Violations(true, plan.Check.MaxComputeMBSeconds*1000)
	}
	httpkit.WriteJSON(w, http.StatusOK, plan.Check)
}

type pipelinePlanner struct {
	h           *Handler
	store       sandboxWorkflowStore
	req         *http.Request
	acct        state.Account
	app         string
	definitions map[api.WorkflowSandboxStep]api.SandboxJobDefinition
	checkouts   map[api.SandboxCheckoutRequest]api.SandboxCheckoutRequest
	heads       map[api.SandboxCheckoutRequest]string
	templates   map[string]agentstore.SandboxPipelinePin
	// source is the commit GitHub started the run for, or nil. sourceUsed
	// reports whether a stage tests it, and base caches its merge base.
	source     *agentstore.SandboxPipelineSource
	sourceUsed bool
	base       *string
	// refuseSecrets says why no stage may have secrets, or is empty.
	refuseSecrets string
}

func (h *Handler) planPipeline(r *http.Request, acct state.Account, store sandboxWorkflowStore, app string, spec api.WorkflowSpec, source *agentstore.SandboxPipelineSource, refuseSecrets string) (*agentstore.SandboxPipelinePlan, error) {
	if !acct.MayDeploy() || !h.JobSteps || !h.JobPipelines {
		return nil, api.ErrValidation("sandbox pipelines are unavailable for this account")
	}
	if len(spec.Steps) == 0 || spec.Steps[0].Sandbox == nil {
		return nil, api.ErrValidation("a pipeline requires sandbox stages")
	}
	if _, err := api.ValidateWorkflowDAG(spec, acct.Plan); err != nil {
		return nil, api.ErrValidation(err.Error())
	}
	p := pipelinePlanner{source: source, refuseSecrets: refuseSecrets, h: h, store: store, req: r, acct: acct, app: app, definitions: make(map[api.WorkflowSandboxStep]api.SandboxJobDefinition), checkouts: make(map[api.SandboxCheckoutRequest]api.SandboxCheckoutRequest), heads: make(map[api.SandboxCheckoutRequest]string), templates: make(map[string]agentstore.SandboxPipelinePin)}
	plan := &agentstore.SandboxPipelinePlan{Source: source, Pins: map[string]agentstore.SandboxPipelinePin{}}
	plan.Check.StorageQuotaBytes = api.SandboxSnapshotBytesPerAccount[acct.Plan.PlanIndex()]
	plan.Check.Budget = spec.Budget
	plan.Check.Supersession = spec.Supersession
	var previous *api.CreateSandboxJobRequest
	hasFilters := false
	for _, step := range spec.Steps {
		checked, pin, def, err := p.planStage(step, previous)
		if err != nil {
			if problem := api.AsProblem(err); problem != nil {
				detail := *problem
				detail.Detail = fmt.Sprintf("stage %q: %s", step.Name, detail.Detail)
				return nil, &detail
			}
			return nil, err
		}
		checked.InfrastructureRetries = step.Sandbox.InfrastructureRetries
		plan.Check.Stages = append(plan.Check.Stages, checked)
		plan.Pins[step.Name] = pin
		previous = &def.Spec
		hasFilters = hasFilters || step.Changes != nil
	}
	if source != nil && !p.sourceUsed {
		return nil, api.ErrValidation("no stage checks out a branch of the trigger's repository")
	}
	// Supersession orders runs of app events. A trigger's runs are replaced
	// by their own record.
	if spec.Supersession != nil && source == nil {
		first := plan.Check.Stages[0]
		branch := strings.TrimPrefix(first.Ref, "refs/heads/")
		if first.Repository == "" || branch == "" || canonicalSandboxSHA(first.Ref) || strings.HasPrefix(branch, "refs/") {
			return nil, api.ErrValidation("supersession requires a branch on the first stage")
		}
		for _, other := range plan.Check.Stages[1:] {
			if other.Repository != "" && (!strings.EqualFold(first.Repository, other.Repository) ||
				plan.Pins[first.Name].InstallationID != plan.Pins[other.Name].InstallationID ||
				strings.TrimPrefix(other.Ref, "refs/heads/") != branch) {
				return nil, api.ErrValidation("supersession requires a single repository and branch")
			}
		}
	}
	if err := p.decideChanges(spec, plan, hasFilters); err != nil {
		return nil, err
	}
	for i, s := range plan.Check.Stages {
		if s.Decision.Skip {
			continue
		}
		plan.Check.PeakRAMMB = max(plan.Check.PeakRAMMB, s.RAMMB)
		plan.Check.MaxComputeMBSeconds += int64(s.RAMMB) * int64(s.TimeoutSeconds)
		plan.Check.MaxCommandSeconds += s.TimeoutSeconds
		plan.Check.MaxWaitSeconds += int(api.WorkflowSandboxTimeout(spec.Steps[i]) / time.Second)
		plan.Check.MaxArtifactBytes += s.MaxArtifactBytes
		plan.Check.MaxStorageBytes += s.MaxStorageBytes - s.MaxArtifactBytes
	}
	check := &plan.Check
	if b := spec.Budget; b != nil {
		switch {
		case b.MaxRAMMB > 0 && check.PeakRAMMB > b.MaxRAMMB:
			return nil, fmt.Errorf("%w: peak RAM %d MB exceeds max_ram_mb %d", agentstore.ErrSandboxPipelineBudget, check.PeakRAMMB, b.MaxRAMMB)
		case b.MaxDurationSeconds > 0 && int64(check.MaxCommandSeconds) > b.MaxDurationSeconds:
			return nil, fmt.Errorf("%w: command time %d seconds exceeds max_duration_seconds %d", agentstore.ErrSandboxPipelineBudget, check.MaxCommandSeconds, b.MaxDurationSeconds)
		case b.MaxComputeMBSeconds > 0 && check.MaxComputeMBSeconds > b.MaxComputeMBSeconds:
			return nil, fmt.Errorf("%w: compute %d MB-seconds exceeds max_compute_mb_seconds %d", agentstore.ErrSandboxPipelineBudget, check.MaxComputeMBSeconds, b.MaxComputeMBSeconds)
		}
		// Output size is unknown before execution. Bound the sum of all
		// report uploads at reservation time instead of assuming each
		// directory must use the whole account archive limit.
		if b.MaxArtifactMB > 0 {
			check.MaxArtifactBytes = min(check.MaxArtifactBytes, b.MaxArtifactMB<<20)
		}
	}
	check.MaxStorageBytes += check.MaxArtifactBytes
	check.UsagePolicy = spec.UsagePolicy
	check.RegressionGate = spec.RegressionGate
	return plan, nil
}

func (p *pipelinePlanner) planStage(step api.WorkflowStepSpec, prior *api.CreateSandboxJobRequest) (out api.SandboxPipelineStage, pin agentstore.SandboxPipelinePin, def api.SandboxJobDefinition, err error) {
	ctx := p.req.Context()
	target := *step.Sandbox
	def, ok := p.definitions[target]
	if !ok {
		def, err = p.store.SandboxJobDefinition(ctx, p.acct.ID, target.Definition, target.Revision)
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			return
		}
		if err != nil || def.Spec.Workflow == nil || def.Spec.Workflow.AppID != p.app || def.Spec.ValidateDefinition() != nil {
			err = api.ErrValidation("saved definition or app binding unavailable")
			return
		}
		p.definitions[target] = def
	}
	if p.source != nil {
		if prob := def.Spec.ValidateTrigger(true); prob != nil {
			err = prob
			return
		}
	}
	if prob := p.stageSecrets(def.Spec, prior); prob != nil {
		err = prob
		return
	}
	b := def.Spec.Workflow
	if b.Artifact != "" && (prior == nil || (prior.Artifact != b.Artifact && !slices.Contains(prior.Artifacts, b.Artifact))) {
		err = api.ErrValidation("the preceding stage must export the requested artifact directory")
		return
	}
	if b.PreviousOutputs && (prior == nil || prior.OutputFile == "") {
		err = api.ErrValidation("the preceding stage must declare output_file")
		return
	}
	if step.Changes != nil && b.Repository == "" {
		err = api.ErrValidation("changes requires a repository-backed definition")
		return
	}
	out = api.SandboxPipelineStage{Name: step.Name, Definition: def.SandboxJobDefinitionRef, SnapshotID: b.SnapshotID, Artifact: b.Artifact, PreviousOutputs: b.PreviousOutputs, Decision: api.SandboxPipelineDecision{Reason: "unconditional"}}
	input := agentstore.SandboxJobInput{CreateSandboxJobRequest: def.Spec, Definition: &def.SandboxJobDefinitionRef}
	input.Workflow = nil
	input.SnapshotID = b.SnapshotID
	if b.Repository != "" {
		checkout, sha, resolveErr := p.resolve(b.Source().SandboxCheckoutRequest)
		if resolveErr != nil {
			err = resolveErr
			return
		}
		if len(def.Spec.Secrets) > 0 && p.source != nil && (sha != p.source.HeadSHA || !p.fromSource(checkout.Repository, checkout.InstallationID)) {
			err = api.ErrValidation("a stage with secrets must check out the trigger's repository at the branch it runs for")
			return
		}
		out.Repository, out.Ref, out.CommitSHA = checkout.Repository, checkout.Ref, sha
		pin.InstallationID = checkout.InstallationID
		input.SandboxCheckoutRequest = checkout
		input.Ref = sha
	}
	if existing, found := p.templates[input.Template]; found {
		input.TemplateID, input.TemplateBuild = existing.TemplateID, existing.TemplateBuild
	}
	admission, seconds, prepareErr := p.h.prepareJobPlan(p.req, p.acct, &input, 0, true, b.Artifact != "")
	if prepareErr != nil {
		err = p.h.sandboxJobProblem(p.acct, prepareErr)
		return
	}
	pin.Snapshot = input.SourceSnapshot
	if input.TemplateBuild != nil {
		pin.TemplateID, pin.TemplateBuild = input.TemplateID, input.TemplateBuild
		out.TemplateBuildID = input.TemplateBuild.BuildID
		p.templates[input.Template] = pin
	}
	out.RAMMB, out.TimeoutSeconds = admission.RAMMB, seconds
	out.ReuseTTLSeconds, err = step.Reuse.Seconds()
	if err != nil {
		err = api.ErrValidation(err.Error())
		return
	}
	if out.ReuseTTLSeconds > 0 && (input.TemplateBuild == nil || admission.NetworkMode != api.SandboxNetworkNone ||
		len(input.Cache) != 0 || len(input.Secrets) != 0 || admission.EgressProxyID != "") {
		err = api.ErrValidation("reuse requires a pinned template build, network mode none, no secrets and no dependency caches")
		return
	}
	archives := len(input.Artifacts)
	if input.Artifact != "" || input.OnFailure != "" {
		archives = max(archives, 1)
	}
	out.MaxArtifactBytes = int64(archives) * int64(api.SandboxWorkspaceArchiveMaxMB[p.acct.Plan.PlanIndex()]) << 20
	out.MaxStorageBytes = out.MaxArtifactBytes
	for _, cache := range input.Cache {
		out.MaxStorageBytes += int64(len(cache.Paths)) * api.SandboxJobCacheArchiveMaxBytes
	}
	return
}

func pipelineRepo(account string, source api.SandboxCheckoutRequest) ci.GitHubBinding {
	b := ci.GitHubBinding{AccountID: account, Repository: source.Repository}
	b.InstallationID = source.InstallationID
	return b
}

// Resolve each canonical branch at most once so two definitions pointing
// at the same moving branch always build the same commit.
func (p *pipelinePlanner) resolve(source api.SandboxCheckoutRequest) (api.SandboxCheckoutRequest, string, error) {
	ctx := p.req.Context()
	if p.h.CheckJobCheckout == nil {
		return source, "", api.ErrCapacity("repository checks are unavailable")
	}
	checkout, ok := p.checkouts[source]
	if !ok {
		var prob *api.Problem
		checkout, prob = p.h.CheckJobCheckout(ctx, p.acct, source)
		if prob != nil {
			return source, "", prob
		}
		p.checkouts[source] = checkout
	}
	if checkout.InstallationID <= 0 || checkout.Repository == "" || checkout.Ref == "" {
		return source, "", api.ErrValidation("repository checkout unavailable")
	}
	if pinned, ok := p.pinSource(checkout); ok {
		return pinned, p.source.HeadSHA, nil
	}
	if canonicalSandboxSHA(checkout.Ref) {
		if checkout.Ref == strings.Repeat("0", 40) {
			return source, "", api.ErrValidation("invalid commit SHA")
		}
		return checkout, checkout.Ref, nil
	}
	key := checkout
	key.Ref = strings.TrimPrefix(key.Ref, "refs/heads/")
	key.Repository = strings.ToLower(key.Repository)
	if sha := p.heads[key]; sha != "" {
		return checkout, sha, nil
	}
	if p.h.PipelineHead == nil || strings.HasPrefix(key.Ref, "refs/") {
		return source, "", api.ErrValidation("use a branch name or a full commit SHA")
	}
	sha, found, err := p.h.PipelineHead(ctx, pipelineRepo(p.acct.ID, checkout), key.Ref)
	if err != nil {
		return source, "", api.ErrCapacity("could not resolve the repository branch")
	}
	if !found || !canonicalSandboxSHA(sha) || sha == strings.Repeat("0", 40) {
		return source, "", api.ErrValidation("branch unavailable, use an accessible branch or a full commit SHA")
	}
	p.heads[key] = sha
	return checkout, sha, nil
}

// The signature includes the workflow, resolved revisions, template builds,
// source identities and resource settings, but not moving branch heads.
func (p *pipelinePlanner) decideChanges(spec api.WorkflowSpec, plan *agentstore.SandboxPipelinePlan, hasFilters bool) error {
	ctx := p.req.Context()
	signature := *plan
	signature.Check.Stages = slices.Clone(plan.Check.Stages)
	for i := range signature.Check.Stages {
		signature.Check.Stages[i].CommitSHA = ""
	}
	// Admission and reporting policies do not change executed work.
	// Add them to the public check only after fixing the signature.
	spec.UsagePolicy = nil
	spec.RegressionGate = nil
	raw, err := json.Marshal([]any{spec, signature})
	if err != nil {
		return err
	}
	plan.Signature = fmt.Sprintf("%x", sha256.Sum256(raw))
	if !hasFilters {
		return nil
	}
	if p.source != nil && p.source.Number > 0 {
		p.decidePullRequestChanges(ctx, spec, plan)
		return nil
	}
	previous, err := p.store.LastSuccessfulSandboxPipelinePlan(ctx, p.acct.ID, p.app, spec.Name)
	if err != nil {
		return err
	}
	skip := false
	for i, step := range spec.Steps {
		stage := &plan.Check.Stages[i]
		if skip {
			stage.Decision = api.SandboxPipelineDecision{Skip: true, Reason: "dependency_skipped"}
			continue
		}
		if step.Changes == nil {
			continue
		}
		stage.Decision = api.SandboxPipelineDecision{Reason: "no_matching_baseline", HeadSHA: stage.CommitSHA}
		if previous == nil || previous.Signature != plan.Signature || len(previous.Check.Stages) != len(spec.Steps) {
			continue
		}
		// A filtered step controls its dependent chain. A second repository
		// moving independently is never covered by this comparison.
		independent := false
		for k, other := range plan.Check.Stages {
			if other.CommitSHA != previous.Check.Stages[k].CommitSHA && (other.Repository != stage.Repository || other.CommitSHA != stage.CommitSHA || previous.Check.Stages[k].CommitSHA != previous.Check.Stages[i].CommitSHA) {
				independent = true
				break
			}
		}
		if independent {
			stage.Decision.Reason = "other_source_changed"
			continue
		}
		stage.Decision = p.compare(ctx, *stage, plan.Pins[stage.Name].InstallationID, previous.Check.Stages[i].CommitSHA, *step.Changes)
		skip = stage.Decision.Skip
	}
	return nil
}

func (p *pipelinePlanner) compare(ctx context.Context, stage api.SandboxPipelineStage, install int64, base string, filter api.SandboxChanges) api.SandboxPipelineDecision {
	head := stage.CommitSHA
	decision := api.SandboxPipelineDecision{Reason: "changes_unavailable", BaseSHA: base, HeadSHA: head}
	if base == head {
		decision.Skip = true
		decision.Reason = "unchanged_commit"
		return decision
	}
	if p.h.PipelineChanges == nil || !canonicalSandboxSHA(base) {
		return decision
	}
	ctx, cancel := context.WithTimeout(ctx, api.CIGitHubRPCSeconds*time.Second)
	defer cancel()
	binding := pipelineRepo(p.acct.ID, api.SandboxCheckoutRequest{Repository: stage.Repository, InstallationID: install})
	changes, err := p.h.PipelineChanges(ctx, binding, base, head)
	if err != nil || changes.MergeBaseSHA != base {
		return decision
	}
	result := changes.PathDecision(ctx, base, head, filter.Include, filter.Exclude)
	decision.Skip, decision.Reason, decision.FileCount = result.Outcome == "skip", result.Reason, result.FileCount
	return decision
}
