package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// AppRollbackUndoPreview identifies the reverse of exactly one committed
// cutover. Its audit ID binds the subsequent request to the reviewed receipt.
type AppRollbackUndoPreview struct {
	OperationID         string                `json:"operation_id"`
	AppID               string                `json:"app_id"`
	AuditID             string                `json:"audit_id,omitempty"`
	CurrentDeploymentID string                `json:"current_deployment_id"`
	TargetDeploymentID  string                `json:"target_deployment_id"`
	CurrentRevision     int                   `json:"current_revision,omitempty"`
	TargetRevision      int                   `json:"target_revision,omitempty"`
	UndoUntil           *time.Time            `json:"undo_until,omitempty"`
	UndoOperationID     string                `json:"undo_operation_id,omitempty"`
	LayerBytes          int64                 `json:"layer_bytes,omitempty"`
	Ready               bool                  `json:"ready"`
	BlockerCode         string                `json:"blocker_code,omitempty"`
	Blocker             string                `json:"blocker,omitempty"`
	Warnings            []BindingCheckFinding `json:"warnings,omitempty"`
}

type AppRollbackUndoRequest struct {
	CutoverWithinSeconds *int32 `json:"cutover_within_seconds,omitempty"`
	ExpectedAuditID      string `json:"expected_audit_id"`
	Verify               bool   `json:"verify,omitempty"`
	VerifyBeforeCutover  bool   `json:"verify_before_cutover,omitempty"`
}

func appRollbackUndoPath(slug, id string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/rollbacks/" + url.PathEscape(id) + "/undo"
}

func (c *Client) PreviewAppRollbackUndo(ctx context.Context, slug, id string) (AppRollbackUndoPreview, error) {
	var out AppRollbackUndoPreview
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, appRollbackUndoPath(slug, id)+"/preview", nil, &out)
	return out, err
}

func (c *Client) UndoAppRollback(ctx context.Context, slug, id string, req AppRollbackUndoRequest) (RollbackOperation, error) {
	var out RollbackOperation
	err := c.do(ctx, http.MethodPost, appRollbackUndoPath(slug, id), req, &out)
	return out, err
}
