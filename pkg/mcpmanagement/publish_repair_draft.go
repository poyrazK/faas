package mcpmanagement

import (
	"context"
	"encoding/hex"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const publishRepairDraftTool = "gregale_publish_repair_draft"

type publishRepairDraftArgs struct {
	App                string `json:"app" jsonschema:"Production app slug from the saved repair review"`
	PromotionAttemptID string `json:"promotion_attempt_id" jsonschema:"Original failed promotion attempt"`
	ReviewID           string `json:"review_id" jsonschema:"Exact checked fix and diff review ID"`
}

func (m *management) publishRepairDraft(ctx context.Context, a publishRepairDraftArgs) (any, error) {
	if !api.ValidDeploymentAttemptID(a.PromotionAttemptID) || len(a.ReviewID) != 64 || strings.ToLower(a.ReviewID) != a.ReviewID {
		return nil, invalid("invalid_argument", "provide the original failed promotion and exact hosted repair review")
	}
	if _, err := hex.DecodeString(a.ReviewID); err != nil {
		return nil, invalid("invalid_argument", "provide a valid repair review ID")
	}
	if _, err := m.consentedApp(ctx, a.App, true); err != nil {
		return nil, err
	}
	current, err := m.client.GetPromotionRepairSubmission(ctx, a.App, a.PromotionAttemptID)
	if err != nil {
		return nil, err
	}
	if current.ReviewID != a.ReviewID || current.PromotionAttemptID != a.PromotionAttemptID || current.App != a.App {
		return nil, invalid("release_review_changed", "review the current repair submission before publishing")
	}
	switch current.Status {
	case api.RepairSubmissionDraft:
		return current, nil
	case api.RepairSubmissionPending:
		return m.client.RecoverPromotionRepairSubmission(ctx, a.App, a.PromotionAttemptID, a.ReviewID)
	case api.RepairSubmissionReview:
		return m.client.ApplyPromotionRepairSubmission(ctx, a.App, a.PromotionAttemptID, a.ReviewID)
	default:
		return nil, invalid("invalid_response", "the draft receipt has an unknown status")
	}
}
