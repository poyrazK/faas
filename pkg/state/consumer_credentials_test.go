package state_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// checkConsumerCredentials runs the ADR-20261206150000 store contract:
// fields are capped per app, values exist only for declared fields of the
// app's own consumers, lists never return sealed values, and removing a
// field removes its values.
func checkConsumerCredentials(t *testing.T, ctx context.Context, st state.Store, accountID, appID string) {
	t.Helper()
	creds := st.(state.ConsumerCredentialStore)
	field := func(name string) state.ConsumerCredentialField {
		return state.ConsumerCredentialField{AccountID: accountID, AppID: appID, Name: name, Label: "Token " + name,
			HelpURL: "https://example.com/tokens", Required: true, Delivery: api.ConsumerCredentialDeliveryHeader}
	}
	if _, err := creds.PutConsumerCredentialField(ctx, state.ConsumerCredentialField{AccountID: accountID, AppID: appID,
		Name: "Bad-Name", Label: "x", Delivery: "header"}); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("invalid name: %v", err)
	}
	gh, err := creds.PutConsumerCredentialField(ctx, field("github_token"))
	if err != nil || gh.CreatedAt.IsZero() {
		t.Fatalf("put field = %+v, %v", gh, err)
	}
	for i := 1; i < api.ConsumerCredentialFieldsMax; i++ {
		if _, err := creds.PutConsumerCredentialField(ctx, field(fmt.Sprintf("f%d", i))); err != nil {
			t.Fatalf("put field %d: %v", i, err)
		}
	}
	var quota *state.QuotaError
	if _, err := creds.PutConsumerCredentialField(ctx, field("one_too_many")); !errors.As(err, &quota) ||
		quota.Kind != state.QuotaErrorKindConsumerCredentialFields || quota.Limit != api.ConsumerCredentialFieldsMax {
		t.Fatalf("field past the cap: %v", err)
	}
	// Replacing an existing field is not a new one.
	optional := field("github_token")
	optional.Required, optional.Delivery = false, api.ConsumerCredentialDeliveryFetch
	if got, err := creds.PutConsumerCredentialField(ctx, optional); err != nil || got.Required || got.Delivery != "fetch" {
		t.Fatalf("replace field at the cap = %+v, %v", got, err)
	}
	fields, err := creds.ListConsumerCredentialFields(ctx, accountID, appID)
	if err != nil || len(fields) != api.ConsumerCredentialFieldsMax || fields[0].Name != "f1" {
		t.Fatalf("list fields = %d %v", len(fields), err)
	}

	consumer, err := st.CreateAPIConsumer(ctx, accountID, appID, "ref-1", "Ada")
	if err != nil {
		t.Fatal(err)
	}
	value := state.ConsumerCredential{AccountID: accountID, AppID: appID, ConsumerID: consumer.ID, Name: "github_token",
		SealedValue: []byte("sealed-1"), KeyID: "age1key"}
	if _, err := creds.PutConsumerCredential(ctx, state.ConsumerCredential{AccountID: accountID, AppID: appID,
		ConsumerID: consumer.ID, Name: "undeclared", SealedValue: []byte("x")}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("value for an undeclared field: %v", err)
	}
	other, err := st.CreateApp(ctx, state.App{AccountID: accountID, Slug: "creds-other-" + appID[:8],
		Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 2, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := st.CreateAPIConsumer(ctx, accountID, other.ID, "ref-2", "Eve")
	if err != nil {
		t.Fatal(err)
	}
	stolen := value
	stolen.ConsumerID = foreign.ID
	if _, err := creds.PutConsumerCredential(ctx, stolen); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("value for another app's consumer: %v", err)
	}
	first, err := creds.PutConsumerCredential(ctx, value)
	if err != nil {
		t.Fatal(err)
	}
	value.SealedValue = []byte("sealed-2")
	second, err := creds.PutConsumerCredential(ctx, value)
	if err != nil || !second.CreatedAt.Equal(first.CreatedAt) || second.UpdatedAt.Before(first.UpdatedAt) {
		t.Fatalf("rotate = %+v, %v", second, err)
	}
	list, err := creds.ListConsumerCredentials(ctx, accountID, appID, consumer.ID)
	if err != nil || len(list) != 1 || list[0].Name != "github_token" || list[0].SealedValue != nil || list[0].KeyID != "age1key" {
		t.Fatalf("list values = %+v, %v", list, err)
	}
	if counts, err := creds.CountConsumerCredentials(ctx, accountID, appID); err != nil || counts["github_token"] != 1 || len(counts) != 1 {
		t.Fatalf("counts = %v, %v", counts, err)
	}
	if err := creds.DeleteConsumerCredential(ctx, accountID, other.ID, consumer.ID, "github_token"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("delete through another app: %v", err)
	}
	if err := creds.DeleteConsumerCredential(ctx, accountID, appID, consumer.ID, "github_token"); err != nil {
		t.Fatal(err)
	}
	if err := creds.DeleteConsumerCredential(ctx, accountID, appID, consumer.ID, "github_token"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	// Removing a field removes every value stored for it.
	if _, err := creds.PutConsumerCredential(ctx, value); err != nil {
		t.Fatal(err)
	}
	if err := creds.DeleteConsumerCredentialField(ctx, accountID, appID, "github_token"); err != nil {
		t.Fatal(err)
	}
	if list, err := creds.ListConsumerCredentials(ctx, accountID, appID, consumer.ID); err != nil || len(list) != 0 {
		t.Fatalf("values after the field went = %+v, %v", list, err)
	}
	if err := creds.DeleteConsumerCredentialField(ctx, accountID, appID, "github_token"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second field delete: %v", err)
	}
}

// adr: 20261206150000
func TestMemStoreConsumerCredentials(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkConsumerCredentials(t, ctx, store, accountID, appID)
}

// adr: 20261206150000
func TestPgStoreConsumerCredentials(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkConsumerCredentials(t, ctx, store, accountID, appID)
}
