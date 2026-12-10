package state_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
)

// checkAPIConsumerEmailNotices runs the ADR-20261209184217 §5 notice
// contract: only breaking deploys accepted after the seller turned consumer
// email on are queued, for active consumers with a verified address who did
// not unsubscribe; a consumer gets at most one email a UTC day, and a
// claimed digest is not claimed again until its lease ends.
func checkAPIConsumerEmailNotices(t *testing.T, ctx context.Context, st state.Store, accountID, appID string) {
	t.Helper()
	signups := st.(state.APIConsumerSignupStore)
	identities := st.(state.APIConsumerIdentityStore)
	emails := st.(state.APIConsumerEmailStore)
	notices := st.(state.APIConsumerEmailNoticeStore)
	gate := st.(state.MCPContractStore)
	free, err := st.(state.APIConsumerPlanStore).CreateAPIConsumerPlan(ctx, state.APIConsumerPlan{AccountID: accountID, AppID: appID, Name: "free"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signups.PutAPIConsumerSignupSettings(ctx, state.APIConsumerSignupSettings{AppID: appID, AccountID: accountID, Enabled: true,
		Provider: state.APIConsumerSignupProviderStripe, PlanIDs: []string{free.ID}, KeyScopes: []string{"write"}, DisplayName: "Tools",
		DailyLimit: 10, FreePlanID: free.ID, OAuthConsumers: true}); err != nil {
		t.Fatal(err)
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
	ada := enroll("u1", "ada@example.com", true)
	enroll("u2", "bob@example.com", false)
	cy := enroll("u3", "cy@example.com", true)
	if err := emails.OptOutAPIConsumerEmail(ctx, appID, cy.ConsumerID); err != nil {
		t.Fatal(err)
	}

	listing := state.MCPListing{AccountID: accountID, AppID: appID, Title: "Tools", Endpoint: "https://tools.example/mcp",
		Tools: []state.MCPListingTool{}, Contract: json.RawMessage(`{"tools":[{"name":"search"}]}`), ContractSHA256: contractSHA('a')}
	if _, err := st.(state.MCPListingStore).PutMCPListing(ctx, listing); err != nil {
		t.Fatal(err)
	}
	release := func(from, to byte) {
		t.Helper()
		d, err := st.CreateDeployment(ctx, state.Deployment{AppID: appID, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:notice-" + uuid.NewString(), Status: state.DeployPending})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := gate.CreateMCPContractOverride(ctx, state.MCPContractOverride{AppID: appID, AccountID: accountID, Reason: "change",
			CreatedBy: "user:" + accountID, ExpiresAt: time.Now().Add(time.Hour)}, 1); err != nil {
			t.Fatal(err)
		}
		if _, err := gate.RecordMCPContractCheck(ctx, state.MCPContractCheck{DeploymentID: d.ID, AppID: appID, AccountID: accountID,
			BaselineSHA256: contractSHA(from), CandidateSHA256: contractSHA(to), Candidate: json.RawMessage(`{"tools":[]}`),
			Verdict: state.MCPContractBreaking,
			Changes: json.RawMessage(`[{"tool":"search","path":"/tools/search","kind":"removed","severity":"breaking"}]`)},
			state.MCPContractClaims{Contract: state.MCPContractClaimAny}); err != nil {
			t.Fatal(err)
		}
		if err := st.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	queue := func(want int) {
		t.Helper()
		if n, err := notices.QueueAPIConsumerContractNotices(ctx, 10); err != nil || n != want {
			t.Fatalf("queued %d checks (%v), want %d", n, err, want)
		}
	}
	release('a', 'b')
	queue(0) // consumer email is off
	if err := emails.SetAPIConsumerEmail(ctx, accountID, appID, true); err != nil {
		t.Fatal(err)
	}
	queue(0) // accepted before consumer email was on
	release('b', 'c')
	queue(1)
	queue(0)

	now := time.Now().UTC().Add(time.Minute)
	today := now.Truncate(24 * time.Hour)
	claim := func(at, day time.Time) []state.APIConsumerEmailDigest {
		t.Helper()
		out, err := notices.ClaimAPIConsumerEmailDigests(ctx, at, day, 1000, 10, 5*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	digests := claim(now, today)
	if len(digests) != 1 || digests[0].ConsumerID != ada.ConsumerID || digests[0].Email != "ada@example.com" ||
		len(digests[0].Notices) != 1 || strings.Join(digests[0].Notices[0].Tools, ",") != "search" {
		t.Fatalf("digests = %+v", digests)
	}
	if again := claim(now, today); len(again) != 0 {
		t.Fatalf("claimed digest claimed again: %+v", again)
	}
	if err := notices.FinishAPIConsumerEmailNotices(ctx, []string{digests[0].Notices[0].ID}, "msg-1", now); err != nil {
		t.Fatal(err)
	}
	release('c', 'd')
	queue(1)
	if same := claim(now.Add(10*time.Minute), today); len(same) != 0 {
		t.Fatalf("second email the same day: %+v", same)
	}
	tomorrow := today.Add(24 * time.Hour)
	if next := claim(tomorrow.Add(time.Minute), tomorrow); len(next) != 1 || next[0].ConsumerID != ada.ConsumerID {
		t.Fatalf("next day digests = %+v", next)
	}
	// An unsubscribe after queueing skips what is still pending.
	release('d', 'e')
	queue(1)
	if err := emails.OptOutAPIConsumerEmail(ctx, appID, ada.ConsumerID); err != nil {
		t.Fatal(err)
	}
	if later := claim(tomorrow.Add(48*time.Hour), tomorrow.Add(48*time.Hour)); len(later) != 0 {
		t.Fatalf("digest for an unsubscribed consumer: %+v", later)
	}
	if n, err := notices.DeleteAPIConsumerEmailNotices(ctx, tomorrow.Add(72*time.Hour)); err != nil || n < 2 {
		t.Fatalf("deleted %d (%v), want the finished notices", n, err)
	}
}

// adr: 20261209184217
func TestMemStoreAPIConsumerEmailNotices(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkAPIConsumerEmailNotices(t, ctx, store, accountID, appID)
}

// adr: 20261209184217
func TestPgStoreAPIConsumerEmailNotices(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	checkAPIConsumerEmailNotices(t, ctx, store, accountID, appID)
}
