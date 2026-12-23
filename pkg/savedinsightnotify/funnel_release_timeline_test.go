package savedinsightnotify

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

type funnelTimelineReader struct {
	Store
	events []api.ProjectReleaseActivation
	err    error
	limit  int
}

func (s *funnelTimelineReader) ListProjectReleaseActivationEvents(_ context.Context, _, _, _ string, _ cursor.Key, limit int) ([]api.ProjectReleaseActivation, error) {
	s.limit = limit
	return s.events, s.err
}

func TestFunnelReleaseTimelineCapture(t *testing.T) {
	from := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	until := from.Add(72 * time.Hour)
	comparison := api.InsightFunnelPeriodComparison{
		Previous: api.InsightFunnel{From: from},
		Current:  api.InsightFunnel{Until: until.Add(-24 * time.Hour), Window: "24h0m0s"},
	}
	si := state.SavedInsight{AccountID: "account", ProjectID: "project", EnvironmentSlug: "staging"}
	reader := &funnelTimelineReader{}
	runner := Runner{Store: reader, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for i := 1; i <= funnelAlertReleaseLimit+1; i++ {
		reader.events = append(reader.events, api.ProjectReleaseActivation{
			ID: uuid.NewString(), RecordedAt: until.Add(-time.Duration(i) * time.Minute),
		})
	}
	timeline := runner.captureFunnelReleaseTimeline(t.Context(), si, comparison)
	if timeline == nil || !timeline.Truncated || len(timeline.Activations) != funnelAlertReleaseLimit ||
		reader.limit != funnelAlertReleaseLimit+1 || timeline.Activations[0].ID != reader.events[funnelAlertReleaseLimit-1].ID ||
		timeline.Activations[funnelAlertReleaseLimit-1].ID != reader.events[0].ID {
		t.Fatalf("bounded timeline = %+v, lookup limit = %d", timeline, reader.limit)
	}
	reader.events = []api.ProjectReleaseActivation{{RecordedAt: from.Add(-time.Second)}}
	timeline = runner.captureFunnelReleaseTimeline(t.Context(), si, comparison)
	if timeline == nil || timeline.Activations == nil || len(timeline.Activations) != 0 || timeline.Truncated {
		t.Fatalf("empty timeline = %+v", timeline)
	}
	reader.err = errors.New("release history unavailable")
	if timeline := runner.captureFunnelReleaseTimeline(t.Context(), si, comparison); timeline != nil {
		t.Fatalf("release lookup failure produced a timeline: %+v", timeline)
	}
}
