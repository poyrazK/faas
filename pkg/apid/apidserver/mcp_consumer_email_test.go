package apidserver_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/billing/stripeinvoice"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209184217 — the seller turns consumer email on only with the
// server status release and only once sign-up is set up; the email's
// unsubscribe link shows a page that changes nothing, and its POST opts the
// consumer out, for that app only, with a token no one can forge.
func TestMCPConsumerEmailSettingAndUnsubscribe(t *testing.T) {
	withBillingKeys(t)
	e := apidserver.Setup(t, api.PlanHobby)
	srv, store := *e.S(), *e.Store()
	stripe := httptest.NewServer(&consumerSignupStripe{})
	defer stripe.Close()
	client := &stripeinvoice.Client{BaseURL: stripe.URL, HTTP: stripe.Client()}
	srv.StatementInvoices().Stripe = client
	srv.ConsumerSignup().Stripe = client
	srv.ConsumerSignup().UpgradeKey = bytes.Repeat([]byte{7}, 32)
	apidserver.MustSeedApp(t, e, "search")
	apidserver.MustSeedApp(t, e, "other")
	do := func(method, path string, body any, headers map[string]string, want int, out any) *httptest.ResponseRecorder {
		t.Helper()
		res := e.Do(t, method, path, body, headers)
		if res.Code != want {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, res.Code, want, res.Body)
		}
		if out != nil {
			if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
				t.Fatalf("decode: %v", err)
			}
		}
		return res
	}
	on, off := true, false
	do(http.MethodGet, "/v1/apps/search/consumer-email", nil, nil, http.StatusNotFound, nil)

	var plan api.APIConsumerPlanResponse
	do(http.MethodPost, "/v1/apps/search/consumer-plans", api.CreateAPIConsumerPlanRequest{Name: "pro", MaxUnitsPerMonth: 1000}, nil, http.StatusCreated, &plan)
	do(http.MethodPut, "/v1/account/billing-connections/stripe", api.PutBillingConnectionRequest{SecretKey: "rk_test_51abcdWXYZ"}, nil, http.StatusOK, nil)
	signup := api.PutConsumerSignupRequest{DisplayName: "Search", PlanIDs: []string{plan.ID}}
	do(http.MethodPut, "/v1/apps/search/consumer-signup", signup, nil, http.StatusOK, nil)

	var got api.MCPConsumerEmailResponse
	do(http.MethodGet, "/v1/apps/search/consumer-email", nil, nil, http.StatusOK, &got)
	if got.Enabled || got.App != "search" {
		t.Fatalf("default = %+v", got)
	}
	do(http.MethodPut, "/v1/apps/search/consumer-email", api.PutMCPConsumerEmailRequest{Enabled: &on}, nil, http.StatusForbidden, nil)
	do(http.MethodPut, "/v1/apps/search/consumer-email", api.PutMCPConsumerEmailRequest{Enabled: &off}, nil, http.StatusOK, nil)
	do(http.MethodPut, "/v1/apps/search/consumer-email", map[string]any{}, nil, http.StatusBadRequest, nil)
	srv.EnablePlatformFlagForAll(platformflags.MCPServerStatus)
	do(http.MethodPut, "/v1/apps/search/consumer-email", api.PutMCPConsumerEmailRequest{Enabled: &on}, nil, http.StatusOK, &got)
	// Saving the sign-up settings again keeps the email setting.
	do(http.MethodPut, "/v1/apps/search/consumer-signup", signup, nil, http.StatusOK, nil)
	do(http.MethodGet, "/v1/apps/search/consumer-email", nil, nil, http.StatusOK, &got)
	if !got.Enabled {
		t.Fatalf("consumer email lost on sign-up save: %+v", got)
	}

	var consumer api.APIConsumerResponse
	do(http.MethodPost, "/v1/apps/search/consumers", api.CreateAPIConsumerRequest{ExternalRef: "c1", Name: "C1"}, nil, http.StatusCreated, &consumer)
	app, err := store.AppBySlug(t.Context(), "search")
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.AppBySlug(t.Context(), "other")
	if err != nil {
		t.Fatal(err)
	}
	link, err := srv.ConsumerSignup().UnsubscribeURL(app, consumer.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil || u.Path != "/v1/consumer-email/search/unsubscribe" {
		t.Fatalf("link = %q (%v)", link, err)
	}
	var emails state.APIConsumerEmailStore = store
	public := map[string]string{"Authorization": ""}

	page := do(http.MethodGet, u.RequestURI(), nil, public, http.StatusOK, nil)
	if !strings.Contains(page.Body.String(), `<form method="post">`) {
		t.Fatalf("page = %s", page.Body)
	}
	if out, _ := emails.APIConsumerEmailOptedOut(t.Context(), app.ID, consumer.ID); out {
		t.Fatal("GET unsubscribed the consumer")
	}
	// A tampered token is refused.
	do(http.MethodPost, u.RequestURI()+"x", nil, public, http.StatusBadRequest, nil)

	// The token names its app, so the link keeps working after a rename (or
	// whatever slug the path carries) and never touches another app.
	done := do(http.MethodPost, "/v1/consumer-email/other/unsubscribe?"+u.RawQuery, nil, public, http.StatusOK, nil)
	if out, _ := emails.APIConsumerEmailOptedOut(t.Context(), other.ID, consumer.ID); out {
		t.Fatal("other app opted out")
	}
	if !strings.Contains(done.Body.String(), "You are unsubscribed") {
		t.Fatalf("done page = %s", done.Body)
	}
	if out, err := emails.APIConsumerEmailOptedOut(t.Context(), app.ID, consumer.ID); err != nil || !out {
		t.Fatalf("opted out = %v, %v", out, err)
	}
	do(http.MethodPost, u.RequestURI(), nil, public, http.StatusOK, nil)
}
