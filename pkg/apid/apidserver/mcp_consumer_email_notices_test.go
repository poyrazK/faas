package apidserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/consumersignup"
	"github.com/onebox-faas/faas/pkg/billing/stripeinvoice"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209184217 — a breaking production deploy of an app with
// consumer email on reaches its verified consumers as one email naming the
// tool, with the changelog and a one-click unsubscribe link; a second tick
// sends nothing more.
func TestMCPConsumerEmailNoticeSent(t *testing.T) {
	withBillingKeys(t)
	e := apidserver.Setup(t, api.PlanHobby)
	srv, store, acct := *e.S(), *e.Store(), *e.Acct()
	stripe := httptest.NewServer(&consumerSignupStripe{})
	defer stripe.Close()
	client := &stripeinvoice.Client{BaseURL: stripe.URL, HTTP: stripe.Client()}
	srv.StatementInvoices().Stripe = client
	srv.ConsumerSignup().Stripe = client
	srv.ConsumerSignup().UpgradeKey = bytes.Repeat([]byte{7}, 32)
	srv.EnablePlatformFlagForAll(platformflags.MCPServerStatus)
	apidserver.MustSeedApp(t, e, "search")
	do := func(method, path string, body any, want int, out any) {
		t.Helper()
		res := e.Do(t, method, path, body, nil)
		if res.Code != want {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, res.Code, want, res.Body)
		}
		if out != nil {
			if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var plan api.APIConsumerPlanResponse
	do(http.MethodPost, "/v1/apps/search/consumer-plans", api.CreateAPIConsumerPlanRequest{Name: "pro", MaxUnitsPerMonth: 1000}, http.StatusCreated, &plan)
	do(http.MethodPut, "/v1/account/billing-connections/stripe", api.PutBillingConnectionRequest{SecretKey: "rk_test_51abcdWXYZ"}, http.StatusOK, nil)
	do(http.MethodPut, "/v1/apps/search/consumer-signup", api.PutConsumerSignupRequest{DisplayName: "Search Tools", PlanIDs: []string{plan.ID}},
		http.StatusOK, nil)
	var consumer api.APIConsumerResponse
	do(http.MethodPost, "/v1/apps/search/consumers", api.CreateAPIConsumerRequest{ExternalRef: "c1", Name: "C1"}, http.StatusCreated, &consumer)
	app, err := store.AppBySlug(t.Context(), "search")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, _, err := store.LinkAPIConsumerIdentity(ctx, state.APIConsumerIdentityLink{AccountID: acct.ID, AppID: app.ID,
		Issuer: "https://idp.example/", Subject: "u1", Email: "ada@example.com", EmailVerified: true, ConsumerID: consumer.ID}); err != nil {
		t.Fatal(err)
	}
	on := true
	do(http.MethodPut, "/v1/apps/search/consumer-email", api.PutMCPConsumerEmailRequest{Enabled: &on}, http.StatusOK, nil)
	if _, err := store.PutMCPListing(ctx, state.MCPListing{AccountID: acct.ID, AppID: app.ID, Title: "Search", Endpoint: "https://search.example/mcp",
		Tools: []state.MCPListingTool{}, Contract: json.RawMessage(`{"tools":[{"name":"search"}]}`),
		ContractSHA256: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:notice-" + uuid.NewString(), Status: state.DeployPending})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateMCPContractOverride(ctx, state.MCPContractOverride{AppID: app.ID, AccountID: acct.ID, Reason: "rename",
		CreatedBy: "user:" + acct.ID, ExpiresAt: time.Now().Add(time.Hour)}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordMCPContractCheck(ctx, state.MCPContractCheck{DeploymentID: d.ID, AppID: app.ID, AccountID: acct.ID,
		BaselineSHA256: strings.Repeat("a", 64), CandidateSHA256: strings.Repeat("b", 64), Candidate: json.RawMessage(`{"tools":[]}`),
		Verdict: state.MCPContractBreaking, Changes: json.RawMessage(`[{"tool":"search","path":"/tools/search","kind":"removed","severity":"breaking"}]`)},
		state.MCPContractClaims{Contract: state.MCPContractClaimAny}); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
		t.Fatal(err)
	}

	var sent []consumersignup.ConsumerEmail
	notices := &consumersignup.Notices{Service: srv.ConsumerSignup(), Log: slog.Default(), Interval: time.Minute,
		Send: func(_ context.Context, m consumersignup.ConsumerEmail) error { sent = append(sent, m); return nil }}
	for range 2 {
		if err := notices.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(sent) != 1 {
		t.Fatalf("sent %d emails, want 1: %+v", len(sent), sent)
	}
	m := sent[0]
	if m.To != "ada@example.com" || !strings.Contains(m.Subject, "Search Tools") || !strings.Contains(m.Text, "  - search\n") ||
		!strings.Contains(m.Text, "/v1/consumer-signup/search/listing/page") || m.MessageID == "" ||
		m.Headers["List-Unsubscribe-Post"] != "List-Unsubscribe=One-Click" ||
		!strings.Contains(m.Headers["List-Unsubscribe"], "/v1/consumer-email/search/unsubscribe?t=") {
		t.Fatalf("email = %+v", m)
	}
}
