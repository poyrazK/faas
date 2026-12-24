//go:build !no_pg

package state_test

// adr: 20261223170000

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgProjectReleaseStart(t *testing.T) {
	projectReleaseStart(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}
