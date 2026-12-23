package consumersignup

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// releaseHost answers the release check; every other Host method is unused
// here and panics through the nil embedded interface.
type releaseHost struct {
	Host
	store    state.Store
	released bool
	err      error
}

func (h releaseHost) Store() state.Store { return h.store }
func (h releaseHost) ServerStatusReleased(context.Context, string) (bool, error) {
	return h.released, h.err
}

// adr: 20261209184217 §5 — a release check that cannot read the account
// keeps the digest's claim (an error, retried after the lease) instead of
// skipping the notices for good; only a real no skips them.
func TestNoticeSendRetriesWhenReleaseUnreadable(t *testing.T) {
	mem := state.NewMemStore()
	ctx := t.Context()
	acct, err := mem.CreateAccount(ctx, "notices@example.com", "hobby")
	if err != nil {
		t.Fatal(err)
	}
	app, err := mem.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "search", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	digest := state.APIConsumerEmailDigest{AccountID: acct.ID, AppID: app.ID, ConsumerID: "c1", Email: "a@x.example",
		Notices: []state.APIConsumerEmailNotice{{ID: "n1"}}}
	sent := 0
	send := func(context.Context, ConsumerEmail) error { sent++; return nil }
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

	down := &Notices{Service: &Service{Host: releaseHost{store: mem, err: errors.New("db blip")}}, Send: send}
	if err := down.send(ctx, mem, digest, now); err == nil {
		t.Fatal("an unreadable release finished the digest")
	}
	off := &Notices{Service: &Service{Host: releaseHost{store: mem}}, Send: send}
	if err := off.send(ctx, mem, digest, now); err != nil {
		t.Fatalf("a real no: %v, want skipped", err)
	}
	if sent != 0 {
		t.Fatalf("sent %d emails without the release", sent)
	}
}

// adr: 20261209184217 §5 — the provider idempotency key is one per app,
// consumer and UTC day, so a digest claimed again after a lost finish, even
// with notices queued since, is not emailed twice.
func TestDigestMessageIDIsPerConsumerPerDay(t *testing.T) {
	morning := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
	evening := morning.Add(21 * time.Hour)
	id := digestMessageID("app", "c1", morning)
	if id != digestMessageID("app", "c1", evening) {
		t.Fatal("same day, different keys")
	}
	for _, other := range []string{digestMessageID("app", "c2", morning), digestMessageID("app2", "c1", morning),
		digestMessageID("app", "c1", morning.Add(24*time.Hour))} {
		if other == id {
			t.Fatal("key shared across consumer, app or day")
		}
	}
}
