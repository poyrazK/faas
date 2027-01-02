package apidserver_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Revoking a key on the account page of an account awaiting deletion reloaded
// the page and left the key valid.
func TestDashboardRecoveryRouteRevokesKeysWhileDeleting(t *testing.T) {
	for _, tc := range []struct {
		status       state.AccountStatus
		method, path string
		want         bool
	}{
		{state.AccountDeletedPending, "POST", "/dashboard/account/keys/key-1/delete", true},
		{state.AccountDeletedPending, "GET", "/dashboard/account/keys/key-1/delete", false},
		{state.AccountDeletedPending, "POST", "/dashboard/account/keys/key-1/rotate", false},
		{state.AccountDeletedPending, "POST", "/dashboard/account/keys//delete", false},
		{state.AccountDeletedPending, "POST", "/dashboard/account/keys/a/b/delete", false},
		{state.AccountSuspended, "POST", "/dashboard/account/keys/key-1/delete", false},
		{state.AccountDeletedPending, "POST", "/dashboard/account/restore", true},
	} {
		if got := apidserver.DashboardRecoveryRoute(state.Account{Status: tc.status}, tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s %s = %v, want %v", tc.status, tc.method, tc.path, got, tc.want)
		}
	}
}
