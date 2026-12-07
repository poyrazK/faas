//go:build !no_pg

package state_test

import "testing"

func TestPgConfigRestoreRecreatesRemovedSecret(t *testing.T) {
	store, _ := pgStore(t)
	testConfigRestoreRecreatesRemovedSecret(t, store)
}
