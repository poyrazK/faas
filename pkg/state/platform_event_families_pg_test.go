//go:build !no_pg

package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPlatformEventFamiliesPostgres(t *testing.T) {
	state.PlatformEventFamiliesContract(t, state.XNewPgStore(t))
}
