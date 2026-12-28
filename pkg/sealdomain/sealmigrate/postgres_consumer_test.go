package sealmigrate_test

import (
	"context"
	"math/rand/v2"
	"strconv"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sealdomain/sealmigrate"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestPostgresMigrateConsumer re-seals a consumer credential from the
// previous consumer identity to the current one through PostgreSQL
// (ADR-20261206150000 §2) and finds it current on a second run.
//
// adr: 20261206150000
func TestPostgresMigrateConsumer(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	previous, current := mustIdentity(t), mustIdentity(t)
	suffix := strconv.FormatInt(rand.Int64N(1<<40), 36)
	account, err := store.CreateAccount(ctx, "consumer-domain-"+suffix+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "consumer-domain-" + suffix, Type: state.AppTypeApp,
		Status: state.AppActive, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.PutConsumerCredentialField(ctx, state.ConsumerCredentialField{AccountID: account.ID, AppID: app.ID, Name: "api_key",
		Label: "API key", Required: true, Delivery: api.ConsumerCredentialDeliveryHeader}); err != nil {
		t.Fatal(err)
	}
	consumer, err := store.CreateAPIConsumer(ctx, account.ID, app.ID, "ref-"+suffix, "Ada")
	if err != nil {
		t.Fatal(err)
	}
	sealed := sealConsumerValue(t, previous, account.ID, consumer.ID, "api_key", "sk-live-123")
	if _, err := store.PutConsumerCredential(ctx, state.ConsumerCredential{AccountID: account.ID, AppID: app.ID, ConsumerID: consumer.ID,
		Name: "api_key", SealedValue: sealed, KeyID: previous.Recipient().String()}); err != nil {
		t.Fatal(err)
	}

	check, err := sealmigrate.CheckConsumer(ctx, store, current, []*agekey.Identity{previous})
	if err != nil || check.Pending < 1 {
		t.Fatalf("check = %+v, %v; want the credential pending", check, err)
	}
	report, err := sealmigrate.MigrateConsumer(ctx, store, current, []*agekey.Identity{previous})
	if err != nil {
		t.Fatal(err)
	}
	if report.Scanned < 1 || report.Resealed < 1 {
		t.Fatalf("report = %+v, want the credential re-sealed", report)
	}
	got, err := store.ConsumerCredentialSealed(ctx, account.ID, app.ID, consumer.ID, "api_key")
	if err != nil {
		t.Fatal(err)
	}
	ns, plain, err := secretbox.OpenBytes(current, got)
	if err != nil || ns != api.ConsumerCredentialNamespace(account.ID, consumer.ID, "api_key") || string(plain) != "sk-live-123" {
		t.Fatalf("current open = %q, %v", ns, err)
	}
	if _, _, err := secretbox.OpenBytes(previous, got); err == nil {
		t.Fatal("the previous identity still opens the re-sealed credential")
	}
	values, err := store.ListConsumerCredentials(ctx, account.ID, app.ID, consumer.ID)
	if err != nil || len(values) != 1 || values[0].KeyID != current.Recipient().String() {
		t.Fatalf("values = %+v, %v; want the current key id", values, err)
	}
	// A stale envelope no longer matches: the compare-and-swap leaves the row.
	if ok, err := store.ResealConsumerCredential(ctx, state.ConsumerSealedCredential{ConsumerID: consumer.ID, Name: "api_key", Sealed: sealed},
		[]byte("x"), "age1other"); err != nil || ok {
		t.Fatalf("stale reseal = %v, %v; want no write", ok, err)
	}
	again, err := sealmigrate.MigrateConsumer(ctx, store, current, []*agekey.Identity{previous})
	if err != nil || again.Resealed != 0 {
		t.Fatalf("second run = %+v, %v; want nothing re-sealed", again, err)
	}
	if after, err := sealmigrate.CheckConsumer(ctx, store, current, []*agekey.Identity{previous}); err != nil || after.Pending != 0 {
		t.Fatalf("check after = %+v, %v; want none pending", after, err)
	}
}
