package managedpostgres

import "github.com/onebox-faas/faas/pkg/api"

// RecoveryAction builds the read-only follow-up for a recorded recovery verdict.
func RecoveryAction(db api.ManagedPostgresRecoveryItem, organization string) *api.ManagedPostgresRecoveryAction {
	if db.NextAction == "none" {
		return nil
	}
	action := &api.ManagedPostgresRecoveryAction{Code: db.NextAction, DatabaseID: db.DatabaseID}
	args := []string{"gregale"}
	if organization != "" {
		args = append(args, "--org", organization)
	}
	args = append(args, "postgres")
	switch {
	case db.Status == "blocked":
		args = append(args, "restore-drill-schedule", "status", db.DatabaseID)
	case (db.NextAction == "inspect_restore_drill_run" || db.NextAction == "wait_for_restore_drill") &&
		db.Evidence != nil && db.Evidence.LatestAttempt != nil:
		action.RunID = db.Evidence.LatestAttempt.RunID
		args = append(args, "restore-drill-status", db.DatabaseID, action.RunID)
	case db.NextAction == "plan_restore_drill":
		args = append(args, "restore-drill-plan", db.DatabaseID)
	case db.NextAction == "review_restore_configuration":
		args = append(args, "get", db.DatabaseID)
	default:
		args = append(args, "restore-drill-list", db.DatabaseID)
	}
	action.CommandArgs = append(args, "--json")
	return action
}
