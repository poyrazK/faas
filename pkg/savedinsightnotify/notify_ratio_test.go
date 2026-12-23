package savedinsightnotify

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestEventRatioNotificationUsesPercentages(t *testing.T) {
	value := 0.25
	insight := state.SavedInsight{
		Kind: api.SavedInsightKindEvents, RangeDays: 7, EnvironmentSlug: "staging",
		Query:           json.RawMessage(`{"event":"export_failed","trend":{"metric":"event_ratio","comparison_event":"export_attempted"}}`),
		AlertComparison: "gt", AlertThreshold: 0.1,
	}
	message := (&Runner{}).message(insight, alertchannels.EventFire, &value, time.Now())
	if !strings.Contains(message.Summary, "event ratio is 25.0%, above 10.0%") || message.Observed != value || message.Threshold != insight.AlertThreshold {
		t.Fatalf("message = %+v", message)
	}
}
