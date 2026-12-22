//go:build !no_pg

package state_test

// adr: 20261219113705

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgProjectPendingMembers(t *testing.T) {
	projectPendingMembers(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}
