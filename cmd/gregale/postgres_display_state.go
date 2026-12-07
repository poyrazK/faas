package main

import "github.com/onebox-faas/faas/pkg/api"

// postgresDisplayState names a database's state for people. A customer
// delete keeps the database recoverable for days, and the raw "deleting"
// read as a stuck delete for that whole time (prod hunt r95). JSON output
// keeps the raw state.
func postgresDisplayState(database api.ManagedPostgresDatabase) string {
	if database.State == "deleting" && database.RestorableUntil != "" {
		return "deleted (recoverable)"
	}
	return database.State
}
