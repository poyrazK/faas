//go:build !no_pg

package state_test

import "testing"

func TestEnvironmentChangesPG(t *testing.T) {
	store, _ := pgStore(t)
	testEnvironmentChanges(t, store)
}
