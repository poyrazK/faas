package api

// EdgeWAFPlanLimits is one app's share of a gateway's WAF worker time under
// its plan's kind='waf' rules, in milliseconds (ADR-831 amendment 31). A rule
// past its share lets requests through unchecked, counted as skipped or
// sampled out.
type EdgeWAFPlanLimits struct {
	// InlineMsPerSecond and InlineMsBurst bound warn and block checks on
	// the request path.
	InlineMsPerSecond int
	InlineMsBurst     int
	// SampledMsPerSecond and SampledMsBurst bound checks off the request
	// path, which share EdgeWAFWorkers workers.
	SampledMsPerSecond int
	SampledMsBurst     int
	// MaxParanoiaLevel is the highest CRS paranoia level a rule may use.
	// Level 2 costs about twice level 1.
	MaxParanoiaLevel int
}

// Measured on 4 processors with 4 paying apps, 130 quiet apps and a flood
// (TestMixedPlanLoad, ADR-831 amendment 31): with the full budget for every
// app, 40 flooding apps made paying apps lose 84% of their sampled checks;
// with the Free budget, none. Hobby's holds against 10 flooding apps, not 40.
var (
	edgeWAFFreeLimits = EdgeWAFPlanLimits{
		InlineMsPerSecond: 25, InlineMsBurst: 250,
		SampledMsPerSecond: 20, SampledMsBurst: 250,
		MaxParanoiaLevel: 1,
	}
	edgeWAFHobbyLimits = EdgeWAFPlanLimits{
		InlineMsPerSecond: 100, InlineMsBurst: 500,
		SampledMsPerSecond: 80, SampledMsBurst: 500,
		MaxParanoiaLevel: 1,
	}
	edgeWAFFullLimits = EdgeWAFPlanLimits{
		InlineMsPerSecond: EdgeWAFInlineMsPerAppPerSecond, InlineMsBurst: EdgeWAFInlineMsPerAppBurst,
		SampledMsPerSecond: EdgeWAFWorkerMsPerAppPerSecond, SampledMsBurst: EdgeWAFWorkerMsPerAppBurst,
		MaxParanoiaLevel: MaxEdgeWAFParanoiaLevel,
	}
)

// EdgeWAFLimitsFor is plan's WAF budget. An unknown plan gets the full one:
// a gateway that cannot tell a plan must not switch off a paying app's checks.
func EdgeWAFLimitsFor(plan Plan) EdgeWAFPlanLimits {
	if limits, ok := LimitsFor(plan); ok {
		return limits.EdgeWAF
	}
	return edgeWAFFullLimits
}
