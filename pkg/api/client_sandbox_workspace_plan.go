package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// A plan has room for 32 pairs of hashes, session identity and expiry.
// Reserve this space in both the preview response and subsequent write.
const SandboxWorkspacePlanMaxBytes = 8 << 10

type SandboxWorkspacePlanRequest struct {
	Edits       []SandboxFileEditRequest     `json:"edits,omitempty" jsonschema:"Ordered literal edits. Use edits or changes, never both."`
	Changes     []SandboxWorkspaceFileChange `json:"changes,omitempty" jsonschema:"Ordered create, edit, rename or delete operations. The plan captures source hashes and destination absence."`
	RequireUndo bool                         `json:"require_undo,omitempty" jsonschema:"Require retained originals and bind the plan to this baseline."`
}

func (r SandboxWorkspacePlanRequest) Preview() SandboxWorkspaceApplyRequest {
	return SandboxWorkspaceApplyRequest{Edits: r.Edits, Changes: r.Changes, DryRun: true, RequireUndo: r.RequireUndo}
}

func (r SandboxWorkspacePlanRequest) Validate() *Problem {
	if prob := r.Preview().Validate(); prob != nil {
		return prob
	}
	// Leave room for the plan, field names and an optional escaped retry key.
	if raw, err := json.Marshal(r); err != nil || len(raw) > SandboxWorkspaceApplyRequestBytes-SandboxWorkspacePlanMaxBytes-1024 {
		return ErrValidation("workspace edits are too large to submit with a plan")
	}
	return nil
}

// SandboxWorkspacePlan contains no paths, file text, patches or credentials.
// Files are positional. EditsSHA256 binds paths, order and literal arguments.
type SandboxWorkspacePlan struct {
	PlanID      string                     `json:"plan_id"`
	SandboxID   string                     `json:"sandbox_id"`
	ExpiresAt   string                     `json:"expires_at"`
	EditsSHA256 string                     `json:"edits_sha256"`
	Files       []SandboxWorkspacePlanFile `json:"files"`
	RequireUndo bool                       `json:"require_undo,omitempty"`
	BaselineID  string                     `json:"baseline_id,omitempty"`
}

type SandboxWorkspacePlanFile struct {
	BeforeSHA256 string `json:"before_sha256"`
	AfterSHA256  string `json:"after_sha256"`
}

func (f SandboxWorkspacePlanFile) matches(item SandboxFileEditResult) bool {
	return f.BeforeSHA256 == item.BeforeSHA256 && f.AfterSHA256 == item.AfterSHA256
}

func SandboxWorkspaceEditsSHA256(edits []SandboxFileEditRequest) string {
	raw, _ := json.Marshal(edits)
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:])
}

func (p SandboxWorkspacePlan) validate(req SandboxWorkspaceApplyRequest) *Problem {
	if !validWorkspaceBaselineID(p.PlanID) || p.SandboxID == "" || len(p.SandboxID) > 128 ||
		(p.RequireUndo && !validWorkspaceBaselineID(p.BaselineID)) || (!p.RequireUndo && p.BaselineID != "") {
		return ErrValidation("invalid workspace plan identity or undo baseline")
	}
	// The guest checks expiry after looking for an existing write receipt.
	if _, err := time.Parse(time.RFC3339, p.ExpiresAt); err != nil || len(p.ExpiresAt) > 35 {
		return ErrValidation("invalid workspace plan expiry")
	}
	edits := req.Operations()
	if len(p.Files) != len(edits) || p.EditsSHA256 != req.ChangesSHA256() {
		return ErrValidation("workspace edits changed since planning. Create a new plan")
	}
	for i, f := range p.Files {
		if !validWorkspaceHashes(edits[i].Operation, f.BeforeSHA256, f.AfterSHA256) ||
			(edits[i].ExpectedSHA256 != "" && !strings.EqualFold(edits[i].ExpectedSHA256, f.BeforeSHA256)) {
			return ErrValidation("invalid workspace plan file hashes")
		}
	}
	return nil
}

type SandboxWorkspacePlanResult struct {
	SandboxWorkspaceApplyResult
	Plan *SandboxWorkspacePlan `json:"plan,omitempty"`
}

// DecodeSandboxWorkspacePlan accepts a plan only with a successful preview
// and checks that every pair of digests describes the corresponding item.
func DecodeSandboxWorkspacePlan(raw json.RawMessage, id string, req SandboxWorkspacePlanRequest) (SandboxWorkspacePlanResult, error) {
	preview, err := DecodeSandboxWorkspaceApply(raw, req.Preview())
	if err != nil {
		return SandboxWorkspacePlanResult{}, err
	}
	var meta struct {
		Plan *SandboxWorkspacePlan `json:"plan"`
	}
	invalid := errors.New("invalid workspace plan response")
	if json.Unmarshal(raw, &meta) != nil || (preview.State == "preview") != (meta.Plan != nil) {
		return SandboxWorkspacePlanResult{}, invalid
	}
	if p := meta.Plan; p != nil {
		if p.SandboxID != id || p.RequireUndo != req.RequireUndo || p.validate(req.Preview()) != nil {
			return SandboxWorkspacePlanResult{}, invalid
		}
		for i, item := range preview.Items {
			if !p.Files[i].matches(item.SandboxFileEditResult) {
				return SandboxWorkspacePlanResult{}, invalid
			}
		}
	}
	return SandboxWorkspacePlanResult{SandboxWorkspaceApplyResult: preview, Plan: meta.Plan}, nil
}

// PlanSandboxWorkspace previews the edits without staging or writing files.
// Pass the successful result's Plan with the same edits to ApplySandboxWorkspace.
func (c *Client) PlanSandboxWorkspace(ctx context.Context, id, token string, req SandboxWorkspacePlanRequest) (SandboxWorkspacePlanResult, error) {
	if prob := req.Validate(); prob != nil {
		return SandboxWorkspacePlanResult{}, prob
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodPost, "/workspace:plan", nil, req)
	if err != nil {
		return SandboxWorkspacePlanResult{}, err
	}
	return DecodeSandboxWorkspacePlan(raw, id, req)
}
