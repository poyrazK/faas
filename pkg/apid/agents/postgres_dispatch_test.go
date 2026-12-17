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

type postgresDispatchRevocations struct{ CallbackRevocations }

func (postgresDispatchRevocations) CallbacksRevokedAt(context.Context, string, string) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

type postgresDispatchKeys struct {
	*state.MemStore
	key state.APIKey
}

func (keys *postgresDispatchKeys) GetAPIKey(context.Context, string, string) (state.APIKey, error) {
	return keys.key, nil
}

func TestPostgresDispatchRequiresCurrentEndpointAndKey(t *testing.T) {
	now := time.Now()
	key := state.APIKey{ID: "key", AccountID: "account", OrgID: "org", Status: string(state.APIKeyStatusActive)}
	keys := &postgresDispatchKeys{key: key}
	endpoint := state.ManagedRealtimeEndpoint{ID: "endpoint", AccountID: "account", Enabled: true}
	inbox := &postgresDispatchInbox{endpoint: endpoint}
	h := Handler{Inbox: inbox, Revocations: postgresDispatchRevocations{}}
	caller := &CallbackCaller{Account: state.Account{ID: "account"}, Production: &ProductionAccess{Store: keys}}
	grant := CallbackToken{EndpointID: "endpoint", AccountID: "account", ThreadID: "thread", ExpiresAt: now.Add(time.Minute)}
	approval := state.AgentApproval{AccountID: "account", KeyID: "key", OrgID: "org"}

	if !h.livePostgresDispatch(t.Context(), grant, caller, approval) {
		t.Fatal("live key and endpoint rejected")
	}
	inbox.endpoint.Enabled = false
	if h.livePostgresDispatch(t.Context(), grant, caller, approval) {
		t.Fatal("disabled inbox authorized dispatch")
	}
	inbox.endpoint = endpoint
	keys.key.RevokedAt = &now
	if h.livePostgresDispatch(t.Context(), grant, caller, approval) {
		t.Fatal("revoked key authorized dispatch")
	}
	keys.key = key
	keys.key.ExpiresAt = &now
	if h.livePostgresDispatch(t.Context(), grant, caller, approval) {
		t.Fatal("expired key authorized dispatch")
	}
}
