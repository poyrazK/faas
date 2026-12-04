//go:build !no_pg

package state_test

import "testing"

func TestProjectEnvironmentConfigVersionsPG(t *testing.T) {
	store, _ := pgStore(t)
	testProjectEnvironmentConfigVersions(t, store)
}
