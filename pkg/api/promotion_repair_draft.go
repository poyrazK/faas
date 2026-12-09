package api

import (
	"context"
	"net/http"
	"net/url"
)

func promotionRepairDraftPath(app, attempt string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/deployment-promotions/" + url.PathEscape(attempt) + "/repair"
}

// GetPromotionRepairDraft reads the reviewed GitHub draft attached to a failed promotion.
func (c *Client) GetPromotionRepairDraft(ctx context.Context, app, attempt string) (RegressionIncidentRepair, error) {
	var draft RegressionIncidentRepair
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, promotionRepairDraftPath(app, attempt), nil, &draft)
	return draft, err
}

// RegisterPromotionRepairDraft binds one reviewed draft to the original failure.
func (c *Client) RegisterPromotionRepairDraft(ctx context.Context, app, attempt string, input RegressionRepairRegistration) (RegressionIncidentRepair, error) {
	var draft RegressionIncidentRepair
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPut, promotionRepairDraftPath(app, attempt), input, &draft)
	return draft, err
}
