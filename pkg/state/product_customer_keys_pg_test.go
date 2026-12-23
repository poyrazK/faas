//go:build !no_pg

// ADR-20261216185411: Postgres keeps customer API keys as memory does.
package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductCustomerKeysPostgres(t *testing.T) {
	state.ProductCustomerKeysContract(t, state.XNewPgStore(t))
}
