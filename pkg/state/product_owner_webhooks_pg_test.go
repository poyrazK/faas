//go:build !no_pg

// ADR-20261217075549: Postgres delivers Product Control events as memory does.
package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductOwnerWebhooksPostgres(t *testing.T) {
	state.ProductOwnerWebhooksContract(t, state.XNewPgStore(t))
}
