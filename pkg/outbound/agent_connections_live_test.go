package outbound

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/tenantconnections"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/tenantconnections"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

const (
	liveOrigin    = "http://localhost:8765"
	liveAccountID = "11111111-1111-1111-1111-111111111111"
)

// liveCheck is apid's pages, outboundd's worker and the capability gateway
// on one database, with a real provider behind them.
type liveCheck struct {
	pool     *pgxpool.Pool
	pages    *tenantconnections.Handler
	worker   *tenantoauth.Worker
	provider tenantoauth.Provider
	id       string
}

// Grant and Renew give the gateway fixture's account this check's.
func (l *liveCheck) Grant(ctx context.Context, _, tenantID, provider string) (tenantoauth.Grant, error) {
	return l.worker.Grant(ctx, liveAccountID, tenantID, provider)
}

func (l *liveCheck) Renew(ctx context.Context, _, tenantID string, refused tenantoauth.Grant) (tenantoauth.Grant, error) {
	return l.worker.Renew(ctx, liveAccountID, tenantID, refused)
}

// TestAgentConnectionLive signs in to a real provider (ADR-20261027090017
// amendment 1, slice 4). A person opens the printed link and agrees; see
// "Live check of a provider" in docs/ops/outbound-integrations.md. It logs
// tool names, never a token or what a tool returned.
func TestAgentConnectionLive(t *testing.T) {
	id := os.Getenv("LIVE_CONNECTION_PROVIDER")
	if id == "" {
		t.Skip("LIVE_CONNECTION_PROVIDER is not set")
	}
	provider, ok := tenantoauth.ByID(id)
	if !ok {
		t.Fatalf("LIVE_CONNECTION_PROVIDER must be one of %v", tenantoauth.IDs())
	}
	l := newLiveCheck(t, provider)
	l.signIn(t)
	// Whatever fails from here on, the provider is told that access is over.
	t.Cleanup(func() { l.end(t) })
	l.listTools(t)

	read, readArgs := liveTool(t, "READ")
	if read == "" {
		t.Fatal("signed in; set LIVE_CONNECTION_READ_TOOL to one of the tools above and run again")
	}
	write, writeArgs := liveTool(t, "WRITE")
	tools := []api.AgentConnectionTool{{Name: read, ReadOnly: true}}
	if write != "" {
		tools = append(tools, api.AgentConnectionTool{Name: write})
	}
	f := newConnectionFixture(t)
	*f.connection() = api.AgentConnection{Name: "live", Provider: provider.ID, Tools: tools}
	f.connections.Grants = l
	cs := f.connect(t)
	if got := listed(t, cs); len(got) != len(tools) {
		t.Fatalf("the run was offered %v, want %d tools", got, len(tools))
	}
	liveCall(t, cs, read, readArgs, true)
	if write != "" {
		f.store.decide = func(int) string { return api.AgentRunApprovalDecisionDeny }
		liveCall(t, cs, write, writeArgs, false)
		f.store.decide = func(int) string { return api.AgentRunApprovalDecisionApprove }
		liveCall(t, cs, write, writeArgs, true)
	}
	if l.refresh(t) {
		liveCall(t, cs, read, readArgs, true)
	}
}

func newLiveCheck(t *testing.T, provider tenantoauth.Provider) *liveCheck {
	t.Helper()
	pool := pgtest.Open(t)
	raw, err := migrations.FS.ReadFile("20261223154042100_tenant_connections.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	for _, q := range []string{`CREATE TABLE accounts (id uuid PRIMARY KEY, status text NOT NULL DEFAULT 'active');
		CREATE TABLE platform_tenants (id uuid PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE, name text NOT NULL, status text NOT NULL DEFAULT 'active');`, up,
		`INSERT INTO accounts (id) VALUES ('` + liveAccountID + `');
		INSERT INTO platform_tenants (id,account_id,name) VALUES ('` + connectionTestTenant + `','` + liveAccountID + `','Live check');`} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	rows, recipients := store.New(pool), []*agekey.Recipient{identity.Recipient()}
	return &liveCheck{pool: pool, provider: provider,
		pages: &tenantconnections.Handler{Store: rows, Origin: liveOrigin, Log: log,
			Recipients: func() ([]*agekey.Recipient, error) { return recipients, nil },
			Audit:      func(context.Context, string, string, map[string]any) {}},
		worker: &tenantoauth.Worker{Store: rows, Identities: []*agekey.Identity{identity}, Recipients: recipients, HTTP: tenantoauth.NewClient(), Log: log}}
}

// api calls one of apid's handlers as the seller.
func (l *liveCheck) api(t *testing.T, serve func(http.ResponseWriter, *http.Request, state.Account), id string, in, out any) {
	t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	serve(w, r, state.Account{ID: liveAccountID, Plan: api.PlanPro})
	if w.Code/100 != 2 {
		t.Fatalf("the API answered %d: %s", w.Code, w.Body)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
}

func (l *liveCheck) signIn(t *testing.T) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+tenantconnections.ConnectPath, l.pages.ConnectPage)
	mux.HandleFunc("POST "+tenantconnections.ConnectPath, l.pages.Connect)
	mux.HandleFunc("GET "+tenantoauth.CallbackPath, l.pages.Callback)
	mux.HandleFunc("GET /done", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "Back at the seller. You can close this page.")
	})
	listener, err := net.Listen("tcp", strings.TrimPrefix(liveOrigin, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &httptest.Server{Listener: listener, Config: &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}}
	srv.Start()
	t.Cleanup(srv.Close)

	l.api(t, l.pages.CreateClient, "", api.CreateOAuthClientRequest{Provider: l.provider.ID, Name: "Gregale live check",
		ClientID: os.Getenv("LIVE_CONNECTION_CLIENT_ID"), ClientSecret: os.Getenv("LIVE_CONNECTION_CLIENT_SECRET"), ReturnOrigins: []string{liveOrigin}}, nil)
	scopes := strings.Fields(cmp.Or(os.Getenv("LIVE_CONNECTION_SCOPES"), l.provider.RequiredScope, l.provider.Scopes[0].Name))
	var started api.StartedTenantConnection
	l.api(t, l.pages.Start, "", api.StartTenantConnectionRequest{Tenant: connectionTestTenant, Provider: l.provider.ID, Scopes: scopes, ReturnURL: liveOrigin + "/done"}, &started)
	l.id = started.Connection.ID
	// Not t.Log, which waits for the test to end unless -v is given.
	fmt.Fprintf(os.Stderr, "\nSign in to %s within 10 minutes:\n%s\n\n", l.provider.Name, started.URL)
	for deadline := started.ExpiresAt.Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
		l.worker.Step(t.Context())
		var c api.TenantConnection
		l.api(t, l.pages.Get, l.id, nil, &c)
		if c.State == store.Active {
			t.Logf("connected with scopes %v", scopes)
			return
		}
		if c.State != store.Pending || time.Now().After(deadline) {
			t.Fatalf("the sign-in ended as %s: %s", c.State, c.Reason)
		}
	}
}

// listTools logs what the server offers, for choosing a policy's tools.
func (l *liveCheck) listTools(t *testing.T) {
	t.Helper()
	var names []string
	err := l.session(t, func(cs *mcp.ClientSession) error {
		for tool, err := range cs.Tools(t.Context(), nil) {
			if err != nil {
				return err
			}
			name := tool.Name
			if tool.Annotations != nil && tool.Annotations.ReadOnlyHint {
				name += " (says read-only)"
			}
			names = append(names, name)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("list the server's tools: %v", err)
	}
	slices.Sort(names)
	t.Logf("%s has %d tools:\n%s", l.provider.MCPURL, len(names), strings.Join(names, "\n"))
}

// session talks to the server with the customer's token, past the gateway.
func (l *liveCheck) session(t *testing.T, use func(*mcp.ClientSession) error) error {
	t.Helper()
	g, err := l.Grant(t.Context(), "", connectionTestTenant, l.provider.ID)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: bearer(g.Access)}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "gregale-live-check", Version: "1"}, nil).
		Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: g.Provider.MCPURL, HTTPClient: client, MaxRetries: -1, DisableStandaloneSSE: true}, nil)
	if err != nil {
		return err
	}
	defer func() { _ = cs.Close() }()
	return use(cs)
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// liveTool reads a tool to call and its arguments from the environment.
func liveTool(t *testing.T, kind string) (string, map[string]any) {
	t.Helper()
	arguments := map[string]any{}
	if raw := os.Getenv("LIVE_CONNECTION_" + kind + "_ARGS"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &arguments); err != nil {
			t.Fatalf("LIVE_CONNECTION_%s_ARGS: %v", kind, err)
		}
	}
	return os.Getenv("LIVE_CONNECTION_" + kind + "_TOOL"), arguments
}

func liveCall(t *testing.T, cs *mcp.ClientSession, tool string, arguments map[string]any, want bool) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "live__" + tool, Arguments: arguments})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	size := 0
	for _, c := range res.Content {
		if text, ok := c.(*mcp.TextContent); ok {
			size += len(text.Text)
			// A failure is the gateway's or the server's own words.
			if res.IsError && want {
				t.Errorf("%s failed: %s", tool, text.Text)
			}
		}
	}
	if res.IsError == want {
		t.Fatalf("%s: succeeded=%v, want %v", tool, !res.IsError, want)
	}
	t.Logf("%s: succeeded=%v, %d bytes", tool, want, size)
}

// refresh renews the grant as if it were about to expire, and reports
// whether the provider gave a refresh token at all.
func (l *liveCheck) refresh(t *testing.T) bool {
	t.Helper()
	before, err := l.Grant(t.Context(), "", connectionTestTenant, l.provider.ID)
	if err != nil {
		t.Fatal(err)
	}
	tag, err := l.pool.Exec(t.Context(), "UPDATE tenant_connections SET refresh_after=now()-interval '1 minute', expires_at=now()+interval '1 minute' WHERE id=$1::uuid AND refreshable", l.id)
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() == 0 {
		t.Log("the provider gave no refresh token")
		return false
	}
	if !l.worker.RefreshStep(t.Context()) {
		t.Fatal("no grant was due for renewal")
	}
	after, err := l.Grant(t.Context(), "", connectionTestTenant, l.provider.ID)
	if err != nil {
		t.Fatalf("after the renewal: %v", err)
	}
	if after.Access == before.Access {
		t.Fatal("the renewal brought no new access token")
	}
	t.Log("renewed")
	return true
}

// end revokes the connection and checks that the token stops working.
func (l *liveCheck) end(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	g, err := l.Grant(ctx, "", connectionTestTenant, l.provider.ID)
	if err != nil {
		t.Errorf("read the grant to revoke; remove the app's access by hand: %v", err)
		return
	}
	var queued int
	if _, err = l.pages.Store.Revoke(ctx, liveAccountID, l.id, "seller"); err == nil {
		l.worker.RevokeStep(ctx)
		err = l.pool.QueryRow(ctx, "SELECT count(*) FROM tenant_connection_revocations").Scan(&queued)
	}
	if err != nil || queued != 0 {
		t.Errorf("the provider did not take the revocation; remove the app's access by hand: %v", err)
		return
	}
	for try := 0; ; try++ {
		status, err := pingStatus(ctx, g)
		if status == http.StatusUnauthorized {
			t.Log("revoked; the server now refuses the token")
			return
		}
		if try == 5 || ctx.Err() != nil {
			t.Errorf("the provider took the revocation, but the server answered the token with HTTP %d, not 401: %v", status, err)
			return
		}
		time.Sleep(5 * time.Second)
	}
}

func pingStatus(ctx context.Context, g tenantoauth.Grant) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.Provider.MCPURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := (&http.Client{Timeout: 15 * time.Second, Transport: bearer(g.Access)}).Do(req)
	if err != nil {
		return 0, err
	}
	return res.StatusCode, res.Body.Close()
}
