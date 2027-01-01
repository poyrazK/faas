// adr: 20261228185458 §4 — a session's traffic adds up by minute, host and
// port under its lease; refusals past the cap are counted, not listed; both
// expire with the plan's retention and only their account reads them.
package agents_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxTraffic(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	// The fixture has no event bus: the refusals event publishes nothing.
	if _, err := pool.Exec(ctx, `CREATE OR REPLACE FUNCTION publish_sandbox_event(p_account uuid, p_type text, p_data jsonb) RETURNS void
		LANGUAGE sql AS $$ SELECT $$`); err != nil {
		t.Fatal(err)
	}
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
	reached, err := s.SandboxDestinations(ctx, account, sb.ID, 10)
	if err != nil || len(reached) != 1 || fmt.Sprint(reached[0]) != fmt.Sprint(agents.SandboxDestination{Host: "a.example", Port: 443, Protocol: "tcp", Connections: 12, BytesUp: 120, BytesDown: 1200}) {
		t.Fatalf("destinations = %+v, %v", reached, err)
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

	// Refusals of any protocol, and none with a name that is not plain text.
	record("tok-a", api.PlanHobby, agents.SandboxTrafficReport{Refusals: []agents.SandboxTrafficRefusal{
		{At: now, Host: "a\x00\xff", Port: 443, Protocol: "tcp", Reason: "no_hostname"}, {At: now, Host: "8.8.8.8", Port: 3478, Protocol: "udp", Reason: "policy"},
		{At: now, Host: "z.example", Port: 1, Protocol: "icmp", Reason: "policy"}}})
	if refused, err = s.SandboxTrafficRefusals(ctx, account, sb.ID, 0, 10); err != nil || len(refused) != 4 || refused[0].Protocol+refused[1].Protocol != "udptcp" &&
		refused[0].Protocol+refused[1].Protocol != "tcpudp" || refused[0].Host+refused[1].Host != "8.8.8.8" {
		t.Fatalf("refusals = %+v, %v", refused, err)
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
		rows[0].Connections != 17 { // 4 kept before, so 7 over the cap, and 10 dropped by the node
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

// adr: 20261228185458 §1 — a minute's rows are capped over all its reports,
// its totals stay right, and a name keeps the addresses behind it.
func TestSandboxTrafficCapAndAddresses(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web"})
	if _, _, err := s.ClaimSandbox(ctx, "agentd", "tok-a", ttl, maxLive(5)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	record := func(groups ...agents.SandboxTrafficGroup) {
		t.Helper()
		if err := s.RecordSandboxTraffic(ctx, sb.ID, "tok-a", api.PlanHobby, agents.SandboxTrafficReport{Groups: groups}, now); err != nil {
			t.Fatal(err)
		}
	}
	at := func(host string, port int, addresses ...string) agents.SandboxTrafficGroup {
		return agents.SandboxTrafficGroup{Minute: now, Host: host, Port: port, Protocol: "tcp", Result: "allowed", Connections: 1, Addresses: addresses}
	}
	record(at("a.example", 443, "8.8.8.8", "bad", "8.8.8.8"), at("a\xff", 443, "8.8.8.8"))
	record(at("a.example", 443, "8.8.4.4", "8.8.8.8"))
	reached, err := s.SandboxDestinations(ctx, account, sb.ID, 10)
	if err != nil || len(reached) != 1 || reached[0].Connections != 2 || strings.Join(reached[0].Addresses, " ") != "8.8.4.4 8.8.8.8" {
		t.Fatalf("destinations = %+v, %v", reached, err)
	}
	var web, ports []agents.SandboxTrafficGroup
	for i := range api.SandboxTrafficHostsPerMinute - 11 {
		web = append(web, at(fmt.Sprintf("h%03d.example", i), 443))
	}
	for i := range 20 {
		ports = append(ports, at("b.example", 5000+i, "9.9.9.9"))
	}
	record(web...)
	record(ports...) // ten fit
	record(at("b.example", 5000), at("a.example", 443, "1.1.1.1"))
	rows, err := s.SandboxTraffic(ctx, account, sb.ID, nil, 1000)
	if err != nil || len(rows) != api.SandboxTrafficHostsPerMinute+1 {
		t.Fatalf("%d rows, %v", len(rows), err)
	}
	var total int64
	for _, r := range rows {
		total += r.Connections
	}
	if o := rows[0]; o.Host != "" || o.Port != 0 || len(o.Addresses) != 0 || o.Connections != 11 || total != int64(3+len(web)+len(ports)+2) {
		t.Fatalf("overflow = %+v, %d connections in all", o, total)
	}
	if a := rows[1]; a.Host != "a.example" || a.Connections != 3 || strings.Join(a.Addresses, " ") != "1.1.1.1 8.8.4.4 8.8.8.8" {
		t.Fatalf("a.example = %+v", a)
	}
}

// adr: 20261228185458 §6 — a session keeps the rules it only reports beside
// its enforced policy, which is all its claim carries, and an update replaces
// both.
func TestSandboxReportOnlyRules(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web", EgressAllow: []string{"example.com"},
		EgressReportAllow: []string{"docs.example.com"}, EgressReportDeny: []string{"admin.example.com"}})
	check := func(allow, reportAllow, reportDeny string) {
		t.Helper()
		got, err := s.Sandbox(ctx, account, sb.ID)
		if err != nil || strings.Join(got.EgressAllow, ",") != allow || strings.Join(got.EgressReportAllow, ",") != reportAllow ||
			strings.Join(got.EgressReportDeny, ",") != reportDeny {
			t.Fatalf("session enforces %q, reports %q and %q, %v", got.EgressAllow, got.EgressReportAllow, got.EgressReportDeny, err)
		}
	}
	check("example.com", "docs.example.com", "admin.example.com")
	if _, _, err := s.UpdateSandboxNetwork(ctx, account, sb.ID, agents.SandboxNetworkChange{EgressAllow: []string{"docs.example.com"}}); err != nil {
		t.Fatal(err)
	}
	check("docs.example.com", "", "")
	claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok-a", ttl, maxLive(5))
	if err != nil || !found || len(claim.EgressAllow) != 1 || claim.EgressAllow[0] != "docs.example.com" {
		t.Fatalf("claim = %+v, %v, %v", claim.EgressAllow, found, err)
	}
}
