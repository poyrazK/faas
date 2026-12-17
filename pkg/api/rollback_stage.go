package api

import "time"

const (
	RollbackExtendedTrafficWindowSeconds = 180
	RollbackTrafficStageTimeout          = 5 * time.Minute
	RollbackExtendedTrafficStageTimeout  = 9 * time.Minute
)

// ValidRollbackTrafficWindow identifies the optional guarded fallback.
func ValidRollbackTrafficWindow(seconds int32, progressive, guard bool) bool {
	return seconds == 0 || seconds == RollbackExtendedTrafficWindowSeconds && progressive && guard
}

// RollbackStage records one partial split. The final 100% cutover uses the
// operation's ordinary production verification and gateway acknowledgement.
type RollbackStage struct {
	TrafficPercent  int                      `json:"traffic_percent"`
	StartedAt       time.Time                `json:"started_at"`
	HealthySince    *time.Time               `json:"healthy_since,omitempty"`
	LastHealthyAt   *time.Time               `json:"last_healthy_at,omitempty"`
	Successes       int                      `json:"successes"`
	Traffic         RollbackLiveTraffic      `json:"traffic"`
	Routing         *RollbackRouting         `json:"routing,omitempty"`
	Comparison      *RollbackStageComparison `json:"comparison,omitempty"`
	RegressionGuard *RollbackRegressionGuard `json:"regression_guard,omitempty"`
	RestoredAt      *time.Time               `json:"restored_at,omitempty"`
}

// RollbackRegressionGuard is a decision on the settled windows for one split.
type RollbackRegressionGuard struct {
	Status          string     `json:"status"`
	Reason          string     `json:"reason,omitempty"`
	Method          string     `json:"method,omitempty"`
	Path            string     `json:"path,omitempty"`
	Metric          string     `json:"metric,omitempty"`
	RouteGeneration int64      `json:"route_generation,omitempty"`
	ObserveAfter    *time.Time `json:"observe_after,omitempty"`
	WindowStart     *time.Time `json:"window_start,omitempty"`
	WindowEnd       *time.Time `json:"window_end,omitempty"`
}

func (g *RollbackRegressionGuard) MatchesRouting(r *RollbackRouting) bool {
	return g != nil && r.Confirmed() && g.RouteGeneration == r.Generation &&
		g.ObserveAfter != nil && g.ObserveAfter.Equal(*r.AppliedAt)
}

func (s RollbackStage) PassedRegressionGuard() bool {
	g := s.RegressionGuard
	if !g.MatchesRouting(s.Routing) || g.Status != "passed" {
		return false
	}
	if g.WindowStart == nil && g.WindowEnd == nil {
		return s.TrafficWindowDuration() == RouteHealthWindow
	}
	return g.WindowStart != nil && g.WindowEnd != nil && s.Traffic.WindowStart != nil && s.Traffic.WindowEnd != nil &&
		g.WindowStart.Equal(*s.Traffic.WindowStart) && g.WindowEnd.Equal(*s.Traffic.WindowEnd)
}

// TrafficWindowDuration is the length of each of the two observed windows.
func (s RollbackStage) TrafficWindowDuration() time.Duration {
	if s.Traffic.WindowStart == nil || s.Traffic.WindowEnd == nil {
		return 0
	}
	return s.Traffic.WindowEnd.Sub(*s.Traffic.WindowStart) / RouteHealthWindows
}

func (s RollbackStage) TimeoutCode() string {
	if !s.Routing.Confirmed() {
		return "rollback_stage_gateway_timeout"
	}
	if s.Traffic.Status == "passed" && s.RegressionGuard != nil && !s.PassedRegressionGuard() {
		return "rollback_stage_regression_timeout"
	}
	return "rollback_stage_timeout"
}

func (r RollbackOperation) ActiveRollbackStage() *RollbackStage {
	if !r.Progressive || len(r.Stages) == 0 || r.Status != "ready" && r.Status != "blocked" {
		return nil
	}
	return &r.Stages[len(r.Stages)-1]
}

// ValidStageProbes requires attributed responses for every pinned path,
// collected during this stage and after the previous recorded round.
func (r RollbackOperation) ValidStageProbes(probes []DatabaseSwitchProbe, now time.Time) bool {
	s := r.ActiveRollbackStage()
	if s == nil {
		return false
	}
	start := maxTime(s.StartedAt, now.Add(-RollbackPreparedEvidenceWindow))
	if s.Routing != nil {
		if !s.Routing.Confirmed() {
			return false
		}
		start = maxTime(start, *s.Routing.AppliedAt)
	}
	if s.LastHealthyAt != nil {
		start = maxTime(start, s.LastHealthyAt.Add(time.Nanosecond))
	}
	return r.verifiedRollbackPaths(probes, start, now)
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (s RollbackStage) Passed(policy DatabaseSwitchHealthPolicy, revision int64) bool {
	return s.passedInWindows(policy, revision, RouteHealthWindow)
}

func (s RollbackStage) passedInWindows(policy DatabaseSwitchHealthPolicy, revision int64, window time.Duration) bool {
	g := &s.Traffic
	anchor := s.StartedAt
	if route := s.Routing; route != nil {
		if !route.Confirmed() || route.AppliedAt.Before(anchor) || g.RouteGeneration != route.Generation {
			return false
		}
		anchor = *route.AppliedAt
	}
	return s.RestoredAt == nil && s.HealthySince != nil && s.LastHealthyAt != nil &&
		!s.HealthySince.Before(anchor) && s.Successes >= policy.ConsecutiveSuccesses &&
		s.LastHealthyAt.Sub(*s.HealthySince) >= time.Duration(policy.StabilizeSeconds)*time.Second &&
		g.Status == "passed" && g.MonitorRevision == revision && g.hasWindowEvidenceFor(window) &&
		g.ObserveAfter.Equal(anchor) && g.VerifyLatency && g.passedLatency() &&
		!s.LastHealthyAt.After(*g.CheckedAt) && g.CheckedAt.Sub(*s.LastHealthyAt) <= 30*time.Second
}

// PassedRollbackStage accepts an extended proof only for a pinned guarded split.
func (r RollbackOperation) PassedRollbackStage(s RollbackStage) bool {
	if r.Verification == nil || r.LiveTraffic == nil ||
		!ValidRollbackTrafficWindow(r.TrafficWindowSeconds, r.Progressive, r.GuardRegressions) {
		return false
	}
	window := RouteHealthWindow
	if r.TrafficWindowSeconds != 0 && s.TrafficWindowDuration() == time.Duration(r.TrafficWindowSeconds)*time.Second {
		window = time.Duration(r.TrafficWindowSeconds) * time.Second
	}
	return s.passedInWindows(r.Verification.Policy, r.LiveTraffic.MonitorRevision, window) &&
		(!r.GuardRegressions || s.PassedRegressionGuard())
}

// PassedRollbackStages rejects missing, reordered or reused stage evidence.
func (r RollbackOperation) PassedRollbackStages() bool {
	if !r.Progressive || len(r.Stages) != 2 || r.LiveTraffic == nil || !r.LiveTraffic.VerifyLatency ||
		r.Verification == nil || !r.PassedPreCutover() || r.CompletedAt == nil {
		return false
	}
	prev := r.PreCutoverHealth.CheckedAt
	var generation int64
	for i, percent := range []int{10, 50} {
		s := r.Stages[i]
		if s.TrafficPercent != percent || s.StartedAt.Before(*prev) || !r.PassedRollbackStage(s) {
			return false
		}
		if s.Routing != nil {
			if s.Routing.Generation <= generation {
				return false
			}
			generation = s.Routing.Generation
		} else if generation != 0 {
			return false
		}
		prev = s.Traffic.CheckedAt
	}
	return !r.CompletedAt.Before(*prev) && (r.LiveTraffic.RouteGeneration == 0 || r.LiveTraffic.RouteGeneration > generation)
}
