package api

import (
	"math"
	"time"
)

// RollbackLiveTraffic is a bounded summary. A breach records the route and
// both settled windows, without individual requests or customer metadata.
type RollbackLiveTraffic struct {
	Status          string     `json:"status"`
	MonitorRevision int64      `json:"monitor_revision"`
	VerifyLatency   bool       `json:"verify_latency,omitempty"`
	Reason          string     `json:"reason,omitempty"`
	RouteGeneration int64      `json:"route_generation,omitempty"`
	Deadline        *time.Time `json:"deadline,omitempty"`
	CheckedAt       *time.Time `json:"checked_at,omitempty"`
	ObserveAfter    *time.Time `json:"observe_after,omitempty"`
	WindowStart     *time.Time `json:"window_start,omitempty"`
	WindowEnd       *time.Time `json:"window_end,omitempty"`
	Method          string     `json:"method,omitempty"`
	Path            string     `json:"path,omitempty"`
	Max5xxRateBPS   *int64     `json:"max_5xx_rate_bps,omitempty"`
	Requests        []int64    `json:"requests,omitempty"`
	ServerErrors    []int64    `json:"server_errors,omitempty"`
	MaxP95MS        int64      `json:"max_p95_ms,omitempty"`
	P95LatencyMS    []float64  `json:"p95_latency_ms,omitempty"`
	LatencyRequests []int64    `json:"latency_requests,omitempty"`
}

// A successful latency check includes the route closest to its limit.
// Reject missing or inconsistent evidence even if a server says it passed.
func (g *RollbackLiveTraffic) passedLatency() bool {
	if !g.VerifyLatency {
		return true
	}
	if g.Method == "" || g.Path == "" || g.MaxP95MS <= 0 || g.MaxP95MS > RouteHealthMaxP95BudgetMS ||
		len(g.P95LatencyMS) != RouteHealthWindows || len(g.LatencyRequests) != RouteHealthWindows {
		return false
	}
	for i, p95 := range g.P95LatencyMS {
		if g.LatencyRequests[i] < RouteHealthMinLatencyRequests || math.IsNaN(p95) || p95 < 0 || p95 > float64(g.MaxP95MS) {
			return false
		}
	}
	return true
}

func (g *RollbackLiveTraffic) HasSettledWindows() bool {
	return g != nil && g.RouteGeneration > 0 && g.hasWindowEvidence()
}

func (g *RollbackLiveTraffic) hasWindowEvidence() bool {
	return g.hasWindowEvidenceFor(RouteHealthWindow)
}

func (g *RollbackLiveTraffic) hasWindowEvidenceFor(window time.Duration) bool {
	return g.MonitorRevision > 0 && g.Deadline != nil && g.CheckedAt != nil &&
		g.CheckedAt.Before(*g.Deadline) && g.ObserveAfter != nil && g.WindowStart != nil && g.WindowEnd != nil &&
		!g.WindowStart.Before(*g.ObserveAfter) && g.WindowEnd.Sub(*g.WindowStart) == RouteHealthWindows*window &&
		!g.WindowEnd.Add(RouteHealthIngestionLag).After(*g.CheckedAt)
}
