package api

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// MCPServerStatusResponse is GET /v1/apps/{slug}/mcp-status
// (ADR-20261209184217 §4): the server's availability, error rate and
// latency, computed from its consumers' real calls.
type MCPServerStatusResponse struct {
	App         string    `json:"app"`
	GeneratedAt time.Time `json:"generated_at"`
	// Days is the window's length in UTC days, today to date included.
	Days int `json:"days"`
	// Window covers all of Days; ByDay lists each UTC day, oldest first.
	Window MCPServerStatusWindow   `json:"window"`
	ByDay  []MCPServerStatusWindow `json:"by_day"`
}

// MCPServerStatusWindow is the status of one span of time.
type MCPServerStatusWindow struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Calls counts every consumer call. Counted leaves out Refusals, the
	// calls the gateway refused (auth, limits, spend caps): the platform
	// working, not failing.
	Calls   int64 `json:"calls"`
	Counted int64 `json:"counted"`
	// AppErrors are 5xx responses the server returned; PlatformErrors are
	// calls that failed before the server began to answer.
	AppErrors      int64 `json:"app_errors"`
	PlatformErrors int64 `json:"platform_errors"`
	Refusals       int64 `json:"refusals"`
	// EnoughCalls is false below APIStatusMinDailyCalls counted calls per
	// day; the percentages are then too noisy to show.
	EnoughCalls bool `json:"enough_calls"`
	// MaintenanceHours counts the hours that overlap a readiness
	// maintenance window. Their calls are left out of availability, and
	// still count toward everything else.
	MaintenanceHours int `json:"maintenance_hours,omitempty"`
	// AvailabilityPercent = 100 × (1 − platform_errors / counted) over the
	// hours outside maintenance.
	AvailabilityPercent float64 `json:"availability_percent"`
	// ErrorPercent = 100 × (app_errors + platform_errors) / counted.
	ErrorPercent float64 `json:"error_percent"`
	// Latency of the calls the server answered, as the gateway saw it.
	P50MS        int `json:"p50_ms"`
	P95MS        int `json:"p95_ms"`
	LatencyMaxMS int `json:"latency_max_ms"`
}

// GetMCPServerStatus reads an app's server status over the last days UTC
// days, today included (0 = APIStatusDefaultDays).
func (c *Client) GetMCPServerStatus(ctx context.Context, slug string, days int) (MCPServerStatusResponse, error) {
	var out MCPServerStatusResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/mcp-status"
	if days > 0 {
		path += "?days=" + strconv.Itoa(days)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}
