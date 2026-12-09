package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/comparisonabort"
)

func (m *management) readComparisonCanary(ctx context.Context, app, appID, comparison, previewURL string) (*comparisonabort.Rollout, string, error) {
	if previewURL == "" {
		draft, err := m.client.GetProductionReplayDraft(ctx, app, comparison)
		return comparisonabort.ReplayRollout(draft, app, appID, comparison), comparison, err
	}
	saved, err := m.client.GetPreviewRouteComparison(ctx, previewURL, []string{appID})
	if err != nil {
		return nil, "", err
	}
	rollout := comparisonabort.SavedPreview(saved, app, appID)
	if rollout == nil {
		return nil, "", invalid("rollout_unavailable", "the saved preview comparison has no exact balanced rollout for this app")
	}
	return rollout, saved.Production.CheckID, nil
}

func savedPreviewRolloutReference(link string) savedPlanReference {
	return savedPlanReference{Tool: getPreviewRouteComparisonTool, Arguments: previewRouteComparisonArgs{URL: link}}
}

func comparisonControlLookup(p *releasePlan, comparison string) savedPlanReference {
	if p.PreviewRolloutURL != "" {
		return savedPreviewRolloutReference(p.PreviewRolloutURL)
	}
	return savedPlanReference{Tool: getComparisonDraftTool, Arguments: productionComparisonRepairArgs{App: p.App, ComparisonID: comparison}}
}
