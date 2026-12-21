package agents

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

type postgresDispatchInbox struct {
	CallbackInbox
	endpoint state.ManagedRealtimeEndpoint
}

func (inbox *postgresDispatchInbox) ManagedRealtimeEndpointByID(context.Context, string) (state.ManagedRealtimeEndpoint, error) {
	return inbox.endpoint, nil
}

func TestPostgresDispatchUsesCurrentAuthority(t *testing.T) {
	now := time.Now()
	endpoint := state.ManagedRealtimeEndpoint{ID: "endpoint", AppID: "app", AccountID: "account", Enabled: true}
	h := Handler{Inbox: &postgresDispatchInbox{endpoint: endpoint}}
	caller := &CallbackCaller{Account: state.Account{ID: "account"}, Postgres: &PostgresAccess{}}
	grant := CallbackToken{EndpointID: "endpoint", AccountID: "account", ThreadID: "thread", IssuedAt: now, ExpiresAt: now.Add(time.Minute)}
	approval := state.AgentApproval{AccountID: "account", KeyID: "key", OrgID: "org"}

	if h.livePostgresDispatch(t.Context(), grant, caller, approval) {
		t.Fatal("missing authority check allowed dispatch")
	}
	want := state.HostedApprovalScope{AccountID: "account", OrgID: "org", KeyID: "key", AppID: "app",
		EndpointID: "endpoint", ThreadID: "thread", IssuedAt: grant.IssuedAt, ExpiresAt: grant.ExpiresAt}
	var allowed bool
	caller.Postgres.DispatchAllowed = func(_ context.Context, scope state.HostedApprovalScope) (bool, error) {
		if scope != want {
			t.Fatalf("dispatch authority scope %+v, want %+v", scope, want)
		}
		return allowed, nil
	}
	if h.livePostgresDispatch(t.Context(), grant, caller, approval) {
		t.Fatal("authority refusal allowed dispatch")
	}
	allowed = true
	if !h.livePostgresDispatch(t.Context(), grant, caller, approval) {
		t.Fatal("current authority rejected")
	}
}
