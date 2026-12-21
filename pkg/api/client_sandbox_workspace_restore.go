package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// SandboxWorkspaceRestoreRequest targets exactly one file retained by a baseline.
// A preview can discover the preconditions for a subsequent guarded write.
type SandboxWorkspaceRestoreRequest struct {
	BaselineID      string  `json:"baseline_id" jsonschema:"Current baseline ID from this sandbox. The baseline must have retained the original text."`
	Path            string  `json:"path" jsonschema:"One workspace-relative file path from the baseline."`
	ExpectedSHA256  string  `json:"expected_sha256,omitempty" jsonschema:"Current SHA-256 from before.sha256 in a preview. Required to replace an existing file."`
	ExpectedMissing bool    `json:"expected_missing,omitempty" jsonschema:"Require the destination to be absent. Required to recreate a deleted file."`
	ExpectedMode    *uint32 `json:"expected_mode,omitempty" jsonschema:"Current numeric permissions from before.mode. Required to roll back a permission change."`
	DryRun          bool    `json:"dry_run,omitempty" jsonschema:"Preview the proposed rollback and any available unified diff without writing."`
}

func (r SandboxWorkspaceRestoreRequest) Validate() *Problem {
	switch {
	case !validWorkspaceBaselineID(r.BaselineID):
		return ErrValidation("baseline_id must be a UUID from this sandbox")
	case !validWorkspaceChangePath(r.Path):
		return ErrValidation("path must be a workspace-relative file path")
	case r.ExpectedMissing && (r.ExpectedSHA256 != "" || r.ExpectedMode != nil):
		return ErrValidation("expected_missing cannot be combined with expected_sha256 or expected_mode")
	case r.ExpectedSHA256 != "" && !validFileEditHash(r.ExpectedSHA256):
		return ErrValidation("expected_sha256 must be 64 hexadecimal digits")
	case r.ExpectedMode != nil && *r.ExpectedMode > 0o777:
		return ErrValidation("expected_mode must contain only permission bits")
	case !r.DryRun && !r.ExpectedMissing && r.ExpectedSHA256 == "":
		return ErrValidation("provide expected_sha256 or expected_missing to apply a restore")
	}
	return nil
}

const (
	SandboxRestoreReplace   = "replace"
	SandboxRestoreRecreate  = "recreate"
	SandboxRestoreUnchanged = "unchanged"
)

// SandboxWorkspaceRestoreResult describes the current file and the baseline
// version that would replace it. Only previews may return a patch.
type SandboxWorkspaceRestoreResult struct {
	BaselineID string `json:"baseline_id"`
	Action     string `json:"action"`
	Applied    bool   `json:"applied"`
	SandboxWorkspaceChange
}

func (out SandboxWorkspaceRestoreResult) valid(req SandboxWorkspaceRestoreRequest) bool {
	if out.BaselineID != req.BaselineID || out.Path != req.Path ||
		out.After == nil || !validFileEditHash(out.After.SHA256) || out.After.Mode > 0o777 ||
		out.After.Bytes < 0 || out.After.Bytes > SandboxWorkspaceMaxTextBytes ||
		out.Applied != (!req.DryRun && out.Action != SandboxRestoreUnchanged) {
		return false
	}
	if req.DryRun && out.Action != SandboxRestoreUnchanged {
		if (out.Patch == "") == (out.PatchOmitted == "") {
			return false
		}
	} else if out.Patch != "" || out.PatchOmitted != "" {
		return false
	}
	if out.Before == nil {
		return out.Action == SandboxRestoreRecreate && req.ExpectedSHA256 == "" && req.ExpectedMode == nil
	}
	if req.ExpectedMissing || !validFileEditHash(out.Before.SHA256) || out.Before.Bytes < 0 ||
		out.Before.Bytes > SandboxWorkspaceMaxScanBytes || out.Before.Mode > 0o777 ||
		(req.ExpectedSHA256 != "" && !strings.EqualFold(req.ExpectedSHA256, out.Before.SHA256)) ||
		(req.ExpectedMode != nil && *req.ExpectedMode != out.Before.Mode) ||
		(!req.DryRun && req.ExpectedMode == nil && out.Before.Mode != out.After.Mode) {
		return false
	}
	if *out.Before == *out.After {
		return out.Action == SandboxRestoreUnchanged
	}
	return out.Action == SandboxRestoreReplace
}

// RestoreSandboxWorkspaceFile sends one conditional request. If its response
// is lost, preview the path again before attempting another write.
func (c *Client) RestoreSandboxWorkspaceFile(ctx context.Context, id, token string, req SandboxWorkspaceRestoreRequest) (SandboxWorkspaceRestoreResult, error) {
	var out SandboxWorkspaceRestoreResult
	if prob := req.Validate(); prob != nil {
		return out, prob
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodPost, "/workspace:restore", nil, req)
	if err != nil {
		return out, err
	}
	if len(raw) > SandboxWorkspaceMaxResponseBytes || json.Unmarshal(raw, &out) != nil || !out.valid(req) {
		return SandboxWorkspaceRestoreResult{}, errors.New("api: invalid sandbox restore result. Preview the file again before retrying")
	}
	return out, nil
}
