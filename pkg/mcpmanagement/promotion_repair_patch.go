package mcpmanagement

import (
	"context"
	"encoding/json"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	proposeRepairPatchTool    = "gregale_propose_repair_patch"
	startRepairPatchTool      = "gregale_validate_repair_patch"
	getRepairPatchTool        = "gregale_get_repair_patch"
	reviewRepairPatchTool     = "gregale_review_repair_patch"
	revalidateRepairPatchTool = "gregale_revalidate_repair_patch"
)

type repairPatchArgs struct {
	App                string         `json:"app" jsonschema:"Production app with diagnostic consent"`
	PromotionAttemptID string         `json:"promotion_attempt_id" jsonschema:"Original saved-preview canary attempt"`
	Patch              string         `json:"patch" jsonschema:"Git unified diff of the proposed fix"`
	Fixture            map[string]any `json:"fixture,omitempty" jsonschema:"Synthetic JSON data for the original GET"`
}

type proposeRepairPatchArgs struct {
	App                string         `json:"app" jsonschema:"Production app with diagnostic consent"`
	PromotionAttemptID string         `json:"promotion_attempt_id" jsonschema:"Original saved-preview canary attempt"`
	Fixture            map[string]any `json:"fixture,omitempty" jsonschema:"Synthetic JSON data for the original GET"`
}

type repairPatchRunView struct {
	api.PromotionRepairPatchRun
	Lookup savedPlanReference  `json:"lookup"`
	Review *savedPlanReference `json:"review,omitempty"`
}

type repairPatchLookup struct {
	App                string `json:"app" jsonschema:"Production app with diagnostic consent"`
	PromotionAttemptID string `json:"promotion_attempt_id" jsonschema:"Original saved-preview canary attempt"`
	RunID              string `json:"run_id" jsonschema:"Saved hosted repair validation run ID"`
}

type repairPatchReview struct {
	App                string `json:"app" jsonschema:"Production app with diagnostic consent"`
	PromotionAttemptID string `json:"promotion_attempt_id" jsonschema:"Original saved-preview canary attempt"`
	RunID              string `json:"run_id" jsonschema:"Successful hosted repair validation run ID"`
	Branch             string `json:"branch,omitempty" jsonschema:"Pushed repair branch if one already exists"`
	FixCommit          string `json:"fix_commit,omitempty" jsonschema:"Full commit SHA if a repair branch was already pushed"`
}

func (m *management) startRepairPatch(ctx context.Context, args repairPatchArgs) (any, error) {
	return m.queueRepairPatch(ctx, args.App, args.PromotionAttemptID, args.Fixture, api.PromotionRepairPatchRequest{Patch: args.Patch})
}

func (m *management) proposeRepairPatch(ctx context.Context, args proposeRepairPatchArgs) (any, error) {
	return m.queueRepairPatch(ctx, args.App, args.PromotionAttemptID, args.Fixture, api.PromotionRepairPatchRequest{Propose: true})
}

func (m *management) queueRepairPatch(ctx context.Context, app, attempt string, fixture map[string]any, request api.PromotionRepairPatchRequest) (any, error) {
	if fixture != nil {
		raw, err := json.Marshal(fixture)
		if err != nil {
			return nil, invalid("invalid_argument", "provide a synthetic JSON object as the fixture")
		}
		request.Fixture = raw
	}
	if !api.ValidDeploymentAttemptID(attempt) || !request.Valid() {
		return nil, invalid("invalid_argument", "provide the original attempt, an optional synthetic JSON fixture up to 8 KiB, and a Git diff up to 64 KiB when uploading a patch")
	}
	if _, err := m.consentedApp(ctx, app, true); err != nil {
		return nil, err
	}
	run, err := m.client.StartPromotionRepairPatch(ctx, app, attempt, request)
	if err != nil {
		return nil, err
	}
	if run.App != app || run.PromotionAttempt != attempt || !api.ValidDeploymentAttemptID(run.ID) {
		return nil, invalid("invalid_response", "the server returned a different repair run")
	}
	return m.repairPatchView(ctx, run), nil
}

func (m *management) repairPatchView(ctx context.Context, run api.PromotionRepairPatchRun) repairPatchRunView {
	view := repairPatchRunView{PromotionRepairPatchRun: run, Lookup: savedPlanReference{
		Tool: getRepairPatchTool, Arguments: repairPatchLookup{run.App, run.PromotionAttempt, run.ID},
	}}
	if run.Status == "verified" && run.PublicationExpiresAt != nil && m.opts.AllowWrites && m.toolListedForContext(ctx, reviewRepairPatchTool) {
		args := repairPatchReview{App: run.App, PromotionAttemptID: run.PromotionAttempt, RunID: run.ID}
		if m.authorizeToolArgs(ctx, args, true) == nil {
			view.Review = &savedPlanReference{Tool: reviewRepairPatchTool, Arguments: args}
		}
	}
	return view
}

func (m *management) getRepairPatch(ctx context.Context, args repairPatchLookup) (any, error) {
	if !api.ValidDeploymentAttemptID(args.PromotionAttemptID) || !api.ValidDeploymentAttemptID(args.RunID) {
		return nil, invalid("invalid_argument", "provide the original attempt and validation run ID")
	}
	app, err := m.consentedApp(ctx, args.App, false)
	if err != nil {
		return nil, err
	}
	run, err := m.client.GetPromotionRepairPatch(ctx, args.App, args.PromotionAttemptID, args.RunID)
	if err != nil {
		return nil, err
	}
	if run.App != args.App || run.PromotionAttempt != args.PromotionAttemptID || run.ID != args.RunID {
		return nil, invalid("invalid_response", "the server returned a different repair run")
	}
	return &guardedRead{value: m.repairPatchView(ctx, run), check: func(ctx context.Context) error {
		return m.checkIncidentApp(ctx, args.App, app.ID)
	}}, nil
}

func (m *management) revalidateRepairPatch(ctx context.Context, args promotionRepairArgs) (any, error) {
	if !api.ValidDeploymentAttemptID(args.PromotionAttemptID) {
		return nil, invalid("invalid_argument", "provide the original promotion attempt")
	}
	if _, err := m.consentedApp(ctx, args.App, true); err != nil {
		return nil, err
	}
	run, err := m.client.RevalidatePromotionRepairPatch(ctx, args.App, args.PromotionAttemptID)
	if err != nil {
		return nil, err
	}
	if run.App != args.App || run.PromotionAttempt != args.PromotionAttemptID || !api.ValidDeploymentAttemptID(run.ID) {
		return nil, invalid("invalid_response", "the server returned a different repair validation")
	}
	return m.repairPatchView(ctx, run), nil
}

func (m *management) reviewRepairPatch(ctx context.Context, args repairPatchReview) (any, error) {
	if !api.ValidDeploymentAttemptID(args.PromotionAttemptID) || !api.ValidDeploymentAttemptID(args.RunID) ||
		(args.FixCommit != "" || args.Branch != "") &&
			(!api.ValidSourceConfigurationCommit(args.FixCommit) || !api.ValidGitHubPushBranch(args.Branch)) {
		return nil, invalid("invalid_argument", "provide the original attempt and verified run ID, plus the branch and full fix SHA if already pushed")
	}
	if _, err := m.consentedApp(ctx, args.App, true); err != nil {
		return nil, err
	}
	return m.client.SavePromotionRepairSubmission(ctx, args.App, args.PromotionAttemptID,
		api.RepairSubmissionReport{Branch: args.Branch, FixCommit: args.FixCommit, ValidationRunID: args.RunID})
}
