package api

// PostgresMigrationTrafficSetup describes workload activation for a verified
// commit pair. Measurement is included for hosted PR status when enabled.
type PostgresMigrationTrafficSetup struct {
	Status      string                               `json:"status"`
	Code        string                               `json:"code"`
	Path        string                               `json:"path,omitempty"`
	Revision    string                               `json:"revision,omitempty"`
	NextAction  string                               `json:"next_action"`
	Coverage    string                               `json:"coverage,omitempty"`
	Workloads   []string                             `json:"workloads,omitempty"`
	Measurement *PostgresMigrationTrafficMeasurement `json:"measurement,omitempty"`
}

type PostgresMigrationTrafficMeasurement struct {
	Status     string `json:"status"`
	Code       string `json:"code"`
	NextAction string `json:"next_action"`
}

const (
	PostgresMigrationTrafficSetupEnabled          = "enabled"
	PostgresMigrationTrafficSetupPendingBaseMerge = "pending_base_merge"
	PostgresMigrationTrafficSetupDisabled         = "disabled"
	PostgresMigrationTrafficSetupInvalid          = "invalid"
	PostgresMigrationTrafficSetupChecking         = "checking"
	PostgresMigrationTrafficSetupUnavailable      = "unavailable"
	PostgresMigrationTrafficWaitingForRehearsal   = "waiting_for_rehearsal"
)

// PostgresMigrationTrafficSetupAction provides consistent guidance across
// preflight, hosted status, and the GitHub check.
func PostgresMigrationTrafficSetupAction(status, code string) string {
	switch status {
	case PostgresMigrationTrafficSetupEnabled:
		return "For a PR that adds a migration, read traffic evidence with gregale postgres migration status --app SLUG --pr NUMBER after the hosted rehearsal."
	case PostgresMigrationTrafficSetupPendingBaseMerge:
		return "Merge the workload into the linked production branch to enable traffic measurements on later migration PRs."
	case PostgresMigrationTrafficSetupDisabled:
		return "Preview workload setup with gregale postgres migration init --app SLUG --root DIR --traffic-read-file read.sql --traffic-write-file write.sql --dry-run."
	case PostgresMigrationTrafficSetupInvalid:
		switch code {
		case "invalid_rehearsal_file":
			return "Commit one nonempty regular file at this path."
		case "rehearsal_source_too_large":
			return "Keep the rehearsal inputs for this revision within 256 KiB."
		default:
			return "Use a JSON object within 16 KiB with a read_sql and write_sql pair, or up to two uniquely named workloads with one pair each."
		}
	case PostgresMigrationTrafficSetupChecking:
		return "Wait for Gregale to read the workload configuration for this pull request."
	case PostgresMigrationTrafficSetupUnavailable:
		return "Run gregale postgres migration preflight with the reported commits to check the workload locally."
	default:
		return ""
	}
}

func PostgresMigrationTrafficMeasurementAction(status, code string) string {
	switch status {
	case PostgresMigrationTrafficWaitingForRehearsal:
		if code == "rehearsal_migration_binding_required" {
			return "Attach a ready migration binding in the app's default environment, then check PR status again."
		}
		return "Wait for the current rehearsal, then check PR status again."
	case PostgresMigrationTrafficMeasured:
		return "Review the baseline and during-migration results for the selected SQL file."
	case PostgresMigrationTrafficNotMeasured:
		switch code {
		case "no_new_migrations":
			return "Open a pull request that adds a SQL migration to collect traffic evidence."
		case "baseline_failed":
			return "Check the workload queries and seed rows so both baseline statements complete."
		case "no_observed_overlap":
			return "Review the selected migration file and choose a workload that overlaps its execution."
		default:
			return "Review the reason code and rehearsal status before collecting traffic evidence again."
		}
	case PostgresMigrationTrafficSetupUnavailable:
		return "Review the retained rehearsal status and check traffic evidence on the next attempt."
	default:
		return ""
	}
}
