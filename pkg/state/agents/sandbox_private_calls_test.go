// adr: 20270101075000 — private calls add up by minute, peer and port for the
// sessions that made or took them; refusals past the cap are counted, not
// listed; a session's account and an app's readers see their side only.
package agents_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxPrivateCalls(t *testing.T) {
	pool, s := privateFixture(t)
	ctx := t.Context()
	web := admitSandbox(t, s, agents.SandboxAdmission{Private: &api.SandboxPrivate{Group: "g", Name: "web"}})
	db := admitSandbox(t, s, agents.SandboxAdmission{Private: &api.SandboxPrivate{Group: "g", Name: "db"}})
	now := time.Now().UTC()
	minute := now.Truncate(time.Minute)
	toApp := agents.SandboxPrivateParty{SandboxID: web.ID, Direction: "out", Kind: "app", PeerID: privateAppID, Peer: "billing", Environment: "default", Port: 80}
	intoDB := agents.SandboxPrivateParty{SandboxID: db.ID, Direction: "in", Kind: "sandbox", PeerID: web.ID, Port: 5432}
	group := func(p agents.SandboxPrivateParty, ago time.Duration, calls int64) agents.SandboxPrivateCallGroup {
		return agents.SandboxPrivateCallGroup{SandboxPrivateCallKey: agents.SandboxPrivateCallKey{Minute: minute.Add(-ago), SandboxPrivateParty: p, Result: "allowed"},
			SandboxPrivateCallCounts: agents.SandboxPrivateCallCounts{Calls: calls, Responses2xx: calls, BytesUp: calls * 10, BytesDown: calls * 100}}
	}
	record := func(r agents.SandboxPrivateCallReport) {
		t.Helper()
		if err := s.RecordSandboxPrivateCalls(ctx, r, now); err != nil {
			t.Fatal(err)
		}
	}
	bad, gone := toApp, toApp
	bad.Kind, gone.SandboxID = "host", "12345678-9999-9999-9999-999999999999"
	record(agents.SandboxPrivateCallReport{Groups: []agents.SandboxPrivateCallGroup{group(toApp, 0, 1), group(toApp, 0, 2), group(toApp, time.Minute, 5),
		group(intoDB, 0, 1), group(bad, 0, 1), group(gone, 0, 1), group(toApp, 100*24*time.Hour, 1), group(toApp, 0, -4)}})
	record(agents.SandboxPrivateCallReport{Groups: []agents.SandboxPrivateCallGroup{group(toApp, 0, 4)}})

	// One row at a time pages through all of it.
	var got []string
	var after *agents.SandboxPrivateCallCursor
	for {
		rows, err := s.SandboxPrivateCalls(ctx, account, web.ID, after, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			break
		}
		g := rows[0]
		got = append(got, fmt.Sprintf("%d %s %s %s %d %d %d %d", int(minute.Sub(g.Minute).Minutes()), g.Direction, g.Peer, g.Environment, g.Calls, g.Responses2xx, g.BytesUp, g.BytesDown))
		after = &agents.SandboxPrivateCallCursor{Minute: g.Minute, ID: g.ID}
	}
	if fmt.Sprint(got) != fmt.Sprint([]string{"0 out billing default 7 7 70 700", "1 out billing default 5 5 50 500"}) {
		t.Fatalf("calls of the caller: %q", got)
	}
	if rows, err := s.SandboxPrivateCalls(ctx, account, db.ID, nil, 10); err != nil || len(rows) != 1 || rows[0].Peer != "web" || rows[0].PeerID != web.ID {
		t.Fatalf("calls of the called session: %+v, %v", rows, err)
	}
	if rows, err := s.SandboxPrivateCalls(ctx, other, web.ID, nil, 10); err != nil || len(rows) != 0 {
		t.Fatalf("another account read %+v, %v", rows, err)
	}
	if rows, err := s.AppSandboxCalls(ctx, privateAppID, nil, 1); err != nil || len(rows) != 1 || rows[0].SandboxID != web.ID || rows[0].Calls != 7 {
		t.Fatalf("calls of the app: %+v, %v", rows, err)
	}

	refusals := []agents.SandboxPrivateRefusal{{At: now, SandboxPrivateParty: toApp, Reason: "app_refuses", Attempts: 3}, {At: now, SandboxPrivateParty: toApp, Reason: "weird", Attempts: 1}}
	for i := range api.SandboxTrafficRefusalsMax {
		p := intoDB
		p.Port = i + 1
		refusals = append(refusals, agents.SandboxPrivateRefusal{At: now, SandboxPrivateParty: p, Reason: "not_running", Attempts: 1})
	}
	record(agents.SandboxPrivateCallReport{Refusals: refusals})
	record(agents.SandboxPrivateCallReport{Refusals: []agents.SandboxPrivateRefusal{{At: now, SandboxPrivateParty: intoDB, Reason: "port", Attempts: 1}}})
	newest, err := s.SandboxPrivateRefusals(ctx, account, db.ID, 0, 1)
	if err != nil || len(newest) != 1 || newest[0].Reason != "port" || newest[0].Peer != "web" {
		t.Fatalf("newest refusal %+v, %v", newest, err)
	}
	if rows, err := s.SandboxPrivateRefusals(ctx, account, web.ID, 0, 10); err != nil || len(rows) != 1 || rows[0].Attempts != 3 || rows[0].Reason != "app_refuses" {
		t.Fatalf("refusals of the caller: %+v, %v", rows, err)
	}
	if rows, err := s.AppSandboxRefusals(ctx, privateAppID, 0, 10); err != nil || len(rows) != 1 || rows[0].SandboxID != web.ID {
		t.Fatalf("refusals of the app: %+v, %v", rows, err)
	}
	if rows, err := s.SandboxPrivateRefusals(ctx, account, db.ID, 0, api.SandboxTrafficRefusalsMax+5); err != nil || len(rows) != api.SandboxTrafficRefusalsMax {
		t.Fatalf("%d refusals kept, %v", len(rows), err)
	}
	rows, err := s.SandboxPrivateCalls(ctx, account, db.ID, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	counted := int64(0)
	for _, g := range rows {
		if g.Result == "refused" {
			counted += g.Calls
			if g.PeerID != web.ID || g.Port != 0 {
				t.Errorf("counted refusals %+v", g)
			}
		}
	}
	if counted != 1 {
		t.Fatalf("%d refusals past the cap were counted, want 1", counted)
	}

	if _, err := pool.Exec(ctx, `UPDATE sandbox_private_calls SET expires_at=now()`); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.SandboxPrivateCalls(ctx, account, web.ID, nil, 10); err != nil || len(rows) != 0 {
		t.Fatalf("expired calls are read: %+v, %v", rows, err)
	}
	if n, err := s.PruneSandboxTraffic(ctx, 100); err != nil || n == 0 {
		t.Fatalf("pruned %d, %v", n, err)
	}
}
