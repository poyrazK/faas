package mcpmanagement

import (
	"context"
	"maps"
	"net/url"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentrebuild"
)

const openReleaseTool = "gregale_open_release"

type openReleaseArgs struct {
	URL       string `json:"url,omitempty" jsonschema:"Gregale release or GitHub PR URL"`
	RebuildID string `json:"rebuild_id,omitempty" jsonschema:"Choose a saved rebuild"`
	api.PreviewReleaseSelector
	api.PreviewBuildLogCursor
}

func (m *management) openRelease(ctx context.Context, args openReleaseArgs) (any, error) {
	q := args.PreviewReleaseSelector
	byCommit := q != (api.PreviewReleaseSelector{})
	logs := args.PreviewBuildLogCursor
	if logs != (api.PreviewBuildLogCursor{}) && (!logs.Valid() || args.RebuildID != "" || byCommit && q.DeploymentID == "") {
		return nil, invalid("invalid_argument", "build log pages require an exact preview and build_id with after_seq")
	}
	if byCommit && (args.URL != "" || args.RebuildID != "" || !q.Valid()) || !byCommit && args.URL == "" {
		return nil, invalid("invalid_argument", "provide a release URL or a GitHub repo and full commit_sha")
	}
	appIDs, narrowed, err := m.releaseOpenAppIDs(ctx)
	if err != nil {
		return nil, err
	}
	if byCommit {
		return m.openPreviewCommit(ctx, q, appIDs, narrowed, logs)
	}
	if narrowed && len(appIDs) == 0 {
		return deploymentrebuild.OpenLookup(api.ReleaseRebuildLookup{Choices: []api.ReleaseRebuildChoice{}}), nil
	}
	result, err := m.client.ResolveReleaseRebuildWithBuildLogs(ctx, args.URL, args.RebuildID, appIDs, logs)
	if err != nil {
		return nil, err
	}
	if preview := result.Preview; preview != nil {
		if !preview.Valid() || args.RebuildID != "" {
			return nil, invalid("invalid_response", "could not confirm the exact preview")
		}
		out := struct {
			deploymentrebuild.OpenResult
			BuildLogsNext   *savedPlanReference `json:"build_logs_next,omitempty"`
			DiagnoseFailure *savedPlanReference `json:"diagnose_failure,omitempty"`
			InspectPreview  *savedPlanReference `json:"inspect_preview,omitempty"`
			VerifyRoute     string              `json:"verify_route_tool,omitempty"`
		}{OpenResult: deploymentrebuild.OpenLookup(result)}
		out.BuildLogsNext, err = previewBuildLogsNext(preview, openReleaseArgs{URL: result.SourceURL}, logs)
		if err != nil {
			return nil, err
		}
		out.InspectPreview, out.VerifyRoute = m.previewOpenActions(ctx, preview, result.SourceURL)
		out.DiagnoseFailure = m.previewOpenFailureAction(ctx, preview)
		return &guardedRead{value: out, check: func(ctx context.Context) error {
			return m.checkPreviewOpenApp(ctx, preview.ParentApp, preview.ParentAppID)
		}}, nil
	}
	if len(result.Choices) == 1 && !result.More {
		choice := result.Choices[0]
		return m.readDeploymentRebuild(ctx, deploymentRebuildReceiptArgs{
			App: choice.App, DeploymentID: choice.OriginalDeploymentID, RebuildID: choice.RebuildID,
		}, &choice)
	}
	return &guardedRead{value: deploymentrebuild.OpenLookup(result), check: func(ctx context.Context) error {
		for _, choice := range result.Choices {
			id, err := m.authorizeExactDefaultDeployment(ctx, choice.App, choice.OriginalDeploymentID, false)
			if err != nil {
				return err
			}
			if id != choice.AppID {
				return invalid("app_access_denied", "the app changed during the release lookup")
			}
		}
		return nil
	}}, nil
}

func (m *management) openPreviewCommit(ctx context.Context, q api.PreviewReleaseSelector, appIDs []string, narrowed bool, logs api.PreviewBuildLogCursor) (any, error) {
	q.Repository = api.NormalizePreviewReleaseRepository(q.Repository)
	result := api.PreviewReleaseLookup{Status: api.PreviewReleaseWaiting, Repository: q.Repository, CommitSHA: q.CommitSHA}
	if q.DeploymentID != "" {
		result.Status = api.PreviewReleaseNotFound
	}
	if !narrowed || len(appIDs) != 0 {
		var err error
		result, err = m.client.ResolvePreviewReleaseWithBuildLogs(ctx, q, appIDs, logs)
		if err != nil {
			return nil, err
		}
		if !result.Matches(q) {
			return nil, invalid("invalid_response", "the release does not match the requested preview commit")
		}
	}
	out := struct {
		api.PreviewReleaseLookup
		NextAction      string              `json:"next_action,omitempty"`
		Next            *savedPlanReference `json:"next,omitempty"`
		BuildLogsNext   *savedPlanReference `json:"build_logs_next,omitempty"`
		DiagnoseFailure *savedPlanReference `json:"diagnose_failure,omitempty"`
		InspectPreview  *savedPlanReference `json:"inspect_preview,omitempty"`
		VerifyRoute     string              `json:"verify_route_tool,omitempty"`
	}{PreviewReleaseLookup: result}
	if p := result.Preview; p != nil {
		var err error
		q.App, q.DeploymentID = p.ParentApp, p.DeploymentID
		next := openReleaseArgs{URL: result.SourceURL}
		if p.PRHeadSHA != "" {
			next = openReleaseArgs{PreviewReleaseSelector: q}
		}
		out.BuildLogsNext, err = previewBuildLogsNext(p, next, logs)
		if err != nil {
			return nil, err
		}
		out.InspectPreview, out.VerifyRoute = m.previewOpenActions(ctx, p, result.SourceURL)
		out.DiagnoseFailure = m.previewOpenFailureAction(ctx, p)
		if p.PRNumber == 0 {
			switch {
			case p.Status == "failed":
				out.NextAction = "Read the build logs from this release and review a new commit after fixing the build."
			case p.Status == "live" && (p.Verification == nil || !p.Verification.Verified):
				out.NextAction = "Resume the first-preview operation to check the response from this deployment."
			}
		}
	}
	if result.Status == api.PreviewReleaseWaiting {
		out.NextAction = "Check again after the build is queued. For a first preview, resume its operation to see any quota or configuration block."
	}
	if result.Status == api.PreviewReleaseWaiting || result.Status == api.PreviewReleaseFound {
		out.Next = &savedPlanReference{Tool: openReleaseTool, Arguments: q}
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		if p := result.Preview; p != nil {
			return m.checkPreviewOpenApp(ctx, p.ParentApp, p.ParentAppID)
		}
		for _, choice := range result.Choices {
			if err := m.checkPreviewOpenApp(ctx, choice.App, choice.AppID); err != nil {
				return err
			}
		}
		return nil
	}}, nil
}

func (m *management) previewOpenFailureAction(ctx context.Context, p *api.ReleasePreview) *savedPlanReference {
	if p.FailureRequest == nil {
		return nil
	}
	if !m.requestReadAllowed(p.ParentApp, p.ParentAppID) || !m.toolListedForContext(ctx, previewRequestEvidenceTool) {
		p.FailureRequest = nil
		return nil
	}
	return &savedPlanReference{Tool: previewRequestEvidenceTool, Arguments: *p.FailureRequest}
}

func previewBuildLogsNext(p *api.ReleasePreview, next openReleaseArgs, logs api.PreviewBuildLogCursor) (*savedPlanReference, error) {
	if logs == (api.PreviewBuildLogCursor{}) {
		if p.BuildID == "" {
			return nil, nil
		}
		logs = api.PreviewBuildLogCursor{BuildID: p.BuildID, AfterSeq: "0"}
	} else {
		if p.BuildLogPage == nil {
			p.BuildLogs = nil
			p.BuildLogPage = &api.PreviewBuildLogPage{BuildID: logs.BuildID, Status: api.PreviewBuildLogsUnavailable,
				AfterSeq: logs.AfterSeq, NextAfterSeq: logs.AfterSeq, Lines: []api.PreviewBuildLogLine{}}
		}
		page := p.BuildLogPage
		if !p.MatchesBuildLogCursor(logs) {
			return nil, invalid("invalid_response", "the build log page does not match the requested cursor")
		}
		if page.Status != api.PreviewBuildLogsAvailable {
			return nil, nil
		}
		logs.AfterSeq = page.NextAfterSeq
	}
	next.PreviewBuildLogCursor = logs
	return &savedPlanReference{Tool: openReleaseTool, Arguments: next}, nil
}

func (m *management) checkPreviewOpenApp(ctx context.Context, app, id string) error {
	parent, err := m.consentedApp(ctx, app, false)
	if err == nil && parent.ID != id {
		return invalid("app_access_denied", "the preview parent changed during the release read")
	}
	return err
}

func (m *management) previewOpenActions(ctx context.Context, p *api.ReleasePreview, link string) (*savedPlanReference, string) {
	var inspect *savedPlanReference
	var route string
	if p.PRNumber == 0 {
		return nil, ""
	}
	grant := m.previewRequestGrant()
	if p.Status == "live" && p.Readiness != api.PreviewReadinessSuperseded && (m.opts.AllowWrites || grant) && m.defaultAccess(!grant) == nil &&
		m.toolListedForContext(ctx, previewInspectionTool) {
		if p.PRHeadSHA != "" {
			if source, err := url.Parse(link); err == nil {
				link = api.PreviewVerificationReviewURL(source.Host, p.PreviewApp, p.DeploymentID, p.PRHeadSHA)
			}
		}
		if link != "" {
			inspect = &savedPlanReference{Tool: previewInspectionTool, Arguments: previewInspectionArgs{URL: link}}
		}
	}
	if m.opts.AllowWrites && m.defaultAccess(true) == nil && m.toolListedForContext(ctx, verifyPreviewRouteTool) &&
		m.requestReadAllowed(p.ParentApp, p.ParentAppID) {
		route = verifyPreviewRouteTool
	}
	return inspect, route
}

func (m *management) releaseOpenAppIDs(ctx context.Context) ([]string, bool, error) {
	if m.opts.AllowedApps != nil {
		return slices.Sorted(maps.Values(m.opts.AllowedApps)), true, nil
	}
	if m.opts.Org == "" {
		return nil, false, nil
	}
	apps, err := m.selectedApps(ctx, "")
	if err != nil {
		return nil, true, err
	}
	ids := make([]string, 0, len(apps))
	for _, app := range apps {
		ids = append(ids, app.ID)
	}
	return ids, true, nil
}
