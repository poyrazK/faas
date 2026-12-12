package internalmail

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261209094951

func TestPoolSMTPAddrs(t *testing.T) {
	got, err := parsePoolSMTPAddrs("new=127.0.0.1:2526|127.0.0.1:2527, established=[::1]:2528")
	if err != nil || len(got["new"]) != 2 || got["new"][1] != "127.0.0.1:2527" || len(got["established"]) != 1 || got["established"][0] != "[::1]:2528" {
		t.Fatal(got, err)
	}
	a, b := &recordingTransport{}, &recordingTransport{}
	rr := &RoundRobin{Transports: []Transport{a, b}}
	for range 4 {
		rr.Submit(t.Context(), Envelope{})
	}
	if len(a.envelopes) != 2 || len(b.envelopes) != 2 {
		t.Fatal("round robin uneven", len(a.envelopes), len(b.envelopes))
	}
	if got, err := parsePoolSMTPAddrs(""); err != nil || len(got) != 0 {
		t.Fatal("empty", got, err)
	}
	for _, bad := range []string{"new=192.0.2.1:25", "dedicated=127.0.0.1:2526", "new", "new=127.0.0.1:2526,new=127.0.0.1:2527", "new=127.0.0.1:2526|127.0.0.1:2526", "new=127.0.0.1:2526|"} {
		if _, err := parsePoolSMTPAddrs(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

// Tenant mail is admitted to a pool by the trust rule, goes to that pool's
// relay listener, and a warming pool holds recipients past its daily cap
// until the next UTC day.
func TestPGTenantPoolsAndWarmup(t *testing.T) {
	f := fixture(t)
	f.service.TenantsEnabled = func() bool { return true }
	f.service.TenantDomains = testTenantPolicy(f.resolver)
	f.service.Policy = &PolicyValue{}
	newRelay, establishedRelay := &recordingTransport{}, &recordingTransport{}
	f.service.PoolTransports = map[string]Transport{api.CustomerEmailPoolNew: newRelay, api.CustomerEmailPoolEstablished: establishedRelay}
	a, err := f.service.Tenant(t.Context(), "t-0000000000000000000000000000000a")
	if err != nil {
		t.Fatal(err)
	}
	domain, err := a.RegisterDomain(t.Context(), "customer.test")
	if err != nil {
		t.Fatal(err)
	}
	f.resolver.publish(domain.Records)
	if _, err := a.VerifyDomain(t.Context(), domain.ID); err != nil {
		t.Fatal(err)
	}
	send := func(ctx context.Context, key string, to ...string) MessageResponse {
		t.Helper()
		m, err := a.Submit(ctx, key, SendRequest{From: "orders@customer.test", To: to, Subject: "Order", Text: "Shipped"})
		if err != nil {
			t.Fatal(key, err)
		}
		return m
	}
	deliverAll := func() {
		t.Helper()
		f.delivery.Store(true)
		for range 20 {
			if !f.service.workerPass(t.Context(), 0, func(err error) { t.Fatal(err) }) {
				return
			}
		}
	}

	// No creation time, or a young account: the new pool.
	if m := send(t.Context(), "no-age", "one@example.net"); m.Pool != api.CustomerEmailPoolNew {
		t.Fatal("pool without an account age", m.Pool)
	}
	old := time.Now().Add(-60 * 24 * time.Hour)
	if m := send(withAccountCreated(t.Context(), time.Now()), "young", "two@example.net"); m.Pool != api.CustomerEmailPoolNew {
		t.Fatal("young account pool", m.Pool)
	}
	// Old enough but no sending record yet: still new.
	if m := send(withAccountCreated(t.Context(), old), "no-history", "three@example.net"); m.Pool != api.CustomerEmailPoolNew {
		t.Fatal("account without history", m.Pool)
	}
	deliverAll()
	if len(newRelay.envelopes) != 3 || len(establishedRelay.envelopes) != 0 || len(f.transport.envelopes) != 0 {
		t.Fatalf("relays new=%d established=%d default=%d", len(newRelay.envelopes), len(establishedRelay.envelopes), len(f.transport.envelopes))
	}

	// With a clean record of at least min_delivered (lowered to 3 here), an
	// old account is established. The cached decision is keyed by age, so a
	// different creation time re-evaluates.
	if err := f.service.Policy.Apply(json.RawMessage(`{"trust":{"min_delivered":3}}`)); err != nil {
		t.Fatal(err)
	}
	older := old.Add(-time.Hour)
	if m := send(withAccountCreated(t.Context(), older), "established", "four@example.net"); m.Pool != api.CustomerEmailPoolEstablished {
		t.Fatal("clean account not established", m.Pool)
	}
	deliverAll()
	if len(establishedRelay.envelopes) != 1 {
		t.Fatal("established mail not sent through the established relay")
	}

	// Warm-up: the new pool may submit 2 today; the rest wait for tomorrow.
	today := time.Now().UTC().Format(time.DateOnly)
	if err := f.service.Policy.Apply(json.RawMessage(fmt.Sprintf(`{"warmup":{"first_day_per_ip":2,"max_per_ip":8},"pools":{"new":{"ips":1,"warmup_started_on":%q}}}`, today))); err != nil {
		t.Fatal(err)
	}
	before := len(newRelay.envelopes)
	held := send(t.Context(), "warmup", "a@example.net", "b@example.net", "c@example.net")
	deliverAll()
	if sent := len(newRelay.envelopes) - before; sent != 2 {
		t.Fatalf("warming pool sent %d today, want its cap of 2", sent)
	}
	got, err := a.Store.Message(t.Context(), held.ID)
	if err != nil {
		t.Fatal(err)
	}
	waiting := 0
	for _, r := range got.Recipients {
		if r.Status == "queued" && r.Code == poolWarmupCode {
			waiting++
			var next time.Time
			if err := f.pool.QueryRow(t.Context(), "SELECT next_attempt_at FROM internal_mail_recipients WHERE id=$1", r.ID).Scan(&next); err != nil {
				t.Fatal(err)
			}
			if !next.Equal(nextUTCDay(time.Now())) || r.Attempts != 0 {
				t.Fatal("held recipient not scheduled for the next UTC day without an attempt", next, r.Attempts)
			}
		}
	}
	if waiting != 1 {
		t.Fatalf("%d recipients held by warm-up, want 1", waiting)
	}

	// An attempt that does not reach the relay (deferred, failed, expired)
	// gives its reservation back, so retries do not use up the day.
	reserved := func() int64 {
		var n int64
		if err := f.pool.QueryRow(t.Context(), "SELECT reserved FROM internal_mail_pool_days WHERE pool='new' AND day=(now() AT TIME ZONE 'UTC')::date").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if err := f.service.Policy.Apply(json.RawMessage(fmt.Sprintf(`{"warmup":{"first_day_per_ip":3,"max_per_ip":8},"pools":{"new":{"ips":1,"warmup_started_on":%q}}}`, today))); err != nil {
		t.Fatal(err)
	}
	isHeld, release, err := f.service.poolWarmupHeld(t.Context(), Message{Pool: api.CustomerEmailPoolNew})
	if err != nil || isHeld || release == nil || reserved() != 3 {
		t.Fatal("reservation under a raised cap", isHeld, err)
	}
	release()
	if reserved() != 2 {
		t.Fatal("an unused reservation was not given back", reserved())
	}
	for state, keeps := range map[string]bool{"submitted": true, "uncertain": true, "deferred": false, "failed": false, "expired": false, "queued": false} {
		if poolAttemptSubmitted(state) != keeps {
			t.Errorf("attempt ending %s keeps its reservation = %v, want %v", state, !keeps, keeps)
		}
	}
}
