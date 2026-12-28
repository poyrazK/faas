// adr: 20261228185458 §4 — a session's traffic adds up by minute, host and
// port under its lease; refusals past the cap are counted, not listed; both
// expire with the plan's retention and only their account reads them.
package agents_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxTraffic(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web"})
	if _, _, err := s.ClaimSandbox(ctx, "agentd", "tok-a", ttl, maxLive(5)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	minute := now.Truncate(time.Minute)
	group := func(host string, ago time.Duration, result string, n int64) agents.SandboxTrafficGroup {
		return agents.SandboxTrafficGroup{Minute: minute.Add(-ago), Host: host, Port: 443, Protocol: "tcp", Result: result, Connections: n, BytesUp: n * 10, BytesDown: n * 100}
	}
	record := func(token string, plan api.Plan, r agents.SandboxTrafficReport) {
		t.Helper()
		if err := s.RecordSandboxTraffic(ctx, sb.ID, token, plan, r, now); err != nil {
			t.Fatal(err)
		}
	}
	report := agents.SandboxTrafficReport{
		Groups: []agents.SandboxTrafficGroup{group("a.example", 0, "allowed", 1), group("a.example", 0, "allowed", 2), group("b.example", 0, "failed", 1),
			group("a.example", time.Minute, "allowed", 5), group("bad.example", 0, "refused", 1), group("old.example", 8*24*time.Hour, "allowed", 1)},
		Refusals: []agents.SandboxTrafficRefusal{{At: now, Host: "evil.example", Port: 443, Reason: "policy"},
			{At: now, Host: "x.example", Reason: "budget"}, {At: now, Host: "y.example", Reason: "weird"}}}
	record("tok-b", api.PlanHobby, report) // another replica's lease
	if rows, err := s.SandboxTraffic(ctx, account, sb.ID, nil, 10); err != nil || len(rows) != 0 {
		t.Fatalf("another lease kept %+v, %v", rows, err)
	}
	record("tok-a", api.PlanHobby, report)
	record("tok-a", api.PlanHobby, agents.SandboxTrafficReport{Groups: []agents.SandboxTrafficGroup{group("a.example", 0, "allowed", 4)}})

	// One row at a time pages through all of it.
	var got []string
	var after *agents.SandboxTrafficCursor
	for {
		rows, err := s.SandboxTraffic(ctx, account, sb.ID, after, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			break
		}
		g := rows[0]
		got = append(got, fmt.Sprintf("%d %s %s %d %d %d", int(minute.Sub(g.Minute).Minutes()), g.Host, g.Result, g.Connections, g.BytesUp, g.BytesDown))
		after = &agents.SandboxTrafficCursor{Minute: g.Minute, Host: g.Host, Port: g.Port, Protocol: g.Protocol, Result: g.Result}
	}
	want := []string{"0 a.example allowed 7 70 700", "0 b.example failed 1 10 100", "1 a.example allowed 5 50 500"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("traffic = %q\nwant %q", got, want)
	}
	refused, err := s.SandboxTrafficRefusals(ctx, account, sb.ID, 0, 10)
	if err != nil || len(refused) != 2 {
		t.Fatalf("refusals = %+v, %v", refused, err)
	}
	if next, err := s.SandboxTrafficRefusals(ctx, account, sb.ID, refused[0].ID, 10); err != nil || len(next) != 1 || next[0].ID != refused[1].ID {
		t.Fatalf("second page = %+v, %v", next, err)
	}
	const other = "00000000-0000-4000-8000-00000000beef"
	rows, err := s.SandboxTraffic(ctx, other, sb.ID, nil, 10)
	if err != nil || len(rows) != 0 {
		t.Fatalf("another account's read = %+v, %v", rows, err)
	}
	if refused, err = s.SandboxTrafficRefusals(ctx, other, sb.ID, 0, 10); err != nil || len(refused) != 0 {
		t.Fatalf("another account's refusals = %+v, %v", refused, err)
	}

	// Past the cap, refusals are counted in their minute.
	var many []agents.SandboxTrafficRefusal
	for i := range api.SandboxTrafficRefusalsMax + 3 {
		many = append(many, agents.SandboxTrafficRefusal{At: now, Host: fmt.Sprintf("r%d.example", i), Reason: "policy"})
	}
	record("tok-a", api.PlanHobby, agents.SandboxTrafficReport{Refusals: many, RefusalsDropped: 10})
	if refused, err = s.SandboxTrafficRefusals(ctx, account, sb.ID, 0, 5000); err != nil || len(refused) != api.SandboxTrafficRefusalsMax {
		t.Fatalf("%d refusals listed, %v; want %d", len(refused), err, api.SandboxTrafficRefusalsMax)
	}
	if rows, err = s.SandboxTraffic(ctx, account, sb.ID, nil, 1); err != nil || rows[0].Host != "" || rows[0].Result != api.SandboxTrafficRefused ||
		rows[0].Connections != 15 { // 2 kept before, so 5 over the cap, and 10 dropped by the node
		t.Fatalf("uncounted refusals = %+v, %v", rows, err)
	}

	// Expired rows are hidden at once and deleted by the next prune.
	if n, err := s.PruneSandboxTraffic(ctx, 1000); err != nil || n != 0 {
		t.Fatalf("a fresh log pruned %d rows, %v", n, err)
	}
	for _, table := range []string{"sandbox_traffic", "sandbox_traffic_refusals"} {
		if _, err := pool.Exec(ctx, "UPDATE "+table+" SET expires_at = now() - interval '1 second' WHERE host IN ('a.example', 'evil.example')"); err != nil {
			t.Fatal(err)
		}
	}
	if rows, err = s.SandboxTraffic(ctx, account, sb.ID, nil, 10); err != nil || len(rows) != 2 {
		t.Fatalf("after expiry = %+v, %v", rows, err)
	}
	if n, err := s.PruneSandboxTraffic(ctx, 1000); err != nil || n != 3 {
		t.Fatalf("pruned %d, %v; want 3", n, err)
	}
}
