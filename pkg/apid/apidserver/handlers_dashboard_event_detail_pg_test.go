//go:build !no_pg

package apidserver_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDashboardEventDetailFromFailedEventsPostgres(t *testing.T) {
	env := apidserver.SetupPGHandler(t, api.PlanPro)
	server := *env.S()
	store := (*env.Store()).(*state.PgStore)
	testDashboardEventDetailFromFailedEvents(t, server.Handler(), store, *env.Acct(), *server.Sessions())
}

func TestDashboardEventRoutingRetryPostgres(t *testing.T) {
	env := apidserver.SetupPGHandler(t, api.PlanPro)
	server := *env.S()
	testDashboardEventRoutingRetry(t, server.Handler(), *env.Store(), *env.Acct(), *server.Sessions())
}

func TestDashboardEventFilterReasonsPostgres(t *testing.T) {
	env := apidserver.SetupPGHandler(t, api.PlanPro)
	server := *env.S()
	testDashboardEventFilterReasons(t, server.Handler(), *env.Store(), *env.Acct(), *server.Sessions())
}
