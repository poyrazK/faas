//go:build !no_pg

package state_test

import "testing"

func TestPgEnvironmentTeardownPurgesSecretVersions(t *testing.T) {
	store, _ := pgStore(t)
	testEnvironmentTeardownPurgesSecretVersions(t, store)
}
