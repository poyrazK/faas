package api

const (
	PostgresMigrationTrafficAllFlagged          = "all_flagged"
	PostgresMigrationTrafficAnalysisTruncated   = "traffic_analysis_truncated"
	PostgresMigrationTrafficAnalysisUnavailable = "traffic_analysis_unavailable"
	PostgresMigrationTrafficProbeLimitReached   = "traffic_probe_limit_reached"
)

// PostgresMigrationTrafficCoverage describes the required files and their
// evidence for a workload whose base revision opts into per-file coverage.
type PostgresMigrationTrafficCoverage struct {
	Mode         string                         `json:"mode"`
	ProbeLimit   int                            `json:"probe_limit"`
	AnalysisCode string                         `json:"analysis_code,omitempty"`
	Files        []PostgresMigrationTrafficFile `json:"files"`
}

type PostgresMigrationTrafficFile struct {
	Path    string                          `json:"path"`
	Status  string                          `json:"status"`
	Code    string                          `json:"code"`
	Traffic *PostgresMigrationTraffic       `json:"traffic,omitempty"`
	Budget  *PostgresMigrationTrafficBudget `json:"budget,omitempty"`
}
