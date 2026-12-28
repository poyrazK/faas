// adr: 20261205144951
package apidserver_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// The owner report and the app report list keys with a policy, never a
// value; ?status= filters and an unknown status is refused.
func TestSecretRotationReports(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct, ctx := *e.Store(), *e.Acct(), t.Context()
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "report-app", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertAppSecretWithClassInScope(ctx, acct.ID, app.ID, "default", "STRIPE_KEY", identity.Recipient().String(), "fingerprint-1", "", []byte("sealed-value")); err != nil {
		t.Fatal(err)
	}
	if rec := e.Do(t, http.MethodPut, "/v1/secret-rotation-policies", api.SetSecretRotationPolicyRequest{
		SecretRotationTarget: api.SecretRotationTarget{App: app.Slug, Key: "STRIPE_KEY"}, EveryDays: 30}, nil); rec.Code != http.StatusOK {
		t.Fatalf("set = %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/v1/secrets/rotation", "/v1/secrets/rotation?status=ok", "/v1/apps/report-app/secrets/rotation"} {
		rec := e.Do(t, http.MethodGet, path, nil, nil)
		var report api.SecretRotationReportResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &report) != nil || len(report.Items) != 1 {
			t.Fatalf("%s = %d %s", path, rec.Code, rec.Body)
		}
		if item := report.Items[0]; item.App != app.Slug || item.Key != "STRIPE_KEY" || item.Status != api.SecretRotationStatusOK || item.PolicySource != "key" || item.EveryDays != 30 {
			t.Fatalf("%s item = %+v", path, item)
		}
		if bytes.Contains(rec.Body.Bytes(), []byte("sealed-value")) || bytes.Contains(rec.Body.Bytes(), []byte("fingerprint-1")) {
			t.Fatalf("%s leaked a value or fingerprint: %s", path, rec.Body)
		}
	}
	if rec := e.Do(t, http.MethodGet, "/v1/secrets/rotation?status=overdue", nil, nil); rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"items":[]`)) {
		t.Fatalf("overdue filter = %d %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodGet, "/v1/secrets/rotation?status=late", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown status = %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodGet, "/v1/apps/report-app/secrets/rotation?scope=staging", nil, nil); rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"items":[]`)) {
		t.Fatalf("staging app report = %d %s", rec.Code, rec.Body)
	}
}
