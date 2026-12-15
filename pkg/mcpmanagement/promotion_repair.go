package mcpmanagement

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

const getPromotionRepairTool = "gregale_get_promotion_repair"

type promotionRepairArgs struct {
	App                string `json:"app" jsonschema:"Production app with diagnostic consent"`
	PromotionAttemptID string `json:"promotion_attempt_id" jsonschema:"Original failed or aborted promotion attempt"`
}

type promotionRepairView struct {
	*previewrepro.ProductionRepairHandoff
	Failure            api.PromotionServingVerification `json:"failure"`
	RepairSubmission   *api.PromotionRepairSubmission   `json:"repair_submission,omitempty"`
	PublishRepairDraft *savedPlanReference              `json:"publish_repair_draft,omitempty"`
	RevalidateRepair   *savedPlanReference              `json:"revalidate_repair,omitempty"`
	RepairTracking     *incidentRepairTracking          `json:"repair_tracking,omitempty"`
}

func (m *management) getPromotionRepair(ctx context.Context, args promotionRepairArgs) (any, error) {
	if !api.ValidDeploymentAttemptID(args.PromotionAttemptID) {
		return nil, invalid("invalid_argument", "provide the original promotion attempt")
	}
	app, err := m.requestApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	proof, err := m.client.GetPromotionRepairFailure(ctx, args.App, app.ID, args.PromotionAttemptID)
	if err != nil {
		return nil, err
	}
	repair, err := previewrepro.ForProductionFailure(ctx, m.client, app, args.PromotionAttemptID, proof)
	if err != nil {
		return nil, err
	}
	out := promotionRepairView{ProductionRepairHandoff: repair.Handoff(), Failure: proof}
	if err := m.readPromotionRepairSubmission(ctx, &out, repair); err != nil {
		return nil, err
	}
	draft, err := m.client.GetPromotionRepairDraft(ctx, args.App, args.PromotionAttemptID)
	if err == nil {
		target, err := previewrepro.RegisteredPromotionFix(repair, draft)
		if err != nil {
			return nil, err
		}
		out.RepairTracking, err = m.trackProductionRepair(ctx, repair, target)
		if err != nil {
			return nil, err
		}
	} else if !promotionRepairNotFound(err) {
		return nil, err
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		if err := m.checkIncidentApp(ctx, args.App, app.ID); err != nil {
			return err
		}
		if track := out.RepairTracking; track != nil && track.previewAppID != "" {
			preview, err := m.previewOf(ctx, args.App, track.Preview, false)
			if err != nil {
				return err
			}
			if preview.App.ID != track.previewAppID {
				return invalid("request_access_denied", "repair preview identity changed during inspection")
			}
		}
		return nil
	}}, nil
}

func (m *management) readPromotionRepairSubmission(ctx context.Context, out *promotionRepairView, repair previewrepro.ProductionRepair) error {
	submission, err := m.client.GetPromotionRepairSubmission(ctx, repair.App, repair.PromotionAttemptID)
	if promotionRepairNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if submission.App != repair.App || submission.PromotionAttemptID != repair.PromotionAttemptID || submission.Path != repair.Path {
		return invalid("invalid_response", "the submission does not match the original repair")
	}
	out.RepairSubmission = &submission
	if submission.CanRevalidate && m.opts.AllowWrites && m.toolListedForContext(ctx, revalidateRepairPatchTool) {
		args := promotionRepairArgs{App: repair.App, PromotionAttemptID: repair.PromotionAttemptID}
		if m.authorizeToolArgs(ctx, args, true) == nil {
			out.RevalidateRepair = &savedPlanReference{Tool: revalidateRepairPatchTool, Arguments: args}
		}
	}
	if submission.Revalidation != nil && submission.Revalidation.ID != submission.ValidationRunID {
		return nil
	}
	if (submission.Status == api.RepairSubmissionReview || submission.Status == api.RepairSubmissionPending) &&
		m.opts.AllowWrites && m.toolListedForContext(ctx, publishRepairDraftTool) {
		args := publishRepairDraftArgs{App: repair.App, PromotionAttemptID: repair.PromotionAttemptID, ReviewID: submission.ReviewID}
		if m.authorizeToolArgs(ctx, args, true) == nil {
			out.PublishRepairDraft = &savedPlanReference{Tool: publishRepairDraftTool, Arguments: args}
		}
	}
	return nil
}

func promotionRepairNotFound(err error) bool {
	var problem *api.APIError
	return errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound
}
