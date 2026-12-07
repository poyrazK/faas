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
// send the compressed and unpacked byte counts of a pending local upload
// in place of a source ID.
type SandboxJobCheckRequest struct {
	CreateSandboxJobRequest
	LocalSourceBytes         int64  `json:"local_source_bytes,omitempty"`
	LocalSourceUnpackedBytes *int64 `json:"local_source_unpacked_bytes,omitempty"`
}

func (r SandboxJobCheckRequest) Validate() *Problem {
	if r.LocalSourceUnpackedBytes != nil && (r.LocalSourceBytes <= 0 || *r.LocalSourceUnpackedBytes < 0) {
		return ErrValidation("local_source_unpacked_bytes must be nonnegative and requires positive local_source_bytes")
	}
	if r.LocalSourceBytes == 0 {
		return r.CreateSandboxJobRequest.Validate()
	}
	if r.LocalSourceBytes < 0 || r.SnapshotID != "" || r.SandboxCheckoutRequest != (SandboxCheckoutRequest{}) {
		return ErrValidation("provide a positive local_source_bytes in place of a repository or snapshot_id")
	}
	return r.ValidateCommand()
}

type SandboxJobCheckSource struct {
	Kind       string `json:"kind"`
	Bytes      int64  `json:"bytes,omitempty"`
	SnapshotID string `json:"snapshot_id,omitempty"`
	Repository string `json:"repository,omitempty"`
	Ref        string `json:"ref,omitempty"`
}

// SandboxJobCheck describes the settings eligible at the time of the check.
type SandboxJobCheck struct {
	Source            SandboxJobCheckSource `json:"source"`
	Preset            string                `json:"preset,omitempty"`
	Template          string                `json:"template,omitempty"`
	TemplateBuildID   string                `json:"template_build_id,omitempty"`
	Network           SandboxNetwork        `json:"network"`
	Secrets           []SandboxJobSecretRef `json:"secrets,omitempty"`
	RAMMB             int                   `json:"ram_mb"`
	TimeoutSeconds    int                   `json:"timeout_seconds"`
	MaxTimeoutSeconds int                   `json:"max_timeout_seconds"`
}

func (c *Client) CheckSandboxJob(ctx context.Context, request SandboxJobCheckRequest) (SandboxJobCheck, error) {
	var result SandboxJobCheck
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, "/v1/sandbox-jobs/check", request, &result)
	return result, err
}
