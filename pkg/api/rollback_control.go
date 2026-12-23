package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const (
	CodeRollbackCancelled                      = "rollback_cancelled"
	CodeRollbackCutoverExpired                 = "rollback_cutover_expired"
	CodeRollbackProgressiveGatewaysUnavailable = "rollback_progressive_gateways_unavailable"
)

// CutoverExpired covers partial stages until full cutover. A deadline must never
// interrupt an in-progress service handoff or production verification.
func (op RollbackOperation) CutoverExpired(now time.Time) bool {
	return op.CutoverDeadline != nil && !now.Before(*op.CutoverDeadline) && op.AuditID == "" &&
		(op.Status == "preparing" || op.Status == "ready" || op.Status == "blocked")
}

func (c *Client) CancelCheckedRollback(ctx context.Context, slug, id string) (RollbackOperation, error) {
	var op RollbackOperation
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/rollbacks/"+url.PathEscape(id)+"/cancel", struct{}{}, &op)
	return op, err
}
