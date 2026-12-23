//go:build !no_pg

package state_test

// adr: 20261219113705

import "testing"

func TestPgProjectPendingMembersAreCopied(t *testing.T) {
	s, _, _ := pgWithPool(t)
	projectPendingMembersAreCopied(t, s)
}
