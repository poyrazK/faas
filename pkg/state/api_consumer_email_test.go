package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
)

// checkAPIConsumerEmail runs the ADR-20261209184217 §5 store contract: an
// identity's email is verified only when its issuer said so, an unverified
// sign-in never replaces a verified address, the email setting survives a
// sign-up settings put, and an opt-out is per app and idempotent.
func checkAPIConsumerEmail(t *testing.T, ctx context.Context, st state.Store, accountID, appID string) {
	t.Helper()
	signups := st.(state.APIConsumerSignupStore)
	identities := st.(state.APIConsumerIdentityStore)
	links := st.(state.APIConsumerIdentityLinkStore)
	emails := st.(state.APIConsumerEmailStore)
	plans := st.(state.APIConsumerPlanStore)
	if _, err := emails.APIConsumerEmailEnabled(ctx, accountID, appID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("setting without sign-up: %v", err)
	}
	if err := emails.SetAPIConsumerEmail(ctx, accountID, appID, true); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("set without sign-up: %v", err)
	}
	free, err := plans.CreateAPIConsumerPlan(ctx, state.APIConsumerPlan{AccountID: accountID, AppID: appID, Name: "free"})
	if err != nil {
		t.Fatal(err)
	}
	settings := state.APIConsumerSignupSettings{AppID: appID, AccountID: accountID, Enabled: true, Provider: state.APIConsumerSignupProviderStripe,
		PlanIDs: []string{free.ID}, KeyScopes: []string{"write"}, DisplayName: "Tools", DailyLimit: 10, FreePlanID: free.ID, OAuthConsumers: true}
	if _, err := signups.PutAPIConsumerSignupSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	if on, err := emails.APIConsumerEmailEnabled(ctx, accountID, appID); err != nil || on {
		t.Fatalf("default setting = %v, %v", on, err)
	}
	if err := emails.SetAPIConsumerEmail(ctx, accountID, appID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := signups.PutAPIConsumerSignupSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	if on, err := emails.APIConsumerEmailEnabled(ctx, accountID, appID); err != nil || !on {
		t.Fatalf("setting after sign-up put = %v, %v; want on", on, err)
	}

	minute := time.Now().UTC().Truncate(time.Minute)
	enroll := func(subject, email string, verified bool) state.APIConsumerIdentity {
		t.Helper()
		id, _, _, err := identities.EnrollAPIConsumerIdentity(ctx, state.APIConsumerEnrollment{AccountID: accountID, AppID: appID,
			Issuer: "https://idp.example/", Subject: subject, Email: email, EmailVerified: verified, EffectiveFrom: minute,
			DayStart: minute.Truncate(24 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if id := enroll("u1", "ada@example.com", false); id.EmailVerified {
		t.Fatalf("unverified enrollment = %+v", id)
	}
	if id := enroll("u1", "ada@example.com", true); !id.EmailVerified || id.Email != "ada@example.com" {
		t.Fatalf("verified sign-in = %+v", id)
	}
	if id := enroll("u1", "mallory@example.com", false); !id.EmailVerified || id.Email != "ada@example.com" {
		t.Fatalf("unverified sign-in replaced a verified address: %+v", id)
	}
	if id := enroll("u1", "ada@new.example", true); !id.EmailVerified || id.Email != "ada@new.example" {
		t.Fatalf("new verified address = %+v", id)
	}
	if id := enroll("u2", "", true); id.EmailVerified {
		t.Fatalf("verified without an address = %+v", id)
	}
	u3 := enroll("u3", "cy@example.com", true)
	if !u3.EmailVerified {
		t.Fatalf("new verified enrollment = %+v", u3)
	}

	// A link refreshes the address the same way.
	keyed, err := st.CreateAPIConsumer(ctx, accountID, appID, "keyed", "Keyed")
	if err != nil {
		t.Fatal(err)
	}
	linked, _, err := links.LinkAPIConsumerIdentity(ctx, state.APIConsumerIdentityLink{AccountID: accountID, AppID: appID,
		Issuer: "https://idp.example/", Subject: "u4", Email: "dee@example.com", EmailVerified: true, ConsumerID: keyed.ID})
	if err != nil || !linked.EmailVerified {
		t.Fatalf("link = %+v, %v", linked, err)
	}

	if out, err := emails.APIConsumerEmailOptedOut(ctx, appID, u3.ConsumerID); err != nil || out {
		t.Fatalf("opted out before = %v, %v", out, err)
	}
	for range 2 {
		if err := emails.OptOutAPIConsumerEmail(ctx, appID, u3.ConsumerID); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := emails.APIConsumerEmailOptedOut(ctx, appID, u3.ConsumerID); err != nil || !out {
		t.Fatalf("opted out after = %v, %v", out, err)
	}
	if err := emails.OptOutAPIConsumerEmail(ctx, uuid.NewString(), u3.ConsumerID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("opt out on another app: %v", err)
	}
	if err := emails.OptOutAPIConsumerEmail(ctx, appID, uuid.NewString()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("opt out of an unknown consumer: %v", err)
	}
}

// adr: 20261209184217
func TestMemStoreAPIConsumerEmail(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkAPIConsumerEmail(t, ctx, store, accountID, appID)
}

// adr: 20261209184217
func TestPgStoreAPIConsumerEmail(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkAPIConsumerEmail(t, ctx, store, accountID, appID)
}
