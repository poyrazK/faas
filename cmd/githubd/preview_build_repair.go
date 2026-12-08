package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/state"
)

func previewBuildRepairSummary(ctx context.Context, store *state.PgStore, dep state.Deployment, repo, head string, pr int) (string, error) {
	if dep.Status != state.DeployFailed || dep.CommitSHA != head || dep.PRNumber != pr ||
		(dep.ErrorCode != api.CodeBuildFailed && dep.ErrorCode != api.CodeDepInstallFailed) {
		return "", nil
	}
	var profile frameworkprofile.Profile
	if json.Unmarshal(dep.InferredProfile, &profile) != nil || profile.Version == "" {
		return "", nil //nolint:nilerr // A missing or malformed optional profile suppresses the repair suggestion.
	}
	switch strings.ToLower(strings.TrimSpace(profile.Framework)) {
	case "node", "express", "hono", "fastify", "nestjs":
	default:
		return "", nil
	}
	app, err := store.AppByID(ctx, dep.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if app.PreviewPrNumber != pr || app.Type != state.AppTypeApp {
		return "", nil
	}
	preview := api.AppResponse{ID: app.ID, Slug: app.Slug, PreviewOfSlug: app.PreviewOfSlug, PreviewPRNumber: pr}
	plan, err := previewrepro.ForDeployment(preview, repo, api.DeploymentResponse{
		ID: dep.ID, AppID: dep.AppID, Kind: string(dep.Kind), Scope: dep.Scope, Status: string(dep.Status), PRNumber: dep.PRNumber,
		CommitSHA: dep.CommitSHA, SourceURL: dep.SourceURL, SourceRoot: dep.SourceRoot, BuildID: dep.BuildID,
		Error: dep.Error, ErrorCode: dep.ErrorCode, ErrorRelevantLogs: dep.ErrorRelevantLogs,
		BuildPlan: &api.BuildPlan{Class: string(app.Type), Framework: "node", Version: profile.FrameworkVer},
	})
	if err != nil || plan.RecordedBuild == nil {
		return "", nil //nolint:nilerr // Publish the build check without a suggestion if there is no reproducible plan.
	}
	link := api.PreviewDeploymentReviewURL(githubd.PlatformDomain(), app.Slug, dep.ID)
	return fmt.Sprintf("\n\nPR #%d · `%s` · Build step `%s` exited %d. [Start repair](%s).",
		pr, app.PreviewOfSlug, plan.RecordedBuild.Step, plan.RecordedBuild.ExitCode, link), nil
}
