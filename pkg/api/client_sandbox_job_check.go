package api

import (
	"context"
	"net/http"
)

const (
	CodeSandboxJobDomainDenied = "sandbox_job_domain_denied"
	SandboxJobSourceLocal      = "local"
	SandboxJobSourceSnapshot   = "snapshot"
	SandboxJobSourceRepository = "repository"
)

// SandboxJobCheckRequest describes a job without submitting it. The CLI can
// send the sizes and compressed SHA-256 of a pending local upload in place
// of a source ID. The checksum lets the server check quota with source reuse.
type SandboxJobCheckRequest struct {
	CreateSandboxJobRequest
	LocalSourceBytes         int64  `json:"local_source_bytes,omitempty"`
	LocalSourceUnpackedBytes *int64 `json:"local_source_unpacked_bytes,omitempty"`
	LocalSourceSHA256        string `json:"local_source_sha256,omitempty"`
}

func (r SandboxJobCheckRequest) Validate() *Problem {
	if r.LocalSourceUnpackedBytes != nil && (r.LocalSourceBytes <= 0 || *r.LocalSourceUnpackedBytes < 0) {
		return ErrValidation("local_source_unpacked_bytes must be nonnegative and requires positive local_source_bytes")
	}
	if r.LocalSourceBytes == 0 {
		if r.LocalSourceSHA256 != "" {
			return ErrValidation("local_source_sha256 requires positive local_source_bytes")
		}
		return r.CreateSandboxJobRequest.Validate()
	}
	if r.LocalSourceBytes < 0 || r.SnapshotID != "" || r.SandboxCheckoutRequest != (SandboxCheckoutRequest{}) {
		return ErrValidation("provide a positive local_source_bytes in place of a repository or snapshot_id")
	}
	return r.ValidateCommand()
}

type SandboxJobCheckSource struct {
	Kind         string `json:"kind"`
	QuotaChecked bool   `json:"quota_checked,omitempty"`
	Bytes        int64  `json:"bytes,omitempty"`
	SnapshotID   string `json:"snapshot_id,omitempty"`
	Repository   string `json:"repository,omitempty"`
	Ref          string `json:"ref,omitempty"`
}

// SandboxJobCheck describes the settings eligible at the time of the check.
type SandboxJobCheck struct {
	JUnitFile         string                   `json:"junit_file,omitempty"`
	TestGate          *SandboxJobTestGate      `json:"test_gate,omitempty"`
	Assertions        []SandboxJobAssertion    `json:"assertions,omitempty"`
	Definition        *SandboxJobDefinitionRef `json:"definition,omitempty"`
	OutputFile        string                   `json:"output_file,omitempty"`
	Source            SandboxJobCheckSource    `json:"source"`
	Preset            string                   `json:"preset,omitempty"`
	Template          string                   `json:"template,omitempty"`
	TemplateBuildID   string                   `json:"template_build_id,omitempty"`
	Network           SandboxNetwork           `json:"network"`
	Secrets           []SandboxJobSecretRef    `json:"secrets,omitempty"`
	RAMMB             int                      `json:"ram_mb"`
	TimeoutSeconds    int                      `json:"timeout_seconds"`
	MaxTimeoutSeconds int                      `json:"max_timeout_seconds"`
	Steps             []SandboxJobStepResult   `json:"steps,omitempty"`
}

func (c *Client) CheckSandboxJob(ctx context.Context, request SandboxJobCheckRequest) (SandboxJobCheck, error) {
	var result SandboxJobCheck
	err := c.doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx, c.sandboxJobAdmissionHTTP(request.SnapshotID != ""),
		http.MethodPost, "/v1/sandbox-jobs/check", request, &result, "", nil, false)
	return result, err
}
