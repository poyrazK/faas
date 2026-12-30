package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// A workflow chooses a saved plan. Only its owner can approve the source and
// receiving app in the corresponding immutable definition.
type WorkflowSandboxStep struct {
	InfrastructureRetries int    `json:"infrastructure_retries,omitempty" yaml:"infrastructure_retries,omitempty" toml:"infrastructure_retries,omitempty"`
	Definition            string `json:"definition" yaml:"definition" toml:"definition"`
	Revision              int    `json:"revision,omitempty" yaml:"revision,omitempty" toml:"revision,omitempty"`
}

func (s *WorkflowSandboxStep) UnmarshalJSON(data []byte) error {
	type wire WorkflowSandboxStep
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode((*wire)(s))
}

type SandboxJobWorkflowBinding struct {
	AppID           string `json:"app_id" jsonschema:"Application UUID permitted to run this definition as a workflow stage"`
	Repository      string `json:"repository,omitempty"`
	Ref             string `json:"ref,omitempty"`
	InstallationID  int64  `json:"installation_id,omitempty"`
	SnapshotID      string `json:"snapshot_id,omitempty"`
	Artifact        string `json:"artifact,omitempty" jsonschema:"Use this artifact directory from the preceding stage as the source"`
	PreviousOutputs bool   `json:"previous_outputs,omitempty" jsonschema:"Write the preceding stage's structured results to .gregale-inputs.json in the checkout"`
}

func (b SandboxJobWorkflowBinding) Source() SandboxJobDefinitionRun {
	return SandboxJobDefinitionRun{SnapshotID: b.SnapshotID, SandboxCheckoutRequest: SandboxCheckoutRequest{Repository: b.Repository, Ref: b.Ref, InstallationID: b.InstallationID}}
}

func (b SandboxJobWorkflowBinding) validate(spec CreateSandboxJobRequest) *Problem {
	id, err := uuid.Parse(b.AppID)
	if err != nil || id == uuid.Nil || id.String() != b.AppID {
		return ErrValidation("workflow.app_id must be a canonical application UUID")
	}
	// Changing an earlier stage takes no right to read secrets, so a stage that
	// gets them runs only the repository's own files.
	if len(spec.Secrets) > 0 && (b.Repository == "" || b.PreviousOutputs) {
		return ErrValidation("a workflow definition with secrets needs workflow.repository, and takes no artifact, snapshot or outputs of another stage")
	}
	if b.Artifact != "" {
		if !validJobArtifact(b.Artifact) || b.Source() != (SandboxJobDefinitionRun{}) {
			return ErrValidation("workflow.artifact requires one prior artifact path and no other source")
		}
		return nil
	}
	_, p := b.Source().Resolve(spec)
	return p
}

type WorkflowSandboxResult struct {
	UsageViolations       []SandboxPipelineUsageViolation `json:"usage_violations,omitempty"`
	RegressionGate        *SandboxPipelineGateResult      `json:"regression_gate,omitempty"`
	Diagnostic            *SandboxJobDiagnostic           `json:"diagnostic,omitempty"`
	InfrastructureRetries int                             `json:"infrastructure_retries,omitempty"`
	Receipt               *SandboxPipelineReceipt         `json:"receipt,omitempty"`
	Decision              *SandboxPipelineDecision        `json:"decision,omitempty"`
	JobID                 string                          `json:"job_id,omitempty"`
	State                 string                          `json:"state"`
	Definition            *SandboxJobDefinitionRef        `json:"definition,omitempty"`
	Outputs               SandboxJobOutputs               `json:"outputs,omitempty"`
	Artifacts             []SandboxJobArtifact            `json:"artifacts,omitempty"`
	Quality               *SandboxJobQuality              `json:"quality,omitempty"`
	ErrorCode             string                          `json:"error_code,omitempty"`
}

func (r WorkflowSandboxResult) Success() bool {
	return r.JobID != "" && r.State == SandboxJobSucceeded && r.ErrorCode == "" && (r.Quality == nil || r.Quality.Passed)
}

const workflowSandboxPrefix = "workflow.sandbox."

func WorkflowSandboxEventName(run, step string, generation int) string {
	return workflowSandboxPrefix + uuid.NewSHA1(uuid.NameSpaceOID, []byte("gregale-sandbox-stage\x00"+run+"\x00"+step+"\x00"+strconv.Itoa(generation))).String()
}

func WorkflowSandboxTimeout(spec WorkflowStepSpec) time.Duration {
	if spec.Timeout != 0 {
		return spec.Timeout
	}
	return WorkflowSandboxStepDefaultTimeout
}

// Sandbox workflows use a single dependency chain. The previous stage has
// reached a terminal job receipt (including teardown) before the next starts.
func ValidateSandboxPipeline(spec WorkflowSpec) error {
	found := false
	for _, step := range spec.Steps {
		if step.Reuse != nil {
			if step.Sandbox == nil {
				return fmt.Errorf("workflow: reuse requires a sandbox step")
			}
			if _, err := step.Reuse.Seconds(); err != nil {
				return fmt.Errorf("workflow: step %q: %w", step.Name, err)
			}
		}
		if step.Changes != nil {
			if step.Sandbox == nil {
				return fmt.Errorf("workflow: changes requires a sandbox step")
			}
			if err := step.Changes.validate(); err != nil {
				return fmt.Errorf("workflow: step %q: %w", step.Name, err)
			}
		}
		if step.Sandbox != nil {
			found = true
		}
	}
	if p := spec.UsagePolicy; p != nil {
		if !found {
			return fmt.Errorf("workflow: usage_policy requires a sandbox pipeline")
		}
		if err := p.Validate(); err != nil {
			return fmt.Errorf("workflow: %w", err)
		}
	}
	if gate := spec.RegressionGate; gate != nil {
		if !found {
			return fmt.Errorf("workflow: regression_gate requires a sandbox pipeline")
		}
		if err := gate.validate(); err != nil {
			return fmt.Errorf("workflow: %w", err)
		}
	}
	if spec.Budget != nil {
		if !found {
			return fmt.Errorf("workflow: budget requires a sandbox pipeline")
		}
		if err := spec.Budget.validate(); err != nil {
			return err
		}
	}
	if policy := spec.Supersession; policy != nil {
		if !found || policy.Policy != "latest_only" || policy.Scope != "branch" {
			return fmt.Errorf("workflow: supersession requires a sandbox pipeline, policy latest_only and scope branch")
		}
		if policy.DebounceSeconds < 0 || policy.DebounceSeconds > SandboxPipelineDebounceMaxSeconds ||
			time.Duration(policy.DebounceSeconds)*time.Second >= WorkflowSandboxTimeout(spec.Steps[0]) {
			return fmt.Errorf("workflow: debounce_seconds must be between 0 and %d and shorter than the first stage timeout", SandboxPipelineDebounceMaxSeconds)
		}
	}
	if !found {
		return nil
	}
	if len(spec.Steps) > SandboxJobPipelineStagesMax || spec.MaxConcurrentActions > 1 || spec.Code != nil {
		return fmt.Errorf("workflow: sandbox pipelines require at most %d sequential stages", SandboxJobPipelineStagesMax)
	}
	for i, step := range spec.Steps {
		if step.Sandbox == nil || ValidateSandboxJobDefinitionRef(step.Sandbox.Definition, step.Sandbox.Revision) != nil {
			return fmt.Errorf("workflow: step %q requires a saved sandbox definition and optional revision", step.Name)
		}
		if step.Sandbox.InfrastructureRetries < 0 || step.Sandbox.InfrastructureRetries > SandboxPipelineInfrastructureRetriesMax {
			return fmt.Errorf("workflow: step %q infrastructure_retries must be between 0 and %d", step.Name, SandboxPipelineInfrastructureRetriesMax)
		}
		if i == 0 && len(step.DependsOn) != 0 || i > 0 && (len(step.DependsOn) != 1 || step.DependsOn[0] != spec.Steps[i-1].Name) {
			return fmt.Errorf("workflow: sandbox step %q must follow the preceding stage", step.Name)
		}
		if len(step.Input) != 0 || step.Method != "" || step.Retry != nil || step.OnTimeout != "" || step.OnFailure != "" || step.ManagedOperation {
			return fmt.Errorf("workflow: sandbox step %q accepts only a definition, dependencies, changes, reuse, when and timeout", step.Name)
		}
	}
	return nil
}
