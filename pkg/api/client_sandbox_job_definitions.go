package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	CodeSandboxJobDefinitionNotFound = "sandbox_job_definition_not_found"
	CodeSandboxJobDefinitionLimit    = "sandbox_job_definition_limit"
	CodeSandboxJobDefinitionConflict = "sandbox_job_definition_conflict"
	CodeSandboxJobDefinitionInUse    = "sandbox_job_definition_in_use"
	sandboxJobDefinitionsPath        = "/v1/sandbox-job-definitions"
)

type SandboxJobDefinitionRef struct {
	Name     string `json:"name"`
	Revision int    `json:"revision"`
}

type SandboxJobDefinition struct {
	SandboxJobDefinitionRef
	Draft                  bool                    `json:"draft,omitempty"`
	PreviousActiveRevision int                     `json:"previous_active_revision,omitempty"`
	LatestRevision         int                     `json:"latest_revision,omitempty"`
	Spec                   CreateSandboxJobRequest `json:"spec"`
	CreatedAt              time.Time               `json:"created_at"`
	RestoredFromRevision   int                     `json:"restored_from_revision,omitempty"`
}

// SandboxJobDefinitionRollback only selects immutable revisions. The account
// must still be on ExpectedCurrentRevision when the store appends the copy.
type SandboxJobDefinitionRollback struct {
	Revision                int `json:"revision" jsonschema:"Earlier saved revision to restore as a new revision."`
	ExpectedCurrentRevision int `json:"expected_current_revision" jsonschema:"Latest revision you reviewed. A concurrent save causes a conflict."`
}

func (r SandboxJobDefinitionRollback) Validate(name string) *Problem {
	if prob := ValidateSandboxJobDefinitionRef(name, r.ExpectedCurrentRevision); prob != nil {
		return prob
	}
	if r.Revision < 1 || r.Revision >= r.ExpectedCurrentRevision {
		return ErrValidation("revision must be positive and earlier than expected_current_revision")
	}
	return nil
}

type SandboxJobDefinitionList struct {
	Items  []SandboxJobDefinitionRef `json:"items"`
	Drafts []SandboxJobDefinitionRef `json:"drafts,omitempty"`
}

// Only the input source and the saved revision are selectable at run time.
type SandboxJobDefinitionRun struct {
	SandboxCheckoutRequest
	SnapshotID string `json:"snapshot_id,omitempty" jsonschema:"Workspace snapshot instead of repository"`
	Revision   int    `json:"revision,omitempty" jsonschema:"Saved revision number. Omit to use the latest."`
}

func ValidateSandboxJobDefinitionRef(name string, revision int) *Problem {
	if !ValidSandboxTemplateName(name) {
		return ErrValidation("definition name must contain 1 to 63 lowercase letters, digits or inner hyphens")
	}
	if revision < 0 || revision > SandboxJobDefinitionRevisionsMax {
		return ErrValidation("invalid sandbox job definition revision")
	}
	return nil
}

func (r CreateSandboxJobRequest) ValidateDefinition() *Problem {
	if r.Workflow != nil {
		if p := r.Workflow.validate(r); p != nil {
			return p
		}
	}
	if r.SnapshotID != "" || r.SandboxCheckoutRequest != (SandboxCheckoutRequest{}) {
		return ErrValidation("provide repository or snapshot_id when checking or running the definition")
	}
	return r.ValidateCommand()
}

func (r SandboxJobDefinitionRun) Resolve(spec CreateSandboxJobRequest) (CreateSandboxJobRequest, *Problem) {
	spec.Workflow = nil
	spec.SandboxCheckoutRequest = r.SandboxCheckoutRequest
	spec.SnapshotID = r.SnapshotID
	return spec, spec.Validate()
}

func jobDefinitionPath(name string) string {
	return sandboxJobDefinitionsPath + "/" + url.PathEscape(name)
}

func (c *Client) PutSandboxJobDefinition(ctx context.Context, name string, spec CreateSandboxJobRequest) (SandboxJobDefinition, error) {
	return c.putSandboxJobDefinition(ctx, name, spec, "")
}

// DeleteSandboxJobDefinition removes a definition and all its revisions,
// freeing the name. Protected definitions, ones an unfinished job or a
// stored workflow uses, and ones with a pull request trigger are refused.
func (c *Client) DeleteSandboxJobDefinition(ctx context.Context, name string) error {
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return prob
	}
	return c.doWithoutIdempotencyKey(ctx, http.MethodDelete, jobDefinitionPath(name), nil, nil)
}

func (c *Client) putSandboxJobDefinition(ctx context.Context, name string, spec CreateSandboxJobRequest, suffix string) (SandboxJobDefinition, error) {
	var out SandboxJobDefinition
	if prob := ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return out, prob
	}
	if prob := spec.ValidateDefinition(); prob != nil {
		return out, prob
	}
	return out, c.do(ctx, http.MethodPut, jobDefinitionPath(name)+suffix, spec, &out)
}

func (c *Client) RollbackSandboxJobDefinition(ctx context.Context, name string, req SandboxJobDefinitionRollback) (SandboxJobDefinition, error) {
	var out SandboxJobDefinition
	if prob := req.Validate(name); prob != nil {
		return out, prob
	}
	return out, c.doWithoutIdempotencyKey(ctx, http.MethodPost, jobDefinitionPath(name)+"/rollback", req, &out)
}

func (c *Client) GetSandboxJobDefinition(ctx context.Context, name string, revision int) (SandboxJobDefinition, error) {
	var out SandboxJobDefinition
	if prob := ValidateSandboxJobDefinitionRef(name, revision); prob != nil {
		return out, prob
	}
	path := jobDefinitionPath(name)
	if revision > 0 {
		path += "?revision=" + strconv.Itoa(revision)
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

func (c *Client) ListSandboxJobDefinitions(ctx context.Context) (SandboxJobDefinitionList, error) {
	var out SandboxJobDefinitionList
	return out, c.do(ctx, http.MethodGet, sandboxJobDefinitionsPath, nil, &out)
}

func (c *Client) CheckSandboxJobDefinition(ctx context.Context, name string, req SandboxJobDefinitionRun) (SandboxJobCheck, error) {
	var out SandboxJobCheck
	if prob := ValidateSandboxJobDefinitionRef(name, req.Revision); prob != nil {
		return out, prob
	}
	return out, c.doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx, c.sandboxJobAdmissionHTTP(req.SnapshotID != ""), http.MethodPost, jobDefinitionPath(name)+"/check", req, &out, "", nil, false)
}

func (c *Client) RunSandboxJobDefinition(ctx context.Context, name, key string, req SandboxJobDefinitionRun) (SandboxJob, error) {
	var out SandboxJob
	if prob := ValidateSandboxJobDefinitionRef(name, req.Revision); prob != nil {
		return out, prob
	}
	if !ValidSandboxJobKey(key) {
		return out, ErrValidation("a stable sandbox job idempotency key is required")
	}
	return out, c.doWithClientAndIdempotencyKey(ctx, c.sandboxJobAdmissionHTTP(req.SnapshotID != ""), http.MethodPost, jobDefinitionPath(name)+"/run", req, &out, key)
}

// SandboxJobOutputs preserves numeric values without a float conversion.
type SandboxJobOutputs map[string]json.RawMessage

type SandboxJobUsage struct {
	ProvisioningMS int64                  `json:"provisioning_ms"`
	CommandMS      int64                  `json:"command_ms"`
	Memory         *SandboxJobMemoryUsage `json:"memory,omitempty"`
}

// Memory is sampled for the whole session, including setup and teardown.
type SandboxJobMemoryUsage struct {
	PeakPrivateMB   int64 `json:"peak_private_mb"`
	PrivateMBMillis int64 `json:"private_mb_ms"`
	MeasuredMS      int64 `json:"measured_ms"`
	PausedMS        int64 `json:"paused_ms"`
	FrozenMS        int64 `json:"frozen_ms"`
	Samples         int   `json:"samples"`
	ExpectedSamples int   `json:"expected_samples"`
	ColdBoot        bool  `json:"cold_boot"`
	Final           bool  `json:"final"`
}
