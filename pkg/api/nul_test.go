package api_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestJSONHasNUL(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"a":"b"}`:        false,
		`{"a":"\u0000"}`:   true,
		`{"a":"\\u0000"}`:  false,
		`{"a":"\\\u0000"}`: true,
		`{"\u0000":1}`:     true,
		`{"a":"\u0001\n"}`: false,
		`"\`:               false,
		``:                 false,
	} {
		if got := api.JSONHasNUL([]byte(raw)); got != want {
			t.Errorf("JSONHasNUL(%s) = %v, want %v", raw, got, want)
		}
	}
}

// A NUL in a value was stored and the app could then not start (r201).
func TestValuesRefuseNUL(t *testing.T) {
	for name, problem := range map[string]*api.Problem{
		"secret": (api.PutAppSecretRequest{Value: "a\x00b"}).Validate(100),
		"rotate": (api.RotateAppSecretRequest{Value: "a\x00b"}).Validate(100),
		"env":    (api.PutAppEnvRequest{Value: "a\x00b"}).Validate(100),

		"deploy entrypoint": (&api.CreateDeploymentOverrides{Entrypoint: []string{"a\x00b"}}).Validate(api.Limits{}),
		"deploy cmd":        (&api.CreateDeploymentOverrides{Cmd: []string{"a\x00b"}}).Validate(api.Limits{}),
		"deploy env":        (&api.CreateDeploymentOverrides{Env: map[string]string{"A": "a\x00b"}}).Validate(api.Limits{}),
	} {
		if problem == nil || problem.Status != http.StatusBadRequest {
			t.Errorf("%s: problem = %+v, want a 400", name, problem)
		}
	}
}

// CGI-style servers read x_faas_tenant_id as X-Faas-Tenant-Id (r193).
func TestUnderscoredTrustHeadersAreCleared(t *testing.T) {
	h := http.Header{}
	for _, name := range []string{"X_Faas_Tenant_Id", "x-faas_tenant-id", "X_Gregale_Plan", "gregale_x", "X_Forwarded_For", "X_Real_IP", "CF_Connecting_IP"} {
		h[name] = []string{"forged"}
	}
	h["X_Customer_Header"] = []string{"kept"}
	h["X-Forwarded-For"] = []string{"203.0.113.7"}
	api.ClearUnderscoredTrustHeaders(h)
	if len(h) != 2 || h["X_Customer_Header"] == nil || h["X-Forwarded-For"] == nil {
		t.Fatalf("headers left = %v", h)
	}
	h["x_faas_tenant_id"] = []string{"forged"}
	api.ClearGuestIdentityHeaders(h)
	if h["x_faas_tenant_id"] != nil {
		t.Fatal("ClearGuestIdentityHeaders kept the underscored identity")
	}
}
