// adr: 20270101090000 §3–§5 — what a session sent only grows under its lease;
// reaching its limit publishes once until the limit is raised; refusals
// publish once an hour, past the account's number, and not when it is off.
package agents_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxUploadAndRefusalEvents(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE published (kind text, data jsonb);
		DROP FUNCTION IF EXISTS publish_sandbox_event(uuid, text, jsonb);
		CREATE FUNCTION publish_sandbox_event(uuid, text, jsonb) RETURNS void LANGUAGE sql AS $$ INSERT INTO published VALUES ($2, $3) $$`)
	published := func(kind string) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM published WHERE kind=$1`, kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	sb := admitSandbox(t, s, agents.SandboxAdmission{NetworkMode: "web", UploadLimitMB: 5, OwnEgress: agents.SandboxOwnEgress{UploadLimitMB: 5}})
	claim, _, err := s.ClaimSandbox(ctx, "agentd", "tok-a", ttl, maxLive(5))
	if err != nil || claim.UploadLimitMB != 5 || claim.UploadSentBytes != 0 {
		t.Fatalf("claim = %d MiB, %d sent, %v", claim.UploadLimitMB, claim.UploadSentBytes, err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	record := func(token string, sent int64, reached bool) error {
		return s.RecordSandboxUpload(ctx, sb.ID, token, sent, reached, now)
	}
	check := func(sent int64, reached bool, events int) {
		t.Helper()
		got, err := s.Sandbox(ctx, account, sb.ID)
		if err != nil || got.UploadSentBytes != sent || (got.UploadLimitReachedAt != nil) != reached || published("sandbox.upload_limit_reached") != events {
			t.Fatalf("sent %d, reached %v, %d events, %v; want %d, %v, %d", got.UploadSentBytes, got.UploadLimitReachedAt, published("sandbox.upload_limit_reached"), err, sent, reached, events)
		}
	}
	if record("tok-b", 9, true) == nil {
		t.Fatal("another lease recorded the count")
	}
	for _, step := range []struct {
		sent    int64
		reached bool
		want    int64
		events  int
	}{{100, false, 100, 0}, {40, false, 100, 0}, {5 << 20, true, 5 << 20, 1}, {5 << 20, true, 5 << 20, 1}} {
		if err := record("tok-a", step.sent, step.reached); err != nil {
			t.Fatal(err)
		}
		check(step.want, step.reached, step.events)
	}
	// Raised, the session sends again, and the new limit publishes again.
	if err := s.MarkSandboxReady(ctx, sb.ID, "tok-a", "node-a", "sandbox-vm"); err != nil {
		t.Fatal(err)
	}
	if err := record("tok-a", 6<<20, false); err != nil {
		t.Fatal(err)
	}
	check(6<<20, false, 1)
	if err := record("tok-a", 8<<20, true); err != nil {
		t.Fatal(err)
	}
	check(8<<20, true, 2)

	refuse := func(n int, reason string, at time.Time) {
		t.Helper()
		var r agents.SandboxTrafficReport
		for range n {
			r.Refusals = append(r.Refusals, agents.SandboxTrafficRefusal{At: at, Host: "evil.example", Port: 443, Protocol: "tcp", Reason: reason})
		}
		if err := s.RecordSandboxTraffic(ctx, sb.ID, "tok-a", api.PlanHobby, r, at); err != nil {
			t.Fatal(err)
		}
	}
	wantAlerts := func(what string, n int) {
		t.Helper()
		if got := published("sandbox.connections_refused"); got != n {
			t.Fatalf("%s: %d refusal events, want %d", what, got, n)
		}
	}
	if n, err := s.SandboxNetworkAlerts(ctx, account); err != nil || n != api.SandboxRefusalAlertDefault {
		t.Fatalf("default = %d, %v", n, err)
	}
	refuse(api.SandboxRefusalAlertDefault-1, "policy", now)
	refuse(50, "budget", now) // busy, not refused
	wantAlerts("under the default", 0)
	refuse(1, "platform", now)
	wantAlerts("at the default", 1)
	var refusals, hosts int
	var host string
	if err := pool.QueryRow(ctx, `SELECT (data->>'refusals')::int, jsonb_array_length(data->'hosts'), data->'hosts'->0->>'host' FROM published WHERE kind='sandbox.connections_refused'`).
		Scan(&refusals, &hosts, &host); err != nil || refusals != api.SandboxRefusalAlertDefault || hosts != 2 || host != "evil.example" {
		t.Fatalf("event: %d refusals, %d hosts, first %q, %v", refusals, hosts, host, err)
	}
	refuse(30, "policy", now.Add(5*time.Minute))
	wantAlerts("again within the hour", 1)
	later := now.Add(2 * time.Hour)
	if err := s.PutSandboxNetworkAlerts(ctx, account, 0); err != nil {
		t.Fatal(err)
	}
	refuse(30, "policy", later)
	wantAlerts("turned off", 1)
	if err := s.PutSandboxNetworkAlerts(ctx, account, 31); err != nil {
		t.Fatal(err)
	}
	refuse(1, "policy", later)
	wantAlerts("past the account's own number", 2)
}

// A policy may hold only a limit, a change of it is a new revision, and a
// fork starts its own count under its source's limit.
func TestUploadLimitOfPoliciesAndForks(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	put := func(mb int) agents.NetworkPolicyInfo {
		t.Helper()
		p, err := s.PutNetworkPolicy(ctx, account, agents.NetworkPolicy{Name: "ci", UploadLimitMB: mb}, 1)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if a, b, c := put(5), put(5), put(6); a.Revision != 1 || b.Revision != 1 || c.Revision != 2 || c.UploadLimitMB != 6 {
		t.Fatalf("revisions %d, %d, %d of %d MiB", a.Revision, b.Revision, c.Revision, c.UploadLimitMB)
	}
	src, _ := startSource(t, pool, s)
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET network_mode='web', upload_limit_mb=7, own_upload_limit_mb=7, upload_sent_bytes=900 WHERE id=$1`, src.ID); err != nil {
		t.Fatal(err)
	}
	out, err := s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: src.ID, Count: 1, Kind: agents.SandboxEphemeral,
		ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Sandbox(ctx, account, out[0].ID); err != nil || got.UploadLimitMB != 7 || got.OwnEgress.UploadLimitMB != 7 || got.UploadSentBytes != 0 {
		t.Fatalf("fork = %d MiB, own %d, %d sent, %v", got.UploadLimitMB, got.OwnEgress.UploadLimitMB, got.UploadSentBytes, err)
	}
}
