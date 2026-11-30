//go:build !no_pg

package state_test

import "testing"

func TestProjectEnvironmentConfigExpectedVersionPG(t *testing.T) {
	store, _ := pgStore(t)
	testProjectEnvironmentConfigExpectedVersion(t, store)
}
