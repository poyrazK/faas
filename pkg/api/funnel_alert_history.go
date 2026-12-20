package api

import "time"

const (
	FunnelAlertFired     = "fired"
	FunnelAlertRecovered = "recovered"
)

// FunnelAlertHistoryEntry identifies a transition of a saved funnel regression alert.
type FunnelAlertHistoryEntry struct {
	ID         string    `json:"id"`
	OccurredAt time.Time `json:"occurred_at"`
	Transition string    `json:"transition"`
	Drop       float64   `json:"drop"`
}

// FunnelAlertSnapshot is the comparison and rule evaluated at a transition.
type FunnelAlertSnapshot struct {
	FunnelAlertHistoryEntry
	ReportName      string                        `json:"report_name"`
	Alert           SavedInsightAlert             `json:"alert"`
	Funnel          InsightFunnelRequest          `json:"funnel"`
	Comparison      InsightFunnelPeriodComparison `json:"comparison"`
	ReleaseTimeline *FunnelAlertReleaseTimeline   `json:"release_timeline,omitempty"`
}

// FunnelAlertReleaseTimeline records release changes from the start of the
// earlier entry period through the end of the latest conversion window.
type FunnelAlertReleaseTimeline struct {
	From        time.Time                  `json:"from"`
	Until       time.Time                  `json:"until"`
	Activations []ProjectReleaseActivation `json:"activations"`
	Truncated   bool                       `json:"truncated"`
}

type FunnelAlertHistoryPage struct {
	Entries    []FunnelAlertHistoryEntry `json:"entries"`
	NextCursor string                    `json:"next_cursor,omitempty"`
}
