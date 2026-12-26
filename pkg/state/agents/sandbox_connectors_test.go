package agents_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func connectorDigest(s string) []byte { sum := sha256.Sum256([]byte(s)); return sum[:] }

func TestSandboxConnectors(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	office, err := s.CreateSandboxConnector(ctx, account, "office", connectorDigest("office"), 2)
	if err != nil || office.Name != "office" || office.CreatedAt.IsZero() {
		t.Fatalf("create = %+v, %v", office, err)
	}
	if _, err := s.CreateSandboxConnector(ctx, account, "office", connectorDigest("again"), 2); !errors.Is(err, agents.ErrSandboxConnectorExists) {
		t.Errorf("second of one name: %v", err)
	}
	if _, err := s.CreateSandboxConnector(ctx, account, "lab", connectorDigest("lab"), 2); err != nil {
		t.Fatal(err)
	}
	var limit *agents.LimitError
	if _, err := s.CreateSandboxConnector(ctx, account, "third", connectorDigest("third"), 2); !errors.As(err, &limit) {
		t.Errorf("past the plan: %v", err)
	}
	if list, err := s.SandboxConnectors(ctx, account); err != nil || len(list) != 2 || list[0].Name != "lab" || list[1].ID != office.ID {
		t.Errorf("list = %+v, %v", list, err)
	}
	if list, _ := s.SandboxConnectors(ctx, other); len(list) != 0 {
		t.Errorf("another account lists %+v", list)
	}
	token := func(want error) {
		t.Helper()
		if got, err := s.SandboxConnectorByToken(ctx, connectorDigest("office")); !errors.Is(err, want) || want == nil && (got.ID != office.ID || got.AccountID != account) {
			t.Errorf("token = %+v, %v; want %v", got, err, want)
		}
	}
	token(nil)
	for change, undo := range map[string]string{
		`UPDATE accounts SET abuse_hold_at=now() WHERE id=$1`: `UPDATE accounts SET abuse_hold_at=NULL WHERE id=$1`,
		`UPDATE accounts SET status='suspended' WHERE id=$1`:  `UPDATE accounts SET status='active' WHERE id=$1`,
	} {
		if _, err := pool.Exec(ctx, change, account); err != nil {
			t.Fatal(err)
		}
		token(agents.ErrNotFound)
		if _, err := pool.Exec(ctx, undo, account); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteSandboxConnector(ctx, other, "office"); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account's delete: %v", err)
	}
	if err := s.DeleteSandboxConnector(ctx, account, "office"); err != nil {
		t.Fatal(err)
	}
	token(agents.ErrNotFound)
}

func TestSandboxConnectorDial(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	office, err := s.CreateSandboxConnector(ctx, account, "office", connectorDigest("office"), 9)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSandboxConnector(ctx, other, "theirs", connectorDigest("theirs"), 9); err != nil {
		t.Fatal(err)
	}
	grant := func(connector string, services ...string) *api.SandboxPrivate {
		return &api.SandboxPrivate{Connectors: []api.SandboxPrivateConnector{{Connector: connector, Services: services}}}
	}
	var missing *agents.SandboxConnectorError
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Private: grant("theirs", "db")})); !errors.As(err, &missing) || missing.Connector != "theirs" {
		t.Errorf("another account's connector: %v", err)
	}
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Private: grant("office", "db"), TenantID: tenant})); !errors.Is(err, agents.ErrSandboxCLIApp) {
		t.Errorf("tenant session: %v", err)
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{Private: grant("office", "wiki", "db"), CLIAppIssuerKeyID: privateKeyID})
	hosts := []string{"db.office.connector.internal", "wiki.office.connector.internal"}
	if !sb.RequiresAppRead || sb.Private == nil || len(sb.Private.Connectors) != 1 || !slices.Equal(sb.Private.Connectors[0].Hosts, hosts) {
		t.Fatalf("session = %+v", sb.Private)
	}
	if domains, err := s.SandboxPrivateDomains(ctx, sb.ID); err != nil || !slices.Equal(domains, hosts) {
		t.Fatalf("domains = %v, %v", domains, err)
	}
	dial := agents.SandboxPrivateDial{SandboxID: sb.ID, AccountID: account, NodeID: "node", Instance: "vm", Connector: "office", Service: "db"}
	n := 0
	check := func(name string, d agents.SandboxPrivateDial, want error) {
		t.Helper()
		n++
		ticket := connectorDigest(fmt.Sprint(n))
		if err := s.AuthorizeSandboxConnectorDial(ctx, d, ticket); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
		got, err := s.SandboxConnectorDialByTicket(ctx, ticket)
		if want != nil {
			if !errors.Is(err, agents.ErrNotFound) {
				t.Errorf("%s left a ticket: %+v", name, got)
			}
			return
		}
		if err != nil || got.ConnectorID != office.ID || got.AccountID != account || got.SandboxID != sb.ID || got.Service != "db" {
			t.Errorf("%s: ticket = %+v, %v", name, got, err)
		}
	}
	check("queued", dial, agents.ErrNotFound)
	placePrivate(t, pool, sb.ID, "node", "vm")
	check("ready", dial, nil)
	for name, change := range map[string]func(*agents.SandboxPrivateDial){
		"a service not given": func(d *agents.SandboxPrivateDial) { d.Service = "billing" },
		"another connector":   func(d *agents.SandboxPrivateDial) { d.Connector = "theirs" },
		"stale instance":      func(d *agents.SandboxPrivateDial) { d.Instance = "old" },
		"other node":          func(d *agents.SandboxPrivateDial) { d.NodeID = "other" },
		"other account":       func(d *agents.SandboxPrivateDial) { d.AccountID = other },
		"not an id":           func(d *agents.SandboxPrivateDial) { d.SandboxID = "x" },
	} {
		d := dial
		change(&d)
		check(name, d, agents.ErrNotFound)
	}
	for _, tc := range []struct{ name, change, undo string }{
		{"held owner", `UPDATE accounts SET abuse_hold_at=now()`, `UPDATE accounts SET abuse_hold_at=NULL`},
		{"revoked key", `UPDATE api_keys SET status='revoked'`, `UPDATE api_keys SET status='active'`},
		{"expired lease", `UPDATE sandbox_sessions SET lease_expires_at=now()-interval '1 second'`, `UPDATE sandbox_sessions SET lease_expires_at=now()+interval '1 minute'`},
	} {
		if _, err := pool.Exec(ctx, tc.change); err != nil {
			t.Fatal(err)
		}
		check(tc.name, dial, agents.ErrNotFound)
		if _, err := pool.Exec(ctx, tc.undo); err != nil {
			t.Fatal(err)
		}
	}
	check("undone", dial, nil)
	// An expired ticket opens nothing, and the next dial removes old ones.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_connector_dials SET expires_at=now()-interval '2 minutes'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SandboxConnectorDialByTicket(ctx, connectorDigest(fmt.Sprint(n))); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("an expired ticket: %v", err)
	}
	check("again", dial, nil)
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_connector_dials`).Scan(&left); err != nil || left != 1 {
		t.Errorf("%d tickets left, %v", left, err)
	}
}

// A group cannot lend a connector's access: a session that holds services is
// reached only by one that holds them too.
func TestSandboxGroupDoesNotLendConnectorAccess(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	if _, err := s.CreateSandboxConnector(ctx, account, "office", connectorDigest("office"), 9); err != nil {
		t.Fatal(err)
	}
	member := func(name string, services ...string) agents.Sandbox {
		p := &api.SandboxPrivate{Group: "g", Name: name, Apps: []api.SandboxPrivateApp{{App: "billing", Environment: "default"}}}
		if len(services) > 0 {
			p.Connectors = []api.SandboxPrivateConnector{{Connector: "office", Services: services}}
		}
		sb := admitSandbox(t, s, agents.SandboxAdmission{Private: p})
		placePrivate(t, pool, sb.ID, "node", name)
		return sb
	}
	holder, same, fewer := member("holder", "db", "wiki"), member("same", "wiki", "db"), member("fewer", "db")
	none := member("none")
	for _, tc := range []struct {
		from  agents.Sandbox
		name  string
		reach string
		want  bool
	}{{same, "same", "holder", true}, {fewer, "fewer", "holder", false}, {none, "none", "holder", false}, {none, "none", "fewer", false}, {holder, "holder", "none", true}, {holder, "holder", "fewer", true}} {
		got, err := s.ResolveSandboxPrivate(ctx, agents.SandboxPrivateDial{SandboxID: tc.from.ID, AccountID: account, NodeID: "node", Instance: tc.name, Peer: tc.reach})
		if err != nil || (got.PeerID != "") != tc.want {
			t.Errorf("%s to %s: %+v, %v; want reached %v", tc.name, tc.reach, got, err, tc.want)
		}
	}
}
