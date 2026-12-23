package agents_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	privateAppID    = "12345678-1111-1111-1111-111111111111"
	privatePersonal = "12345678-2222-2222-2222-222222222222"
	privateKeyID    = "12345678-3333-3333-3333-333333333333"
)

// privateFixture seeds a personal app, an organization's app and an app
// read key.
func privateFixture(t *testing.T) (*pgxpool.Pool, *agents.Store) {
	t.Helper()
	pool := open(t)
	for _, q := range []string{
		fmt.Sprintf(`INSERT INTO orgs (id, personal_org, personal_owner_account_id) VALUES ('%s', true, '%s')`, privatePersonal, account),
		fmt.Sprintf(`INSERT INTO apps (id, account_id, slug, org_id) VALUES ('%s', '%s', 'billing', '%s'),
			(gen_random_uuid(), '%s', 'company', '%s'), (gen_random_uuid(), '%s', 'foreign', NULL)`,
			privateAppID, account, privatePersonal, account, testOrg, other),
		fmt.Sprintf(`INSERT INTO api_keys (id, account_id, org_id, scopes) VALUES ('%s', '%s', '%s', ARRAY['apps:read'])`, privateKeyID, account, privatePersonal),
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return pool, agents.New(pool)
}

// placePrivate makes a session ready on node under instance.
func placePrivate(t *testing.T, pool *pgxpool.Pool, id, node, instance string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `UPDATE sandbox_sessions SET state='ready', node_id=$2, instance_id=$3,
		lease_token='test', lease_expires_at=now()+interval '1 minute' WHERE id=$1`, id, node, instance); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxPrivateApps(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	grant := func(app, env string) *api.SandboxPrivate {
		return &api.SandboxPrivate{Apps: []api.SandboxPrivateApp{{App: app, Environment: env}}}
	}
	for _, app := range []string{"foreign", "company", "missing"} {
		var refused *agents.SandboxPrivateAppError
		if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Private: grant(app, "default")})); !errors.As(err, &refused) || refused.App != app {
			t.Errorf("%s: %v", app, err)
		}
	}
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Private: grant("billing", "default"), TenantID: tenant})); !errors.Is(err, agents.ErrSandboxCLIApp) {
		t.Errorf("tenant session: %v", err)
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{Private: grant("billing", "staging"), CLIAppIssuerKeyID: privateKeyID})
	if !sb.RequiresAppRead || sb.Private == nil || sb.Private.Apps[0].Host != "billing.staging.internal" {
		t.Fatalf("session = %+v", sb.Private)
	}
	if domains, err := s.SandboxPrivateDomains(ctx, sb.ID); err != nil || !slices.Equal(domains, []string{"billing.staging.internal"}) {
		t.Fatalf("domains = %v, %v", domains, err)
	}
	plain := admitSandbox(t, s, agents.SandboxAdmission{})
	if domains, err := s.SandboxPrivateDomains(ctx, plain.ID); err != nil || domains != nil || plain.Private != nil {
		t.Fatalf("plain session: %v, %v, %v", domains, plain.Private, err)
	}

	dial := agents.SandboxPrivateDial{SandboxID: sb.ID, AccountID: account, NodeID: "node", Instance: "vm", App: "billing", Environment: "staging"}
	check := func(name string, d agents.SandboxPrivateDial, wantApp string, wantErr error) {
		t.Helper()
		if got, err := s.ResolveSandboxPrivate(ctx, d); !errors.Is(err, wantErr) || got.AppID != wantApp {
			t.Errorf("%s: %+v, %v; want app %q, error %v", name, got, err, wantApp, wantErr)
		}
	}
	check("queued", dial, "", agents.ErrNotFound)
	placePrivate(t, pool, sb.ID, "node", "vm")
	placePrivate(t, pool, plain.ID, "node", "plain-vm")
	check("ready", dial, privateAppID, nil)
	for name, change := range map[string]func(*agents.SandboxPrivateDial){
		"production not granted": func(d *agents.SandboxPrivateDial) { d.Environment = "default" },
		"another app":            func(d *agents.SandboxPrivateDial) { d.App = "company" },
		"another session":        func(d *agents.SandboxPrivateDial) { d.SandboxID, d.Instance = plain.ID, "plain-vm" },
	} {
		d := dial
		change(&d)
		check(name, d, "", nil)
	}
	for name, change := range map[string]func(*agents.SandboxPrivateDial){
		"stale instance": func(d *agents.SandboxPrivateDial) { d.Instance = "old-vm" },
		"other node":     func(d *agents.SandboxPrivateDial) { d.NodeID = "other" },
		"other account":  func(d *agents.SandboxPrivateDial) { d.AccountID = other },
		"not an id":      func(d *agents.SandboxPrivateDial) { d.SandboxID = "x" },
	} {
		d := dial
		change(&d)
		check(name, d, "", agents.ErrNotFound)
	}
	for _, tc := range []struct{ name, change, undo string }{
		{"held owner", `UPDATE accounts SET abuse_hold_at=now() WHERE id='` + account + `'`, `UPDATE accounts SET abuse_hold_at=NULL WHERE id='` + account + `'`},
		{"revoked key", `UPDATE api_keys SET status='revoked'`, `UPDATE api_keys SET status='active'`},
		{"deleted app", `UPDATE apps SET status='deleted' WHERE slug='billing'`, `UPDATE apps SET status='active' WHERE slug='billing'`},
		{"transferred app", `UPDATE apps SET org_id='` + testOrg + `' WHERE slug='billing'`, `UPDATE apps SET org_id='` + privatePersonal + `' WHERE slug='billing'`},
	} {
		if _, err := pool.Exec(ctx, tc.change); err != nil {
			t.Fatal(err)
		}
		check(tc.name, dial, "", nil)
		if _, err := pool.Exec(ctx, tc.undo); err != nil {
			t.Fatal(err)
		}
		check(tc.name+" undone", dial, privateAppID, nil)
	}
	if _, err := s.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	check("closing", dial, "", agents.ErrNotFound)
}

func TestSandboxPrivateGroup(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	member := func(group, name string) *api.SandboxPrivate { return &api.SandboxPrivate{Group: group, Name: name} }
	web := admitSandbox(t, s, agents.SandboxAdmission{Private: member("g", "web")})
	db := admitSandbox(t, s, agents.SandboxAdmission{Private: member("g", "db")})
	lone := admitSandbox(t, s, agents.SandboxAdmission{Private: member("h", "web")})
	theirs := admitSandbox(t, s, agents.SandboxAdmission{Private: member("g", "db"), TenantID: tenant})
	linked := admitSandbox(t, s, agents.SandboxAdmission{Private: &api.SandboxPrivate{Group: "g", Name: "linked",
		Apps: []api.SandboxPrivateApp{{App: "billing", Environment: "default"}}}})
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Private: member("g", "db")})); !errors.Is(err, agents.ErrSandboxPrivateNameTaken) {
		t.Fatalf("taken name: %v", err)
	}
	for i, sb := range []agents.Sandbox{web, db, lone, theirs, linked} {
		placePrivate(t, pool, sb.ID, fmt.Sprintf("node%d", i), "vm")
	}
	peer := func(from agents.Sandbox, node int, name string) agents.SandboxPrivateTarget {
		t.Helper()
		got, err := s.ResolveSandboxPrivate(ctx, agents.SandboxPrivateDial{SandboxID: from.ID, AccountID: account, NodeID: fmt.Sprintf("node%d", node), Instance: "vm", Peer: name})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := peer(web, 0, "db"); got.PeerID != db.ID || got.PeerNode != "node1" || got.PeerInstance != "vm" || got.PeerState != agents.SandboxReady {
		t.Errorf("web to db: %+v", got)
	}
	if got := peer(linked, 4, "db"); got.PeerID != db.ID {
		t.Errorf("linked to db: %+v", got)
	}
	for name, got := range map[string]agents.SandboxPrivateTarget{
		"another group":                peer(lone, 2, "db"),
		"no such name":                 peer(web, 0, "cache"),
		"a peer with app access":       peer(web, 0, "linked"),
		"another tenant's group":       peer(theirs, 3, "web"),
		"no peer named, only an empty": peer(web, 0, ""),
	} {
		if got.PeerID != "" {
			t.Errorf("%s: reached %+v", name, got)
		}
	}
	// An ended session frees its name.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', finished_at=now(), lease_token=NULL, lease_expires_at=NULL WHERE id=$1`, db.ID); err != nil {
		t.Fatal(err)
	}
	if got := peer(web, 0, "db"); got.PeerID != "" {
		t.Errorf("reached an ended peer: %+v", got)
	}
	admitSandbox(t, s, agents.SandboxAdmission{Private: member("g", "db")})
}

func TestSandboxPrivateGroupCap(t *testing.T) {
	pool, s := privateFixture(t)
	for i := range api.SandboxPrivateGroupMax {
		sb := admitSandbox(t, s, agents.SandboxAdmission{Private: &api.SandboxPrivate{Group: "g", Name: fmt.Sprintf("n%d", i)}})
		placePrivate(t, pool, sb.ID, "node", fmt.Sprintf("vm%d", i))
	}
	var limit *agents.LimitError
	_, err := s.CreateSandbox(t.Context(), sandboxAdmission(agents.SandboxAdmission{Private: &api.SandboxPrivate{Group: "g", Name: "extra"}}))
	if !errors.As(err, &limit) || limit.Limit != "SandboxPrivateGroupMax" {
		t.Fatalf("past the cap: %v", err)
	}
}
