package apidserver

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customeremail"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// adr: 20261209094951 — a keyless email binding lets an app's instances in
// one environment send with a gregale:email workload token; without the
// binding, from another environment or with another audience the token is
// refused, and it never reaches the account-wide routes.
func TestCustomerEmailKeylessBinding(t *testing.T) {
	e := setup(t, api.PlanPro)
	f, sock := startFakeMaild(t)
	e.s.customerEmailClient = customeremail.New(sock, fakeMaildTenantToken)
	ctx := t.Context()
	if rec := e.do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "web"}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("create app: %d %s", rec.Code, rec.Body.String())
	}
	app, err := e.s.store.AppBySlug(ctx, "web")
	if err != nil {
		t.Fatal(err)
	}
	dep, err := e.s.store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		ImageDigest: "sha256:" + uuid.NewString(), Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	instance, err := e.s.store.CreateInstanceWithMode(ctx, app.ID, dep.ID, string(state.StateRunning), 256, "default-local", "", "")
	if err != nil {
		t.Fatal(err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := workloadidentity.NewSigner(key, workloadidentity.DefaultIssuer, "email-test", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if e.s.workloadVerifier, err = workloadidentity.NewVerifier(signer.JWKS(), workloadidentity.DefaultIssuer); err != nil {
		t.Fatal(err)
	}
	token := func(environment, audience string) map[string]string {
		t.Helper()
		tok, err := signer.MintEnvironment(time.Now(), e.acct.ID, app.ID, instance.ID, environment, audience)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]string{"Authorization": "Bearer " + tok.AccessToken, "Idempotency-Key": "welcome-1"}
	}
	send := api.SendEmailRequest{From: "hello@shop.test", To: []string{"new@example.org"}, Subject: "Welcome", Text: "Hi"}
	sendAs := func(headers map[string]string) (int, string) {
		t.Helper()
		rec := e.do(t, http.MethodPost, "/v1/email/messages", send, headers)
		return rec.Code, rec.Body.String()
	}
	production := token("production", workloadidentity.EmailAudience)

	if code, body := sendAs(production); code != http.StatusForbidden || !strings.Contains(body, CodeEmailBindingMissing) {
		t.Fatalf("send before binding: %d %s", code, body)
	}
	rec := e.do(t, http.MethodPut, "/v1/email/bindings/web/production", nil, nil)
	var binding api.EmailBinding
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &binding) != nil || binding.App != "web" || binding.Environment != "production" {
		t.Fatalf("bind: %d %s", rec.Code, rec.Body.String())
	}
	// "default" is the production lane; binding it again changes nothing.
	if rec := e.do(t, http.MethodPut, "/v1/email/bindings/web/default", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("bind again: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.do(t, http.MethodGet, "/v1/email/bindings?app=web", nil, nil)
	var list api.ListEmailBindingsResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Bindings) != 1 || list.Bindings[0].Environment != "production" {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}

	if code, body := sendAs(production); code != http.StatusAccepted {
		t.Fatalf("keyless send: %d %s", code, body)
	}
	f.mu.Lock()
	lastKey := f.keys[len(f.keys)-1]
	f.mu.Unlock()
	if lastKey == "welcome-1" || !strings.HasPrefix(lastKey, "binding:") {
		t.Fatalf("workload Idempotency-Key reached maild unscoped: %q", lastKey)
	}
	// Another audience, or an environment the instance doesn't run, is refused.
	if code, body := sendAs(token("production", workloadidentity.BindingsAudience)); code != http.StatusUnauthorized {
		t.Fatalf("bindings-audience token: %d %s", code, body)
	}
	if code, body := sendAs(token("staging", workloadidentity.EmailAudience)); code != http.StatusForbidden {
		t.Fatalf("staging token on a production instance: %d %s", code, body)
	}
	// The token reaches only the send routes: account-wide ones want a key.
	if rec := e.do(t, http.MethodGet, "/v1/email/domains", nil, production); rec.Code < 400 {
		t.Fatalf("workload token listed domains: %d %s", rec.Code, rec.Body.String())
	}

	if rec := e.do(t, http.MethodDelete, "/v1/email/bindings/web/production", nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unbind: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(t, http.MethodDelete, "/v1/email/bindings/web/production", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unbind twice: %d %s", rec.Code, rec.Body.String())
	}
	if code, body := sendAs(production); code != http.StatusForbidden || !strings.Contains(body, CodeEmailBindingMissing) {
		t.Fatalf("send after unbinding: %d %s", code, body)
	}
	if rec := e.do(t, http.MethodPut, "/v1/email/bindings/web/__all__", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("reserved environment: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(t, http.MethodPut, "/v1/email/bindings/nope/production", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown app: %d %s", rec.Code, rec.Body.String())
	}
}
