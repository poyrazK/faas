package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

const (
	SandboxWorkspaceApplyMaxFiles     = 32
	SandboxWorkspaceApplyMaxBytes     = 4 << 20 // each of the original and edited sets
	SandboxWorkspaceApplyRequestBytes = 512 << 10
)

// A batch has one edit per workspace-relative path. The single-file dry_run
// option is not used here. Only the outer request controls publication.
type SandboxWorkspaceApplyRequest struct {
	Edits              []SandboxFileEditRequest     `json:"edits,omitempty" jsonschema:"Literal edits to existing files. Use edits or changes, never both."`
	Changes            []SandboxWorkspaceFileChange `json:"changes,omitempty" jsonschema:"Ordered create, edit, rename or delete operations. Use each path once, up to 32 paths including destinations."`
	Plan               *SandboxWorkspacePlan        `json:"plan,omitempty" jsonschema:"Complete plan object returned by workspace planning. Resend the same ordered edits or changes."`
	DryRun             bool                         `json:"dry_run,omitempty" jsonschema:"Return proposed hashes and unified diffs without writing."`
	RequireUndo        bool                         `json:"require_undo,omitempty" jsonschema:"Reject the batch unless the active retained baseline matches every original file."`
	IdempotencyKey     string                       `json:"idempotency_key,omitempty" jsonschema:"Reuse this key with identical edits if an apply response is lost."`
	WaitServicesMillis int64                        `json:"wait_services_ms,omitempty" jsonschema:"After a write, wait 1 to 60000 ms for matching service restarts. Omit or use zero to return immediately. Check service_verification.outcome."`
	RollbackOnFailure  bool                         `json:"rollback_on_failure,omitempty" jsonschema:"Require retained originals and wait_services_ms. On confirmed startup failure, attempt one guarded undo and verify recovery within the same wait budget."`
}

func (r SandboxWorkspaceApplyRequest) Validate() *Problem {
	if prob := validateWorkspaceWait(r.WaitServicesMillis, r.DryRun); prob != nil {
		return prob
	}
	if r.RollbackOnFailure && r.WaitServicesMillis == 0 {
		return ErrValidation("rollback_on_failure requires wait_services_ms")
	}
	if (r.Edits == nil) == (r.Changes == nil) || len(r.Edits)+len(r.Changes) < 1 || len(r.Edits)+len(r.Changes) > SandboxWorkspaceApplyMaxFiles {
		return ErrValidation("provide either edits or changes with 1 to 32 entries")
	}
	if r.IdempotencyKey != "" && (r.DryRun || !ValidSandboxCommandKey(r.IdempotencyKey)) {
		return ErrValidation("idempotency_key is for writes only and must contain 1 to 128 visible ASCII characters")
	}
	var paths workspaceBatchPaths
	for i, c := range r.Operations() {
		if !paths.add(c.Path) || (c.To != "" && !paths.add(c.To)) {
			return ErrValidation(fmt.Sprintf("entry %d requires unique workspace-relative file paths, up to 32 paths and 32 KiB encoded", i))
		}
		if !r.DryRun && r.Plan == nil && c.Operation != "create" && c.ExpectedSHA256 == "" {
			return ErrValidation(fmt.Sprintf("entry %d needs expected_sha256 from a preview or file read", i))
		}
		if r.Changes != nil {
			if prob := c.validate(); prob != nil {
				return ErrValidation(fmt.Sprintf("changes[%d] %s", i, prob.Detail))
			}
		} else {
			if r.Edits[i].DryRun {
				return ErrValidation("set dry_run on the whole batch")
			}
			if prob := r.Edits[i].Validate(); prob != nil {
				return ErrValidation(fmt.Sprintf("edits[%d] %s", i, prob.Detail))
			}
		}
	}
	if r.Plan != nil {
		if r.DryRun || ((r.RequireUndo || r.RollbackOnFailure) && !r.Plan.RequireUndo) {
			return ErrValidation("a plan is for writes only and must include any required undo protection")
		}
		if prob := r.Plan.validate(r); prob != nil {
			return prob
		}
	}
	if raw, err := json.Marshal(r); err != nil || len(raw) > SandboxWorkspaceApplyRequestBytes {
		return ErrValidation("workspace edits exceed 512 KiB")
	}
	return nil
}

func (r SandboxWorkspaceApplyRequest) ValidateForSession(id string) *Problem {
	if r.Plan != nil && r.Plan.SandboxID != id {
		return ErrValidation("the workspace plan belongs to a different sandbox")
	}
	return r.Validate()
}

type SandboxWorkspaceApplyItem struct {
	SandboxFileEditResult
	Operation    string `json:"operation,omitempty"`
	To           string `json:"to,omitempty"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	Patch        string `json:"patch,omitempty"`
	PatchOmitted string `json:"patch_omitted,omitempty"`
}

type SandboxWorkspaceApplyResult struct {
	State               string                      `json:"state"`
	Items               []SandboxWorkspaceApplyItem `json:"items"`
	Replayed            bool                        `json:"replayed,omitempty"`
	BaselineID          string                      `json:"baseline_id,omitempty"`
	UndoID              string                      `json:"undo_id,omitempty"`
	ServiceRestarts     []SandboxEditRestartNotice  `json:"service_restarts,omitempty"`
	ServiceVerification *SandboxServiceVerification `json:"service_verification,omitempty"`
	ServiceRollback     *SandboxServiceRollback     `json:"service_rollback,omitempty"`
}

// Success includes the original verification. A successful recovery does
// not turn the failed change into a successful one.
func (out SandboxWorkspaceApplyResult) Success() bool {
	if out.State != "applied" {
		return out.State == "preview"
	}
	v := out.ServiceVerification
	return v == nil || v.Outcome == "ready" || v.Outcome == "no_matches"
}

// DecodeSandboxWorkspaceApply checks the ordered receipt against its request.
// File contents may appear only in the requested preview patches.
func DecodeSandboxWorkspaceApply(raw json.RawMessage, req SandboxWorkspaceApplyRequest) (SandboxWorkspaceApplyResult, error) {
	ops := req.Operations()
	if req.Plan != nil && len(req.Plan.Files) != len(ops) {
		return SandboxWorkspaceApplyResult{}, errors.New("workspace plan does not match the requested files")
	}
	out, err := decodeWorkspaceBatch(raw, ops, req.DryRun, req.IdempotencyKey != "" || req.Plan != nil, req.WaitServicesMillis, func(i int, item SandboxWorkspaceApplyItem) bool {
		return item.matchesChange(ops[i]) && (req.Plan == nil || req.Plan.Files[i].matches(item.SandboxFileEditResult))
	})
	if err != nil {
		return SandboxWorkspaceApplyResult{}, err
	}
	if (out.ServiceRollback != nil) != (req.RollbackOnFailure && out.State == "applied") || !out.validServiceRollback() {
		return SandboxWorkspaceApplyResult{}, errors.New("invalid workspace service rollback result. Check workspace state before retrying")
	}
	if out.UndoID != "" || out.BaselineID != "" {
		original := out
		original.ServiceRollback = nil
		if prob := (SandboxWorkspaceUndoRequest{Receipt: original}).Validate(); prob != nil {
			return SandboxWorkspaceApplyResult{}, errors.New("invalid undo metadata on workspace receipt")
		}
	}
	if out.State == "applied" && (((req.RequireUndo || req.RollbackOnFailure) && out.UndoID == "") ||
		(req.Plan != nil && req.Plan.RequireUndo && out.BaselineID != req.Plan.BaselineID)) {
		return SandboxWorkspaceApplyResult{}, errors.New("missing undo metadata. Check workspace state before retrying")
	}
	return out, nil
}

func decodeWorkspaceBatch(raw json.RawMessage, ops []SandboxWorkspaceFileChange, dryRun, replayable bool, waitMillis int64, matches func(int, SandboxWorkspaceApplyItem) bool) (SandboxWorkspaceApplyResult, error) {
	var out SandboxWorkspaceApplyResult
	invalid := errors.New("invalid workspace batch response. Check workspace state before retrying")
	if len(raw) > SandboxWorkspaceMaxResponseBytes || json.Unmarshal(raw, &out) != nil || len(out.Items) == 0 ||
		len(out.Items) != len(ops) || (out.Replayed && (dryRun || !replayable)) {
		return SandboxWorkspaceApplyResult{}, invalid
	}
	failed, rolled, partial := false, false, false
	for i, item := range out.Items {
		if item.Path != ops[i].Path || item.Operation != ops[i].Operation || item.To != ops[i].To || item.Applied != (item.State == "applied") ||
			(item.Reason != "") != (item.State == "failed" || item.State == "rollback_failed") {
			return SandboxWorkspaceApplyResult{}, invalid
		}
		if item.State != "preview" && (item.Patch != "" || item.PatchOmitted != "") {
			return SandboxWorkspaceApplyResult{}, invalid
		}
		switch item.State {
		case "preview":
			if !dryRun || (item.Patch == "") == (item.PatchOmitted == "") ||
				(item.PatchOmitted != "" && item.PatchOmitted != "file_too_large" && item.PatchOmitted != "patch_too_large" && !(item.PatchOmitted == "empty_file" && (item.Operation == "create" || item.Operation == "delete")) && !(item.PatchOmitted == "rename" && item.Operation == "rename")) {
				return SandboxWorkspaceApplyResult{}, invalid
			}
		case "applied":
			if dryRun || out.State != "applied" {
				return SandboxWorkspaceApplyResult{}, invalid
			}
		case "skipped":
			if dryRun || out.State == "applied" {
				return SandboxWorkspaceApplyResult{}, invalid
			}
		case "rolled_back", "rollback_failed":
			if dryRun || (item.State == "rollback_failed" && item.Reason != "rollback_conflict" && item.Reason != "rollback_failed") {
				return SandboxWorkspaceApplyResult{}, invalid
			}
			rolled = true
			partial = partial || item.State == "rollback_failed"
		case "failed":
			if !validWorkspaceFailure(item.Reason) {
				return SandboxWorkspaceApplyResult{}, invalid
			}
			failed = true
		default:
			return SandboxWorkspaceApplyResult{}, invalid
		}
		if item.State == "failed" || item.State == "skipped" {
			if item.SandboxFileEditResult != (SandboxFileEditResult{Path: ops[i].Path}) {
				return SandboxWorkspaceApplyResult{}, invalid
			}
		} else if !matches(i, item) {
			return SandboxWorkspaceApplyResult{}, invalid
		}
	}
	expected := "applied"
	switch {
	case partial:
		expected = "partial"
	case rolled:
		expected = "rolled_back"
	case failed:
		expected = "rejected"
	case dryRun:
		expected = "preview"
	}
	if out.State != expected || (rolled && !failed) || !out.validServiceRestarts() ||
		(out.ServiceVerification != nil) != (waitMillis > 0 && expected == "applied") {
		return SandboxWorkspaceApplyResult{}, invalid
	}
	return out, nil
}

func validWorkspaceFailure(reason string) bool {
	switch reason {
	case "already_exists", "not_found", "unsupported", "too_large", "read_failed", "sha256_mismatch", "match_conflict", "changed", "stage_failed", "publish_failed",
		"undo_limit", "baseline_mismatch", "text_not_retained", "receipt_mismatch":
		return true
	}
	return false
}

// ApplySandboxWorkspace returns a per-file receipt for a completed batch,
// including a rejected or rolled-back batch. Check Success before proceeding.
func (c *Client) ApplySandboxWorkspace(ctx context.Context, id, token string, req SandboxWorkspaceApplyRequest) (SandboxWorkspaceApplyResult, error) {
	if prob := req.ValidateForSession(id); prob != nil {
		return SandboxWorkspaceApplyResult{}, prob
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodPost, "/workspace:apply", nil, req)
	if err != nil {
		return SandboxWorkspaceApplyResult{}, err
	}
	return DecodeSandboxWorkspaceApply(raw, req)
}
