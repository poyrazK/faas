package api

import "regexp"

var postgresMigrationWorkloadName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

func ValidPostgresMigrationWorkloadName(name string) bool {
	return postgresMigrationWorkloadName.MatchString(name)
}

// PostgresMigrationTrafficWorkload is the traffic verdict for a named case
// on its own disposable database. It contains no workload SQL.
type PostgresMigrationTrafficWorkload struct {
	Name            string                            `json:"name"`
	Status          string                            `json:"status"`
	Path            string                            `json:"path,omitempty"`
	Traffic         *PostgresMigrationTraffic         `json:"traffic,omitempty"`
	TrafficCoverage *PostgresMigrationTrafficCoverage `json:"traffic_coverage,omitempty"`
	Budget          *PostgresMigrationTrafficBudget   `json:"budget,omitempty"`
	ReplayArgs      []string                          `json:"replay_args,omitempty"`
}
