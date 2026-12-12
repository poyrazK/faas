// adr: 20261204171327 §1, §2 — a session's locale, timezone and location
// are stored as admitted, read back, and copied to its forks; a proxy keeps
// the country it exits in.
package agents_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSessionLocaleRoundTrip(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	proxy, err := s.CreateEgressProxy(ctx, agents.NewEgressProxy{ID: uuid.NewString(), AccountID: account, Name: "berlin",
		Host: "proxy.example.com", Port: 3128, Scheme: "http", SealedURL: []byte("sealed"), AUPAcceptedBy: account, Max: 2, Country: "DE"})
	if err != nil || proxy.Country != "DE" {
		t.Fatalf("proxy = %+v, %v", proxy, err)
	}
	if ref, err := s.EgressProxyRef(ctx, account, "berlin"); err != nil || ref.ID != proxy.ID || ref.Country != "DE" {
		t.Fatalf("ref = %+v, %v", ref, err)
	}
	want := agents.SessionLocale{Locale: "de-DE", Timezone: "Europe/Berlin",
		Geo: &agents.Geolocation{Latitude: 52.52, Longitude: 13.405, AccuracyM: 100}}
	sb, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Browser: true, Locale: want}))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Sandbox(ctx, account, sb.ID)
	if err != nil || !sameStoredLocale(got.Locale, want) {
		t.Fatalf("read = %+v, %v", got.Locale, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE sandbox_sessions SET state='ready' WHERE id=$1", sb.ID); err != nil {
		t.Fatal(err)
	}
	forks, err := s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: sb.ID, Count: 1, Kind: sb.Kind,
		ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, PersistentMax: 10})
	if err != nil {
		t.Fatal(err)
	}
	if fork, err := s.Sandbox(ctx, account, forks[0].ID); err != nil || !sameStoredLocale(fork.Locale, want) {
		t.Fatalf("fork = %+v, %v", fork.Locale, err)
	}
	plain, err := s.CreateSandbox(ctx, sandboxAdmission(agents.SandboxAdmission{Browser: true}))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Sandbox(ctx, account, plain.ID); err != nil || !got.Locale.IsZero() {
		t.Fatalf("unset = %+v, %v", got.Locale, err)
	}
	// The CHECKs refuse what apid would: a half-set location, shell text.
	for _, q := range []string{
		"UPDATE sandbox_sessions SET geo_latitude=1 WHERE id=$1",
		"UPDATE sandbox_sessions SET locale='de;reboot' WHERE id=$1",
		"UPDATE sandbox_sessions SET timezone='$(x)' WHERE id=$1",
	} {
		if _, err := pool.Exec(ctx, q, plain.ID); err == nil {
			t.Errorf("%s was stored", q)
		}
	}
}

func sameStoredLocale(a, b agents.SessionLocale) bool {
	if a.Locale != b.Locale || a.Timezone != b.Timezone || (a.Geo == nil) != (b.Geo == nil) {
		return false
	}
	return a.Geo == nil || *a.Geo == *b.Geo
}
