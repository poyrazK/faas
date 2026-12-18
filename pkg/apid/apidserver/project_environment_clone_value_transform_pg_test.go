//go:build !no_pg

// adr: 590
package apidserver_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/state"
)

// A full clone gives a Gregale Auth app fresh signing keys, holds its email
// provider and moves in-project production URLs to the stage, while
// production keeps its own values (ADR-590 amendment 2026-12-18).
func TestPGFullCloneTransformsAuthAndDataAPIValues(t *testing.T) {
	d := newFullCloneFixture(t, false)
	d.open(runtimeconfig.KeyFullEnvironmentClones, fullCloneAdmissionKey)
	ctx := t.Context()
	store := *d.f.Store()
	apps := *d.f.Apps()
	auth, api := apps[0], apps[1]

	// Values are set before admission, which fences the source configuration.
	hosts, err := (*d.f.Srv()).CloneProductionHostsForTest(ctx, state.ProjectEnvironmentCloneOperation{AccountID: d.acct.ID, ProjectID: d.project.ID, SourceEnvironment: "production"})
	if err != nil {
		t.Fatal(err)
	}
	var authHost string
	for host, appID := range hosts {
		if appID == auth.ID {
			authHost = host
		}
	}
	if authHost == "" {
		t.Fatalf("no production host for the Auth app: %v", hosts)
	}
	jwks := "https://" + authHost + "/auth/v1/.well-known/jwks.json"
	jwksHash, err := apidserver.CloneValueFingerprintForTest(jwks)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []struct{ app, key, hash string }{
		{auth.ID, "AUTH_JWT_KEY_11111111", "1111111111111111"},
		{auth.ID, "AUTH_JWT_SIGNER_11111111", "2222222222222222"},
		{auth.ID, "AUTH_EMAIL_PROVIDER", "3333333333333333"},
		{auth.ID, "AUTH_EMAIL_API_KEY", "4444444444444444"},
		{api.ID, "DATA_API_JWKS_URL", jwksHash},
	} {
		if err := store.UpsertAppSecretWithKidAndValueHashInScope(ctx, d.acct.ID, secret.app, "production", secret.key, "age1-test", secret.hash, []byte("sealed-"+secret.key)); err != nil {
			t.Fatal(secret.key, err)
		}
	}
	if err := store.UpsertAppEnvInScope(ctx, d.acct.ID, api.ID, "production", "DATA_API_AUTH_URL", "https://"+authHost+"/auth/v1"); err != nil {
		t.Fatal(err)
	}

	op := d.admitted("stage", "auth-values")
	current := d.step(op.OperationID)
	for range 4 {
		if current.Status == state.CloneOperationReady || current.ErrorCode != "" {
			break
		}
		current = d.step(op.OperationID)
	}
	if current.Status != state.CloneOperationReady {
		t.Fatalf("the clone did not publish: %+v", current)
	}
	stage, err := store.ProjectEnvironmentBySlug(ctx, d.acct.ID, d.project.ID, "stage")
	if err != nil {
		t.Fatal(err)
	}
	stageAuth := hostidentity.BuildEnvironmentHost(hostidentity.DeploySuffix(), stage.ID, auth.ID)

	secretKeys := func(appID, scope string) map[string]state.AppSecret {
		t.Helper()
		rows, err := store.ListAppSecretsInScope(ctx, d.acct.ID, appID, scope)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]state.AppSecret{}
		for _, row := range rows {
			out[row.Key] = row
		}
		return out
	}
	staged := secretKeys(auth.ID, "stage")
	if _, ok := staged["AUTH_JWT_KEY_11111111"]; ok {
		t.Fatal("the stage kept production's signing key")
	}
	var fresh, signer int
	for key := range staged {
		if strings.HasPrefix(key, "AUTH_JWT_KEY_") {
			fresh++
		}
		if strings.HasPrefix(key, "AUTH_JWT_SIGNER_") {
			signer++
		}
	}
	if fresh != 1 || signer != 1 {
		t.Fatalf("stage Auth secrets = %v, want one fresh key and its signer", staged)
	}
	for _, held := range []string{"AUTH_EMAIL_PROVIDER", "AUTH_EMAIL_API_KEY"} {
		if _, ok := staged[held]; ok {
			t.Fatalf("the stage kept %s", held)
		}
	}
	if got := secretKeys(api.ID, "stage")["DATA_API_JWKS_URL"]; got.ValueHash == jwksHash || got.Key == "" {
		t.Fatalf("stage DATA_API_JWKS_URL = %+v, want the stage URL", got)
	}
	want, err := apidserver.CloneValueFingerprintForTest("https://" + stageAuth + "/auth/v1/.well-known/jwks.json")
	if err != nil {
		t.Fatal(err)
	}
	if got := secretKeys(api.ID, "stage")["DATA_API_JWKS_URL"].ValueHash; got != want {
		t.Fatalf("stage DATA_API_JWKS_URL fingerprint = %s, want the stage URL's %s", got, want)
	}
	envs, err := store.ListAppEnvInScope(ctx, d.acct.ID, api.ID, "stage")
	if err != nil {
		t.Fatal(err)
	}
	var authURL string
	for _, env := range envs {
		if env.Key == "DATA_API_AUTH_URL" {
			authURL = env.Value
		}
	}
	if authURL != "https://"+stageAuth+"/auth/v1" {
		t.Fatalf("stage DATA_API_AUTH_URL = %q, want the stage Auth host %s", authURL, stageAuth)
	}
	// Production keeps its own values.
	production := secretKeys(auth.ID, "production")
	for _, key := range []string{"AUTH_JWT_KEY_11111111", "AUTH_JWT_SIGNER_11111111", "AUTH_EMAIL_PROVIDER", "AUTH_EMAIL_API_KEY"} {
		if _, ok := production[key]; !ok {
			t.Fatalf("production lost %s", key)
		}
	}
}
