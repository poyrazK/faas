package agents_test

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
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
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now(), lease_token=NULL, lease_expires_at=NULL WHERE id=$1`, db.ID); err != nil {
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

const (
	companyAppID   = "12345678-4444-4444-4444-444444444444"
	personalKeyID  = "12345678-5555-5555-5555-555555555555"
	loginKeyID     = "12345678-6666-6666-6666-666666666666"
	companyOrgApps = "acme-api"
)

// adr: 20261225075804 §2, §3 — a tenant's session keeps its tenant on every
// dial, and an organization's app takes the person's sessions only.
func TestSandboxPrivateAppsOfTenantsAndOrganizations(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	seedCompanyApp(t, pool)
	grant := func(app string) *api.SandboxPrivate {
		return &api.SandboxPrivate{Apps: []api.SandboxPrivateApp{{App: app, Environment: "default"}}}
	}
	resolve := func(sb agents.Sandbox, app string) agents.SandboxPrivateTarget {
		t.Helper()
		placePrivate(t, pool, sb.ID, "node", sb.ID) //nolint:contextcheck // the helper uses the test's own context.
		got, err := s.ResolveSandboxPrivate(ctx, agents.SandboxPrivateDial{SandboxID: sb.ID, AccountID: account, NodeID: "node", Instance: sb.ID, App: app, Environment: "default"})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	theirs := admitSandbox(t, s, agents.SandboxAdmission{Private: grant("billing"), TenantID: tenant})
	if got := resolve(theirs, "billing"); got.AppID != privateAppID || got.TenantID != tenant || !theirs.RequiresAppRead {
		t.Errorf("a tenant's session: %+v", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE platform_tenants SET status='suspended' WHERE id=$1`, tenant); err != nil {
		t.Fatal(err)
	}
	if got := resolve(theirs, "billing"); got.AppID != "" {
		t.Errorf("a suspended tenant's session: %+v", got)
	}

	var refused *agents.SandboxPrivateAppError
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Private: grant(companyOrgApps)})); !errors.As(err, &refused) {
		t.Errorf("an organization's app apid did not check: %v", err)
	}
	readable := []string{companyAppID}
	for key, want := range map[string]string{"": companyAppID, loginKeyID: companyAppID, personalKeyID: ""} {
		sb := admitSandbox(t, s, agents.SandboxAdmission{Private: grant(companyOrgApps), ReadableOrgApps: readable, CLIAppIssuerKeyID: key})
		if got := resolve(sb, companyOrgApps); got.AppID != want {
			t.Errorf("key %q reached %+v, want app %q", key, got, want)
		}
	}
}

// seedCompanyApp adds a company organization's app that another member
// created, the account's personal key and its sign-in key.
func seedCompanyApp(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, q := range []string{
		`DELETE FROM orgs WHERE id='` + testOrg + `'`,
		`INSERT INTO orgs (id, personal_org) VALUES ('` + testOrg + `', false)`,
		`INSERT INTO apps (id, account_id, slug, org_id) VALUES ('` + companyAppID + `', '` + other + `', '` + companyOrgApps + `', '` + testOrg + `')`,
		`INSERT INTO api_keys (id, account_id, org_id, scopes) VALUES ('` + personalKeyID + `', '` + account + `', '` + privatePersonal + `', ARRAY['apps:read'])`,
		`INSERT INTO api_keys (id, account_id, org_id, scopes, label) VALUES ('` + loginKeyID + `', '` + account + `', '` + privatePersonal + `', ARRAY['admin'], '` + api.CLILoginKeyLabel + `')`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
}

// adr: 20261225075804 §1 — each app environment a session lets in has an
// address that means that session to that app only.
func TestSandboxPrivateCallers(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	seedCompanyApp(t, pool)
	// An app from before the block was split holds the second address.
	if _, err := pool.Exec(ctx, `UPDATE apps SET service_address_index=$1 WHERE slug='company'`, api.SandboxAddressIndexMin+1); err != nil {
		t.Fatal(err)
	}
	callers := func(list ...api.SandboxPrivateCaller) *api.SandboxPrivate { return &api.SandboxPrivate{Callers: list} }
	billing := api.SandboxPrivateCaller{App: "billing", Environment: "default"}
	first := admitSandbox(t, s, agents.SandboxAdmission{Private: callers(billing, api.SandboxPrivateCaller{App: "billing", Environment: "staging"}), CLIAppIssuerKeyID: privateKeyID})
	second := admitSandbox(t, s, agents.SandboxAdmission{Private: callers(billing, api.SandboxPrivateCaller{App: companyOrgApps, Environment: "default"}), ReadableOrgApps: []string{companyAppID}})
	if first.Private == nil || len(first.Private.Callers) != 2 || first.Private.Host != first.ID+".sandbox.internal" || !first.RequiresAppRead {
		t.Fatalf("session = %+v", first.Private)
	}
	if domains, err := s.SandboxPrivateDomains(ctx, first.ID); err != nil || len(domains) != 0 {
		t.Fatalf("a session that calls nothing resolves %v, %v", domains, err)
	}
	dial := func(app, environment string, by any) (agents.SandboxCallerTarget, error) {
		d := agents.SandboxCallerDial{AppID: app, Environment: environment}
		switch v := by.(type) {
		case string:
			d.SandboxID = v
		case netip.Addr:
			d.Address = v
		}
		return s.ResolveSandboxCaller(ctx, d)
	}
	seen := map[netip.Addr]bool{}
	for _, tc := range []struct{ app, environment, session string }{
		{privateAppID, "default", first.ID}, {privateAppID, "staging", first.ID}, {privateAppID, "default", second.ID},
	} {
		got, err := dial(tc.app, tc.environment, tc.session)
		if err != nil || got.SandboxID != tc.session || got.AccountID != account || seen[got.Address] {
			t.Fatalf("%+v by name: %+v, %v", tc, got, err)
		}
		seen[got.Address] = true
		index, _ := api.ServiceAddressIndexOf(got.Address)
		if index < api.SandboxAddressIndexMin || index == api.SandboxAddressIndexMin+1 {
			t.Errorf("%+v got index %d", tc, index)
		}
		if again, err := dial(tc.app, tc.environment, got.Address); err != nil || again != got {
			t.Errorf("%+v by address: %+v, %v", tc, again, err)
		}
		if _, err := dial(companyAppID, "staging", got.Address); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("another app reached %s: %v", got.Address, err)
		}
	}
	for name, f := range map[string]func() (agents.SandboxCallerTarget, error){
		"environment not let in":   func() (agents.SandboxCallerTarget, error) { return dial(privateAppID, "staging", second.ID) },
		"app not let in":           func() (agents.SandboxCallerTarget, error) { return dial(companyAppID, "default", first.ID) },
		"neither name nor address": func() (agents.SandboxCallerTarget, error) { return dial(privateAppID, "default", nil) },
	} {
		if got, err := f(); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	if got, err := dial(companyAppID, "default", second.ID); err != nil || got.SandboxID != second.ID {
		t.Errorf("an organization's app: %+v, %v", got, err)
	}
	placePrivate(t, pool, first.ID, "node", "vm")
	if got, err := dial(privateAppID, "default", first.ID); err != nil || got.State != agents.SandboxReady || got.NodeID != "node" || got.Instance != "vm" {
		t.Errorf("a ready session: %+v, %v", got, err)
	}
	for _, tc := range []struct{ name, change, undo string }{
		{"held owner", `UPDATE accounts SET abuse_hold_at=now() WHERE id='` + account + `'`, `UPDATE accounts SET abuse_hold_at=NULL WHERE id='` + account + `'`},
		{"revoked key", `UPDATE api_keys SET status='revoked'`, `UPDATE api_keys SET status='active'`},
		{"deleted app", `UPDATE apps SET status='deleted' WHERE slug='billing'`, `UPDATE apps SET status='active' WHERE slug='billing'`},
		{"transferred app", `UPDATE apps SET org_id='` + testOrg + `' WHERE slug='billing'`, `UPDATE apps SET org_id='` + privatePersonal + `' WHERE slug='billing'`},
		{"past its end", `UPDATE sandbox_sessions SET expires_at=now()-interval '1 second'`, `UPDATE sandbox_sessions SET expires_at=now()+interval '1 hour'`},
		{"closing", `UPDATE sandbox_sessions SET close_requested_at=now()`, `UPDATE sandbox_sessions SET close_requested_at=NULL`},
	} {
		if _, err := pool.Exec(ctx, tc.change); err != nil {
			t.Fatal(err)
		}
		if got, err := dial(privateAppID, "default", first.ID); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s: %+v, %v", tc.name, got, err)
		}
		if _, err := pool.Exec(ctx, tc.undo); err != nil {
			t.Fatal(err)
		}
	}
	// A lapsed lease no longer says where the session runs; its name still answers.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET lease_expires_at=now()-interval '1 second' WHERE id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := dial(privateAppID, "default", first.ID); err != nil || !got.Address.IsValid() || got.NodeID != "" || got.Instance != "" {
		t.Errorf("a lapsed lease: %+v, %v", got, err)
	}

	// Once every address was used, one that an ended session held is taken
	// again and one that a live session holds is not.
	held, err := dial(privateAppID, "default", first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_private_caller_cursors SET last_index=$1`, api.ServiceAddressIndexMax); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now(), lease_token=NULL, lease_expires_at=NULL WHERE id=$1`, second.ID); err != nil {
		t.Fatal(err)
	}
	third := admitSandbox(t, s, agents.SandboxAdmission{Private: callers(billing)})
	got, err := dial(privateAppID, "default", third.ID)
	if err != nil || got.Address == held.Address {
		t.Errorf("after the last address: %+v, %v", got, err)
	}
	var refused *agents.SandboxPrivateAppError
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Private: callers(api.SandboxPrivateCaller{App: "foreign", Environment: "default"})})); !errors.As(err, &refused) || refused.Field != "private.callers" {
		t.Errorf("another account's app: %v", err)
	}
}

// adr: 20261225075804 §1 — an address is found past any run of taken ones, and
// refused only when none is free.
func TestSandboxCallerAddressesPastTakenRuns(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	caller := &api.SandboxPrivate{Callers: []api.SandboxPrivateCaller{{App: "billing", Environment: "default"}}}
	// Old apps of the account hold every address but the last two.
	if _, err := pool.Exec(ctx, `INSERT INTO apps (account_id, slug, service_address_index)
		SELECT $1, 'old-' || i, i FROM generate_series($2::integer, $3::integer) AS i`, account, api.SandboxAddressIndexMin, api.ServiceAddressIndexMax-2); err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for range 2 {
		sb := admitSandbox(t, s, agents.SandboxAdmission{Private: caller})
		got, err := s.ResolveSandboxCaller(ctx, agents.SandboxCallerDial{AppID: privateAppID, Environment: "default", SandboxID: sb.ID})
		if err != nil {
			t.Fatal(err)
		}
		index, _ := api.ServiceAddressIndexOf(got.Address)
		seen[index] = true
	}
	if !seen[api.ServiceAddressIndexMax] || !seen[api.ServiceAddressIndexMax-1] {
		t.Fatalf("got addresses %v", seen)
	}
	if _, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Private: caller})); err == nil {
		t.Fatal("a session took an address with none free")
	}
	// An app deleted more than a day ago gives its address up.
	if _, err := pool.Exec(ctx, `UPDATE apps SET status='deleted', deleted_at=now()-interval '25 hours' WHERE slug='old-40000'`); err != nil {
		t.Fatal(err)
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{Private: caller})
	got, err := s.ResolveSandboxCaller(ctx, agents.SandboxCallerDial{AppID: privateAppID, Environment: "default", SandboxID: sb.ID})
	if index, _ := api.ServiceAddressIndexOf(got.Address); err != nil || index != 40000 {
		t.Fatalf("after a deletion: index %d, %v", index, err)
	}
}

// adr: 20261225075804 §1 — members of an organization who name the same apps
// in different orders do not deadlock.
func TestSandboxPrivateCallersInAnyOrder(t *testing.T) {
	pool, s := privateFixture(t)
	seedCompanyApp(t, pool)
	const second = "acme-web"
	var secondID string
	if err := pool.QueryRow(t.Context(), `INSERT INTO apps (account_id, slug, org_id) VALUES ($1, $2, $3) RETURNING id::text`, other, second, testOrg).Scan(&secondID); err != nil {
		t.Fatal(err)
	}
	callers := []api.SandboxPrivateCaller{{App: companyOrgApps, Environment: "default"}, {App: second, Environment: "default"}}
	reversed := []api.SandboxPrivateCaller{callers[1], callers[0]}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range 40 {
		// Two accounts: creations of one account already wait for each other.
		a := sandboxAdmission(agents.SandboxAdmission{Private: &api.SandboxPrivate{Callers: callers}, ReadableOrgApps: []string{companyAppID, secondID}})
		if i%2 == 1 {
			a.AccountID, a.Private = other, &api.SandboxPrivate{Callers: reversed}
		}
		wg.Go(func() {
			if _, err := s.CreateSandbox(ctx, a); err != nil {
				t.Errorf("session %d: %v", i, err)
			}
		})
	}
	wg.Wait()
	if reversed[0].App != second {
		t.Error("admission reordered the request")
	}
}

// adr: 20261225075804 §2 — what a tenant's session with app access saves is
// for that tenant's sessions and the account's own, no other tenant's.
func TestProtectedSavesOfTenants(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	const rival = "12345678-7777-7777-7777-777777777777"
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants (id, account_id, status) VALUES ($1, $2, 'active')`, rival, account); err != nil {
		t.Fatal(err)
	}
	app := &api.SandboxPrivate{Apps: []api.SandboxPrivateApp{{App: "billing", Environment: "default"}}}
	for _, tc := range []struct {
		name, savedBy string
		allowed       map[string]bool
	}{
		{"a tenant's", tenant, map[string]bool{"": true, tenant: true, rival: false}},
		{"the account's own", "", map[string]bool{"": true, tenant: false, rival: false}},
	} {
		profile := func(mode string) *agents.BrowserProfileClaim {
			return &agents.BrowserProfileClaim{Name: "p-" + tc.savedBy, Mode: mode, Max: 5}
		}
		writer := admitSandbox(t, s, agents.SandboxAdmission{Private: app, TenantID: tc.savedBy, Browser: true, BrowserProfile: profile(agents.BrowserProfileReadWrite)})
		snap, err := reserve(t, s, writer.ID, 100, 1<<20, time.Now().Add(time.Hour)) //nolint:contextcheck // the helper uses its own context.
		if err != nil {
			t.Fatal(err)
		}
		if err := s.CompleteSandboxSnapshot(ctx, snap.ID, 50, digest); err != nil {
			t.Fatal(err)
		}
		if got, err := s.SandboxSnapshot(ctx, account, snap.ID); err != nil || !got.RequiresAppRead || got.AppReadTenantID != tc.savedBy {
			t.Fatalf("%s snapshot: %+v, %v", tc.name, got, err)
		}
		// Admitted before the save, so only the read can refuse the rival.
		early := admitSandbox(t, s, agents.SandboxAdmission{Private: app, TenantID: rival, Browser: true, BrowserProfile: profile(agents.BrowserProfileReadOnly)})
		saveProfile(t, s, writer)
		if got, err := s.SessionBrowserProfile(ctx, early.ID); err != nil || !got.RestoreDenied {
			t.Errorf("%s profile, a tenant admitted before the save: %+v, %v", tc.name, got, err)
		}
		for who, allowed := range tc.allowed {
			for what, a := range map[string]agents.SandboxAdmission{
				"snapshot": {WorkspaceSnapshotID: snap.ID},
				"profile":  {Browser: true, BrowserProfile: profile(agents.BrowserProfileReadOnly)},
			} {
				a.TenantID, a.AppReadAllowed = who, true
				sb, err := s.CreateSandbox(ctx, sandboxAdmission(a))
				if allowed != (err == nil) || !allowed && !errors.Is(err, agents.ErrSandboxAppReadRequired) {
					t.Errorf("%s %s used by %q: %v, want allowed %v", tc.name, what, who, err, allowed)
				}
				if err != nil || what != "profile" {
					continue
				}
				if got, err := s.SessionBrowserProfile(ctx, sb.ID); err != nil || got.RestoreDenied {
					t.Errorf("%s profile read by %q: %+v, %v", tc.name, who, got, err)
				}
			}
		}
	}

	// Once the account's own app session saves into a tenant's profile, it may
	// hold the account's data, and the tenant loses it.
	shared := &agents.BrowserProfileClaim{Name: "p-" + tenant, Mode: agents.BrowserProfileReadWrite, Max: 5}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now()`); err != nil {
		t.Fatal(err)
	}
	saveProfile(t, s, admitSandbox(t, s, agents.SandboxAdmission{Private: app, Browser: true, BrowserProfile: shared}))
	a := sandboxAdmission(agents.SandboxAdmission{Browser: true, TenantID: tenant, AppReadAllowed: true,
		BrowserProfile: &agents.BrowserProfileClaim{Name: "p-" + tenant, Mode: agents.BrowserProfileReadOnly, Max: 5}})
	if _, err := s.CreateSandbox(ctx, a); !errors.Is(err, agents.ErrSandboxAppReadRequired) {
		t.Errorf("a profile with the account's own data, used by a tenant: %v", err)
	}
}

// saveProfile completes one save of the session's profile.
func saveProfile(t *testing.T, s *agents.Store, sb agents.Sandbox) {
	t.Helper()
	profile, err := s.SessionBrowserProfile(t.Context(), sb.ID)
	if err != nil {
		t.Fatal(err)
	}
	save, err := s.ReserveBrowserProfileSave(t.Context(), agents.BrowserProfileSaveReservation{SaveID: uuid.NewString(), AccountID: account,
		ProfileID: profile.ProfileID, SandboxID: sb.ID, MaxBytes: 100, QuotaBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteBrowserProfileSave(t.Context(), save.ID, sb.ID, 50, digest, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
}
