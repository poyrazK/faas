package apidserver_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prod hunt 2026-12-05: an apps:read key read every value `gregale redis
// exec` wrote (the arguments) or read (the reply) from the bound app's task
// list. Only a caller that may run exec itself sees them now.
func TestRedactRedisTaskForReader(t *testing.T) {
	acct := state.Account{ID: "acct"}
	readKey := &state.APIKey{ID: "read", Scopes: []string{api.ScopeAppsRead}}
	deployKey := &state.APIKey{ID: "deploy", Scopes: []string{api.ScopeAppsRead, api.ScopeDeployWrite}}
	task := func() api.AppTaskResponse {
		return api.AppTaskResponse{
			Command:    api.ManagedValkeyCLICommand("sessions", []string{"set", "token", "s3cr3t"}),
			StdoutTail: "OK\n", StderrTail: "warn s3cr3t",
			Failure: &api.AppTaskFailure{Code: "redis_error", Message: "WRONGTYPE s3cr3t"},
		}
	}
	tests := []struct {
		name     string
		key      *state.APIKey
		redacted bool
	}{
		{name: "apps:read key", key: readKey, redacted: true},
		{name: "deploy:write key", key: deployKey},
		{name: "dashboard session", key: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/v1/apps/web/tasks", nil)
			r = r.WithContext(authmw.WithPrincipal(r.Context(), acct, tt.key, nil))
			got := task()
			apidserver.RedactRedisTaskForReader(r, &got)
			if !tt.redacted {
				if want := task(); !slices.Equal(got.Command, want.Command) || got.StdoutTail != want.StdoutTail || got.Failure.Message != want.Failure.Message {
					t.Fatalf("redacted for a caller that may run exec: %+v", got)
				}
				return
			}
			if want := []string{api.AppTaskRedisCommand, api.ManagedValkeyAddr("sessions"), "SET"}; !slices.Equal(got.Command, want) {
				t.Fatalf("command = %q, want %q", got.Command, want)
			}
			if got.StdoutTail != "" || got.StderrTail != "" || got.Failure == nil || got.Failure.Code != "redis_error" || got.Failure.Message == "WRONGTYPE s3cr3t" {
				t.Fatalf("reply leaked to a read key: %+v", got)
			}
		})
	}
	// Other tasks are untouched.
	r := httptest.NewRequest(http.MethodGet, "/v1/apps/web/tasks", nil)
	r = r.WithContext(authmw.WithPrincipal(r.Context(), acct, readKey, nil))
	other := api.AppTaskResponse{Command: []string{"npm", "run", "migrate"}, StdoutTail: "done"}
	apidserver.RedactRedisTaskForReader(r, &other)
	if len(other.Command) != 3 || other.StdoutTail != "done" {
		t.Fatalf("non-Redis task changed: %+v", other)
	}
}
