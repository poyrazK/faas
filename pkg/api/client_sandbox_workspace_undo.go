package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// SandboxWorkspaceUndoRequest names one complete apply, never arbitrary
// replacement data. The guest checks the receipt against its active baseline.
type SandboxWorkspaceUndoRequest struct {
	Receipt            SandboxWorkspaceApplyResult `json:"receipt" jsonschema:"Complete successful workspace apply result including baseline_id and undo_id."`
	DryRun             bool                        `json:"dry_run,omitempty" jsonschema:"Check the files and preview reverse patches without writing."`
	IdempotencyKey     string                      `json:"idempotency_key,omitempty" jsonschema:"Reuse for retries of this undo write."`
	WaitServicesMillis int64                       `json:"wait_services_ms,omitempty" jsonschema:"After undo, wait 1 to 60000 ms for matching service restarts. Omit or use zero to return immediately. Check service_verification.outcome."`
}

func (r SandboxWorkspaceUndoRequest) Validate() *Problem {
	if prob := validateWorkspaceWait(r.WaitServicesMillis, r.DryRun); prob != nil {
		return prob
	}
	if r.IdempotencyKey != "" && (r.DryRun || !ValidSandboxCommandKey(r.IdempotencyKey)) {
		return ErrValidation("idempotency_key is for writes only and must contain 1 to 128 visible ASCII characters")
	}
	out := r.Receipt
	if !out.validServiceRollback() || (out.ServiceRollback != nil && (out.ServiceRollback.State == "restored" || out.ServiceRollback.State == "partial")) {
		return ErrValidation("cannot undo a restored, partially restored or invalid workspace receipt")
	}
	if out.State != "applied" || !out.validServiceRestarts() || !validWorkspaceBaselineID(out.BaselineID) || !validWorkspaceBaselineID(out.UndoID) ||
		len(out.Items) == 0 || len(out.Items) > SandboxWorkspaceApplyMaxFiles {
		return ErrValidation("provide a successful apply receipt with baseline_id and undo_id from a retained workspace baseline")
	}
	var paths workspaceBatchPaths
	var before, after int
	for _, item := range out.Items {
		if !paths.add(item.Path) || (item.To != "" && !paths.add(item.To)) || !item.Applied || item.State != "applied" ||
			item.Patch != "" || item.PatchOmitted != "" || item.Reason != "" || !item.validChange() || item.BeforeBytes > SandboxWorkspaceMaxTextBytes {
			return ErrValidation("invalid workspace undo receipt item")
		}
		before += item.BeforeBytes
		after += item.AfterBytes
	}
	if before > SandboxWorkspaceMaxRetainedBytes || after > SandboxWorkspaceApplyMaxBytes {
		return ErrValidation("workspace undo receipt exceeds workspace limits")
	}
	return nil
}

// Inverse identifies the operation authorized by this receipt. File data
// for a recreated path comes only from the guest's retained baseline.
func (item SandboxWorkspaceApplyItem) Inverse() SandboxWorkspaceFileChange {
	c := SandboxWorkspaceFileChange{Operation: item.Operation, Path: item.Path, To: item.To, ExpectedSHA256: item.AfterSHA256}
	switch c.Operation {
	case "create":
		c.Operation = "delete"
	case "delete":
		c.Operation = "create"
	case "rename":
		c.Path, c.To = c.To, c.Path
	}
	return c
}

// Reverse returns the expected metadata for an undo. Matches refers to the
// original literal edit, even if its replacement was empty.
func (item SandboxWorkspaceApplyItem) Reverse() SandboxFileEditResult {
	return SandboxFileEditResult{
		Path: item.Inverse().Path, Matches: item.Matches,
		BeforeBytes: item.AfterBytes, AfterBytes: item.BeforeBytes,
		BeforeSHA256: item.AfterSHA256, AfterSHA256: item.BeforeSHA256,
	}
}

func DecodeSandboxWorkspaceUndo(raw json.RawMessage, req SandboxWorkspaceUndoRequest) (SandboxWorkspaceApplyResult, error) {
	ops := make([]SandboxWorkspaceFileChange, len(req.Receipt.Items))
	for i := range ops {
		ops[i] = req.Receipt.Items[i].Inverse()
	}
	out, err := decodeWorkspaceBatch(raw, ops, req.DryRun, req.IdempotencyKey != "", req.WaitServicesMillis, func(i int, item SandboxWorkspaceApplyItem) bool {
		item.Applied = false
		return item.SandboxFileEditResult == req.Receipt.Items[i].Reverse()
	})
	if err == nil && (out.UndoID != "" || out.BaselineID != "" || out.ServiceRollback != nil) {
		return SandboxWorkspaceApplyResult{}, errors.New("unexpected undo metadata on workspace undo response")
	}
	return out, err
}

// UndoSandboxWorkspace restores only the files in the original receipt.
// Like ApplySandboxWorkspace, completed conflicts return a non-success result.
func (c *Client) UndoSandboxWorkspace(ctx context.Context, id, token string, req SandboxWorkspaceUndoRequest) (SandboxWorkspaceApplyResult, error) {
	if prob := req.Validate(); prob != nil {
		return SandboxWorkspaceApplyResult{}, prob
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodPost, "/workspace:undo", nil, req)
	if err != nil {
		return SandboxWorkspaceApplyResult{}, err
	}
	return DecodeSandboxWorkspaceUndo(raw, req)
}
