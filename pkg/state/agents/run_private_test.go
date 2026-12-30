package agents_test

// adr: 20261230130000 §3 — what a live run may reach privately, and what is
// recorded before it does.

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

var runPrivateGrant = &api.AgentPrivateAccess{Apps: []api.AgentPrivateApp{{App: "billing", ReadOnly: true}},
	Connectors: []api.AgentPrivateConnector{{Connector: "office", Services: []string{"db"}, ReadOnly: true, Trusted: true}}}

// privateRun starts a run on "node-1" of an agent with runPrivateGrant.
func privateRun(t *testing.T) (*pgxpool.Pool, *agents.Store, agents.RunPrivateDial) {
	t.Helper()
	pool, s := privateFixture(t)
	v := spec()
	v.CapabilityPolicy = &api.AgentCapabilityPolicy{Private: runPrivateGrant}
	if _, _, err := s.CreateAgent(t.Context(), account, "triage", "", v, 10); err != nil {
		t.Fatal(err)
	}
	run := admit(t, s, agents.Admission{})
	startRun(t, s, "node-1")
	return pool, s, agents.RunPrivateDial{RunID: run.ID, AccountID: account, NodeID: "node-1", Instance: "agent-" + run.ID, App: "billing"}
}

func TestRunPrivateAccess(t *testing.T) {
	pool, s, dial := privateRun(t)
	ctx := t.Context()
	got, err := s.RunPrivateAccess(ctx, dial)
	if err != nil || got.AgentName != "triage" || got.AppID != privateAppID || got.Taint != "" || got.Acted || !reflect.DeepEqual(got.Private, runPrivateGrant) {
		t.Fatalf("access %+v, %v", got, err)
	}
	// The grant is the gateway's to check; an app of nobody or another owner has no ID.
	for _, slug := range []string{"missing", "foreign", "company"} {
		d := dial
		d.App = slug
		if got, err := s.RunPrivateAccess(ctx, d); err != nil || got.AppID != "" {
			t.Errorf("%s: %+v, %v", slug, got, err)
		}
	}
	for name, change := range map[string]func(*agents.RunPrivateDial){
		"other node":     func(d *agents.RunPrivateDial) { d.NodeID = "node-2" },
		"stale instance": func(d *agents.RunPrivateDial) { d.Instance = "old" },
		"other account":  func(d *agents.RunPrivateDial) { d.AccountID = other },
		"not an id":      func(d *agents.RunPrivateDial) { d.RunID = "x" },
	} {
		d := dial
		change(&d)
		if _, err := s.RunPrivateAccess(ctx, d); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, tc := range []struct{ name, change, undo string }{
		{"held owner", `UPDATE accounts SET abuse_hold_at=now()`, `UPDATE accounts SET abuse_hold_at=NULL`},
		{"suspended owner", `UPDATE accounts SET status='suspended'`, `UPDATE accounts SET status='active'`},
		{"expired lease", `UPDATE agent_runs SET lease_expires_at=now()-interval '1 second'`, `UPDATE agent_runs SET lease_expires_at=now()+interval '1 minute'`},
		{"cancelled", `UPDATE agent_runs SET cancel_requested_at=now()`, `UPDATE agent_runs SET cancel_requested_at=NULL`},
		{"a judge", `INSERT INTO agent_run_overrides (run_id, account_id, models_only) SELECT id, account_id, true FROM agent_runs`, `DELETE FROM agent_run_overrides`},
	} {
		dbExec(t, pool, tc.change)
		if _, err := s.RunPrivateAccess(ctx, dial); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s: %v", tc.name, err)
		}
		if tc.name != "a judge" && tc.name != "held owner" && tc.name != "suspended owner" {
			if err := s.MarkRunPrivateAccess(ctx, dial, true, ""); !errors.Is(err, agents.ErrNotFound) {
				t.Errorf("%s: marked: %v", tc.name, err)
			}
		}
		dbExec(t, pool, tc.undo)
	}
	dbExec(t, pool, `UPDATE agent_runs SET input_untrusted=true`)
	if got, err := s.RunPrivateAccess(ctx, dial); err != nil || got.Taint != api.AgentRunTaintInput {
		t.Errorf("untrusted input: %+v, %v", got, err)
	}
	dbExec(t, pool, `UPDATE apps SET status='deleted'`)
	if got, err := s.RunPrivateAccess(ctx, dial); err != nil || got.AppID != "" {
		t.Errorf("a deleted app: %+v, %v", got, err)
	}
}

// A platform tenant's run reaches nothing private of the account.
func TestRunPrivateAccessOfATenantsRun(t *testing.T) {
	pool, s, dial := privateRun(t)
	dbExec(t, pool, `UPDATE agent_runs SET tenant_id=$1`, tenant)
	if _, err := s.RunPrivateAccess(t.Context(), dial); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

func TestMarkRunPrivateAccess(t *testing.T) {
	_, s, dial := privateRun(t)
	ctx := t.Context()
	expect := func(step string, acted bool, taint string, tainted int) {
		t.Helper()
		got, err := s.RunPrivateAccess(ctx, dial)
		if err != nil || got.Acted != acted || got.Taint != taint {
			t.Fatalf("%s: %+v, %v", step, got, err)
		}
		events, err := s.RunEvents(ctx, account, dial.RunID, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		var sources []string
		for _, e := range events.Events {
			var data struct{ Tool string }
			if e.Type == "tainted" {
				if err := json.Unmarshal(e.Data, &data); err != nil {
					t.Fatal(err)
				}
				sources = append(sources, data.Tool)
			}
		}
		if len(sources) != tainted || tainted == 1 && sources[0] != taint {
			t.Fatalf("%s: tainted events %v", step, sources)
		}
	}
	mark := func(acts bool, source string) {
		t.Helper()
		if err := s.MarkRunPrivateAccess(ctx, dial, acts, source); err != nil {
			t.Fatal(err)
		}
	}
	mark(true, "")
	expect("acted", true, "", 0)
	long := strings.Repeat("a", 80) + ".internal"
	mark(false, long)
	expect("read outside content", true, long[:64], 1)
	mark(true, "billing.internal")
	expect("the first source stays", true, long[:64], 1)
}

// A run that acted through a private call is not started again.
func TestPrivateCallStopsARestart(t *testing.T) {
	for _, acts := range []bool{false, true} {
		pool, s, dial := privateRun(t)
		if err := s.MarkRunPrivateAccess(t.Context(), dial, acts, "billing.internal"); err != nil {
			t.Fatal(err)
		}
		dbExec(t, pool, `UPDATE agent_runs SET lease_expires_at=now()-interval '1 second'`)
		if got, err := s.ExpireLeases(t.Context(), 2); err != nil || (got.Restarted == 1) == acts {
			t.Errorf("acts %v: %+v, %v", acts, got, err)
		}
	}
}

func TestTicketRunConnectorDial(t *testing.T) {
	_, s, dial := privateRun(t)
	ctx := t.Context()
	office, err := s.CreateSandboxConnector(ctx, account, "office", connectorDigest("office"), 9)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSandboxConnector(ctx, other, "theirs", connectorDigest("theirs"), 9); err != nil {
		t.Fatal(err)
	}
	dial.App, dial.Connector, dial.Service = "", "office", "db"
	if err := s.TicketRunConnectorDial(ctx, dial, connectorDigest("1")); err != nil {
		t.Fatal(err)
	}
	got, err := s.SandboxConnectorDialByTicket(ctx, connectorDigest("1"))
	if err != nil || got.ConnectorID != office.ID || got.AccountID != account || got.AgentRunID != dial.RunID || got.SandboxID != "" || got.Service != "db" {
		t.Errorf("ticket %+v, %v", got, err)
	}
	for i, name := range []string{"theirs", "missing"} {
		dial.Connector = name
		if err := s.TicketRunConnectorDial(ctx, dial, connectorDigest(fmt.Sprint("x", i))); !errors.Is(err, agents.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
