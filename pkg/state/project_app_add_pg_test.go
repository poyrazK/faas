//go:build !no_pg

package state_test

// adr: 20261219113705

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgAddAppToProject(t *testing.T) {
	addAppToProject(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}

func TestPgStopAppScope(t *testing.T) {
	stopAppScope(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}

func TestPgProjectPendingMembers(t *testing.T) {
	projectPendingMembers(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}
