package mcpmanagement

import (
	"context"
	"encoding/json"

	"github.com/onebox-faas/faas/pkg/api"
)

type sandboxPipelineDailyArgs struct {
	AppID string `json:"app_id" jsonschema:"Application UUID"`
}

func (m *management) sandboxPipelineDaily(ctx context.Context, a sandboxPipelineDailyArgs) (any, error) {
	return m.client.GetSandboxPipelineDailyUsage(ctx, a.AppID)
}

type sandboxPipelineComparisonArgs struct {
	RunID    string `json:"run_id" jsonschema:"Target sandbox workflow run UUID"`
	Baseline string `json:"baseline,omitempty" jsonschema:"Another run UUID or last_successful (default)"`
}

func (m *management) compareSandboxPipelines(ctx context.Context, a sandboxPipelineComparisonArgs) (any, error) {
	return m.client.CompareSandboxPipelines(ctx, a.RunID, a.Baseline)
}

type sandboxPipelineGateSimulationArgs struct {
	RunID string `json:"run_id" jsonschema:"Workflow run UUID anchoring the history window"`
	api.SandboxPipelineGateSimulationRequest
}

func (m *management) simulateSandboxPipelineGate(ctx context.Context, a sandboxPipelineGateSimulationArgs) (any, error) {
	return m.client.SimulateSandboxPipelineGate(ctx, a.RunID, a.SandboxPipelineGateSimulationRequest)
}

type sandboxPipelineInsightsArgs struct {
	RunID string `json:"run_id" jsonschema:"Workflow run UUID for a planned sandbox pipeline"`
}

func (m *management) sandboxPipelineInsights(ctx context.Context, a sandboxPipelineInsightsArgs) (any, error) {
	return m.client.GetSandboxPipelineInsights(ctx, a.RunID)
}

type checkSandboxPipelineArgs struct {
	AppID    string          `json:"app_id" jsonschema:"ID of the application bound to the saved definitions"`
	Workflow json.RawMessage `json:"workflow" jsonschema:"Workflow with name, optional budget (max_ram_mb, max_compute_mb_seconds, max_duration_seconds, max_artifact_mb) and sequential steps. Optional usage_policy sets daily_compute_mb_seconds or daily_runs with on_exceeded warn or reject. Optional regression_gate accepts mode warn or fail and one or more of max_duration_growth_percent, max_memory_growth_percent and max_artifact_growth_percent. Event runs can set supersession with policy latest_only, scope branch, debounce_seconds and cancel_in_progress. Each step has a name and sandbox.definition, optional sandbox.revision, sandbox.infrastructure_retries (0 to 2), changes.include and changes.exclude. Deterministic offline stages with a pinned template can opt into reuse.enabled and reuse.ttl. Each step after the first depends_on the previous name."`
}

func (m *management) checkSandboxPipeline(ctx context.Context, a checkSandboxPipelineArgs) (any, error) {
	req := api.SandboxPipelineCheckRequest{AppID: a.AppID}
	if err := json.Unmarshal(a.Workflow, &req.Workflow); err != nil {
		return nil, err
	}
	return m.client.CheckSandboxPipeline(ctx, req)
}

type jobDefinitionArgs struct {
	Name     string `json:"name" jsonschema:"Saved sandbox job definition name"`
	Revision int    `json:"revision,omitempty" jsonschema:"Revision to read, including drafts. Omit for the active plan."`
}

type putJobDefinitionArgs struct {
	Name string `json:"name" jsonschema:"Definition name using lowercase letters, digits and inner hyphens"`
	checkSandboxJobArgs
}

type jobDefinitionHistoryArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
	api.SandboxJobDefinitionHistoryOptions
}

func (m *management) getJobDefinitionHistory(ctx context.Context, a jobDefinitionHistoryArgs) (any, error) {
	return m.client.GetSandboxJobDefinitionHistoryWithOptions(ctx, a.Name, a.SandboxJobDefinitionHistoryOptions)
}

type jobDefinitionProtectionArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
}

type putJobDefinitionProtectionArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
	api.SandboxJobDefinitionProtection
}

func (m *management) getJobDefinitionProtection(ctx context.Context, a jobDefinitionProtectionArgs) (any, error) {
	return m.client.GetSandboxJobDefinitionProtection(ctx, a.Name)
}

func (m *management) putJobDefinitionProtection(ctx context.Context, a putJobDefinitionProtectionArgs) (any, error) {
	return m.client.PutSandboxJobDefinitionProtection(ctx, a.Name, a.SandboxJobDefinitionProtection)
}

func (m *management) deleteJobDefinitionProtection(ctx context.Context, a jobDefinitionProtectionArgs) (any, error) {
	if err := m.client.DeleteSandboxJobDefinitionProtection(ctx, a.Name); err != nil {
		return nil, err
	}
	return map[string]bool{"deleted": true}, nil
}

type putJobPullRequestTriggerArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
	api.SandboxJobPullRequestTrigger
}

func (m *management) getJobPullRequestTrigger(ctx context.Context, a jobDefinitionProtectionArgs) (any, error) {
	return m.client.GetSandboxJobPullRequestTrigger(ctx, a.Name)
}

func (m *management) putJobPullRequestTrigger(ctx context.Context, a putJobPullRequestTriggerArgs) (any, error) {
	return m.client.PutSandboxJobPullRequestTrigger(ctx, a.Name, a.SandboxJobPullRequestTrigger)
}

func (m *management) deleteJobPullRequestTrigger(ctx context.Context, a jobDefinitionProtectionArgs) (any, error) {
	if err := m.client.DeleteSandboxJobPullRequestTrigger(ctx, a.Name); err != nil {
		return nil, err
	}
	return map[string]bool{"deleted": true}, nil
}

type promoteJobDefinitionArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
	api.SandboxJobDefinitionPromotion
}

func (m *management) previewJobDefinitionPromotion(ctx context.Context, a promoteJobDefinitionArgs) (any, error) {
	return m.client.PreviewSandboxJobDefinitionPromotion(ctx, a.Name, a.SandboxJobDefinitionPromotion)
}

func (m *management) promoteJobDefinition(ctx context.Context, a promoteJobDefinitionArgs) (any, error) {
	return m.client.PromoteSandboxJobDefinition(ctx, a.Name, a.SandboxJobDefinitionPromotion)
}

func (m *management) putJobDefinitionDraft(ctx context.Context, a putJobDefinitionArgs) (any, error) {
	spec := a.CreateSandboxJobRequest
	spec.Repository = a.Repository
	return m.client.PutSandboxJobDefinitionDraft(ctx, a.Name, spec)
}

type rollbackJobDefinitionArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
	api.SandboxJobDefinitionRollback
}

func (m *management) rollbackJobDefinition(ctx context.Context, a rollbackJobDefinitionArgs) (any, error) {
	return m.client.RollbackSandboxJobDefinition(ctx, a.Name, a.SandboxJobDefinitionRollback)
}

type jobDefinitionSourceArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
	api.SandboxJobDefinitionRun
	Repository string `json:"repository,omitempty" jsonschema:"Connected repository as owner/name. Omit for a workspace snapshot."`
}

type runJobDefinitionArgs struct {
	jobDefinitionSourceArgs
	IdempotencyKey string `json:"idempotency_key" jsonschema:"Stable key for this submission"`
}

func (m *management) listJobDefinitions(ctx context.Context, _ struct{}) (any, error) {
	return m.client.ListSandboxJobDefinitions(ctx)
}

func (m *management) getJobDefinition(ctx context.Context, a jobDefinitionArgs) (any, error) {
	return m.client.GetSandboxJobDefinition(ctx, a.Name, a.Revision)
}

type compareSandboxJobRevisionsArgs struct {
	Name     string `json:"name" jsonschema:"Saved sandbox job definition name"`
	Revision int    `json:"revision,omitempty" jsonschema:"Target revision. Omit for the active plan."`
	Baseline int    `json:"baseline,omitempty" jsonschema:"Different revision of the same definition. Omit for the preceding active plan."`
}

func (m *management) compareSandboxJobRevisions(ctx context.Context, a compareSandboxJobRevisionsArgs) (any, error) {
	return m.client.CompareSandboxJobRevisions(ctx, a.Name, a.Revision, a.Baseline)
}

type sandboxJobDefinitionGateArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
	api.SandboxJobDefinitionGateRequest
}

func (m *management) evaluateSandboxJobDefinitionGate(ctx context.Context, a sandboxJobDefinitionGateArgs) (any, error) {
	return m.client.EvaluateSandboxJobDefinitionGate(ctx, a.Name, a.SandboxJobDefinitionGateRequest)
}

type sandboxJobReliabilityArgs struct {
	Name     string `json:"name" jsonschema:"Saved sandbox job definition name"`
	Revision int    `json:"revision,omitempty" jsonschema:"Revision to read. Omit for the latest."`
	api.SandboxJobReliabilityOptions
}

func (m *management) sandboxJobReliability(ctx context.Context, a sandboxJobReliabilityArgs) (any, error) {
	return m.client.GetSandboxJobReliabilityWithOptions(ctx, a.Name, a.Revision, a.SandboxJobReliabilityOptions)
}

type sandboxJobTimeoutSimulationArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
	api.SandboxJobTimeoutSimulationRequest
}

func (m *management) simulateSandboxJobTimeouts(ctx context.Context, a sandboxJobTimeoutSimulationArgs) (any, error) {
	return m.client.SimulateSandboxJobTimeouts(ctx, a.Name, a.SandboxJobTimeoutSimulationRequest)
}

type sandboxJobTestGateSimulationArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
	api.SandboxJobTestGateSimulationRequest
}

type sandboxJobRetrySimulationArgs struct {
	Name string `json:"name" jsonschema:"Saved sandbox job definition name"`
	api.SandboxJobRetrySimulationRequest
}

func (m *management) simulateSandboxJobRetries(ctx context.Context, a sandboxJobRetrySimulationArgs) (any, error) {
	return m.client.SimulateSandboxJobRetries(ctx, a.Name, a.SandboxJobRetrySimulationRequest)
}

func (m *management) simulateSandboxJobTestGate(ctx context.Context, a sandboxJobTestGateSimulationArgs) (any, error) {
	return m.client.SimulateSandboxJobTestGate(ctx, a.Name, a.SandboxJobTestGateSimulationRequest)
}

func (m *management) putJobDefinition(ctx context.Context, a putJobDefinitionArgs) (any, error) {
	spec := a.CreateSandboxJobRequest
	spec.Repository = a.Repository
	return m.client.PutSandboxJobDefinition(ctx, a.Name, spec)
}

func (m *management) checkJobDefinition(ctx context.Context, a jobDefinitionSourceArgs) (any, error) {
	run := a.SandboxJobDefinitionRun
	run.Repository = a.Repository
	return m.client.CheckSandboxJobDefinition(ctx, a.Name, run)
}

func (m *management) runJobDefinition(ctx context.Context, a runJobDefinitionArgs) (any, error) {
	run := a.SandboxJobDefinitionRun
	run.Repository = a.Repository
	return m.client.RunSandboxJobDefinition(ctx, a.Name, a.IdempotencyKey, run)
}
