package outbound

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

// fakeGrants holds one tenant's grant at the fixture server.
type fakeGrants struct {
	grant    tenantoauth.Grant
	err      error
	renewed  string
	renewErr error
	renewals int
	asked    []string
}

func (g *fakeGrants) Grant(_ context.Context, accountID, tenantID, provider string) (tenantoauth.Grant, error) {
	g.asked = append(g.asked, accountID+" "+tenantID+" "+provider)
	return g.grant, g.err
}

func (g *fakeGrants) Renew(context.Context, string, string, tenantoauth.Grant) (tenantoauth.Grant, error) {
	g.renewals++
	if g.renewErr == nil {
		g.grant.Access = g.renewed
	}
	return g.grant, g.renewErr
}

// newGrantFixture is a connection fixture whose policy names a provider. The
// server takes only the token accepted.
func newGrantFixture(t *testing.T, accepted string) (*connectionFixture, *fakeGrants) {
	t.Helper()
	f := newConnectionFixture(t, lookupTool, refundTool)
	*f.connection() = api.AgentConnection{Name: "linear", Provider: "linear", Tools: f.connection().Tools}
	g := &fakeGrants{renewed: "renewed-token", grant: tenantoauth.Grant{ConnectionID: "con-1", Access: "first-token",
		Provider: tenantoauth.Provider{ID: "linear", Name: "Linear", MCPURL: f.server.URL + "/mcp"}}}
	f.connections.Grants = g
	f.server.refuse = func(r *http.Request) int {
		if r.Header.Get("Authorization") != "Bearer "+accepted {
			return http.StatusUnauthorized
		}
		return 0
	}
	return f, g
}

func TestProviderConnectionUsesTheTenantsGrant(t *testing.T) {
	f, g := newGrantFixture(t, "first-token")
	cs := f.connect(t)
	if got := listed(t, cs); !slices.Equal(got, []string{"linear__lookup", "linear__refund"}) {
		t.Fatalf("listed %v", got)
	}
	if text, isError := callConnection(t, cs, "linear__lookup"); isError || !strings.HasPrefix(text, "invoice 7") {
		t.Fatalf("lookup: %q", text)
	}
	if text, isError := callConnection(t, cs, "linear__refund"); isError || text != "refunded" || len(f.store.requests) != 1 {
		t.Fatalf("a write must wait for approval: %q, %v", text, f.store.requests)
	}
	for _, asked := range g.asked {
		if asked != capabilityTestRun.AccountID+" "+connectionTestTenant+" linear" {
			t.Errorf("asked for %q", asked)
		}
	}
	if !slices.Equal(f.store.taints, []string{"linear__lookup"}) || g.renewals != 0 {
		t.Errorf("taints %v, renewals %d", f.store.taints, g.renewals)
	}
	for _, h := range f.server.headers {
		if h.Get(api.AgentConnectionRunHeader) != "" || h.Get(api.AgentConnectionTenantHeader) != "" || h.Get("Traceparent") != "" {
			t.Fatalf("a provider learned whose run it is: %v", h)
		}
	}
}

func TestProviderConnectionRenewsOnceAfterA401(t *testing.T) {
	// Refused at the handshake.
	f, g := newGrantFixture(t, "renewed-token")
	if text, isError := callConnection(t, f.connect(t), "linear__lookup"); isError || g.renewals != 1 || len(f.server.called()) != 1 {
		t.Errorf("handshake: %q, %d renewals, calls %v", text, g.renewals, f.server.called())
	}
	// Refused at the call itself, an approved write.
	f, g = newGrantFixture(t, "")
	f.server.refuse = nil
	f.server.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "Bearer renewed-token" {
			return false
		}
		w.WriteHeader(http.StatusUnauthorized)
		return true
	}
	if text, isError := callConnection(t, f.connect(t), "linear__refund"); isError || g.renewals != 1 || len(f.server.called()) != 1 || len(f.store.requests) != 1 {
		t.Errorf("call: %q, %d renewals, calls %v, approvals %d", text, g.renewals, f.server.called(), len(f.store.requests))
	}
	// Reading the tool list.
	f, g = newGrantFixture(t, "renewed-token")
	if got := listed(t, f.connect(t)); len(got) != 2 || g.renewals != 1 || f.server.lists != 1 {
		t.Errorf("list: %v, %d renewals, %d reads", got, g.renewals, f.server.lists)
	}
	// Still refused: no third try.
	f, g = newGrantFixture(t, "neither")
	text, isError := callConnection(t, f.connect(t), "linear__lookup")
	if !isError || g.renewals != 1 || !strings.Contains(text, "refused the customer's access (HTTP 401)") || strings.Contains(text, "token") {
		t.Errorf("refused twice: %q, %d renewals", text, g.renewals)
	}
	// Only a 401 says that nothing happened.
	f, g = newGrantFixture(t, "first-token")
	f.server.intercept = func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(http.StatusForbidden); return true }
	if text, isError := callConnection(t, f.connect(t), "linear__lookup"); !isError || g.renewals != 0 || !strings.Contains(text, "HTTP 403") {
		t.Errorf("forbidden: %q, %d renewals", text, g.renewals)
	}
}

func TestProviderConnectionWithoutAGrant(t *testing.T) {
	for name, tc := range map[string]struct {
		set    func(*connectionFixture, *fakeGrants)
		want   string
		listed int
	}{
		"not connected": {func(_ *connectionFixture, g *fakeGrants) { g.err = tenantoauth.ErrNotConnected }, "the customer has to connect linear", 0},
		"no sign-ins":   {func(f *connectionFixture, _ *fakeGrants) { f.connections.Grants = nil }, "check the integration", 0},
		"lookup failed": {func(_ *connectionFixture, g *fakeGrants) { g.err = context.DeadlineExceeded }, "temporarily unavailable", 2},
		"ended while used": {func(_ *connectionFixture, g *fakeGrants) {
			g.renewErr = tenantoauth.ErrNotConnected
			g.grant.Access = "old"
		}, "the customer has to connect linear", 0},
		"renewal not taken": {func(_ *connectionFixture, g *fakeGrants) {
			g.renewErr = tenantoauth.ErrNotRenewed
			g.grant.Access = "old"
		}, "could not be renewed", 2},
	} {
		t.Run(name, func(t *testing.T) {
			f, g := newGrantFixture(t, "first-token")
			tc.set(f, g)
			cs := f.connect(t)
			if got := listed(t, cs); len(got) != tc.listed {
				t.Errorf("listed %v", got)
			}
			// Nobody is asked to approve a write that cannot be made.
			text, isError := callConnection(t, cs, "linear__lookup")
			if !isError || !strings.Contains(text, tc.want) || len(f.server.called()) != 0 {
				t.Errorf("got %q, calls %v", text, f.server.called())
			}
		})
	}
}
