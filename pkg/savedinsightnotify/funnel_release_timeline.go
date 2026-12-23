package savedinsightnotify

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store a bounded timeline even in environments with frequent releases.
const funnelAlertReleaseLimit = 50

type funnelReleaseActivationReader interface {
	ListProjectReleaseActivationEvents(ctx context.Context, accountID, projectID, environment string, before cursor.Key, limit int) ([]api.ProjectReleaseActivation, error)
}

func (r *Runner) captureFunnelReleaseTimeline(ctx context.Context, si state.SavedInsight, comparison api.InsightFunnelPeriodComparison) *api.FunnelAlertReleaseTimeline {
	reader, ok := r.Store.(funnelReleaseActivationReader)
	if !ok || si.AccountID == "" || si.ProjectID == "" || si.EnvironmentSlug == "" {
		return nil
	}
	window, err := time.ParseDuration(comparison.Current.Window)
	if err != nil {
		return nil
	}
	from := comparison.Previous.From
	until := comparison.Current.Until.Add(window)
	ctx, cancel := context.WithTimeout(ctx, api.SavedInsightReleaseTimelineTimeout)
	defer cancel()
	// The lowest UUID makes this cursor exclusive of the entire final instant.
	before := cursor.Key{CreatedAt: until, ID: uuid.Nil.String()}
	events, err := reader.ListProjectReleaseActivationEvents(ctx, si.AccountID, si.ProjectID, si.EnvironmentSlug, before, funnelAlertReleaseLimit+1)
	if err != nil {
		r.log().Warn("saved insights: capture funnel release timeline", "insight", si.ID, "err", err)
		return nil
	}

	activations := make([]api.ProjectReleaseActivation, 0, len(events))
	for _, event := range events {
		if !event.RecordedAt.Before(from) && event.RecordedAt.Before(until) {
			activations = append(activations, event)
		}
	}
	truncated := len(activations) > funnelAlertReleaseLimit
	activations = activations[:min(len(activations), funnelAlertReleaseLimit)]
	slices.Reverse(activations)
	return &api.FunnelAlertReleaseTimeline{From: from, Until: until, Activations: activations, Truncated: truncated}
}
