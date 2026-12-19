//go:build !no_pg

// adr: 590
package apidserver_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/clonevalues"
	"github.com/onebox-faas/faas/pkg/apid/dataapimcp"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/state"
	mcpkeystore "github.com/onebox-faas/faas/pkg/state/dataapimcp"
)

// A full clone gives a Gregale Auth app fresh signing keys, holds its email
// provider and moves in-project production URLs to the stage, while
// production keeps its own values (ADR-590 amendment 2026-12-18).
func TestPGFullCloneTransformsAuthAndDataAPIValues(t *testing.T) {
	d := newDatabaseCloneFixture(t)
	ctx := t.Context()
	store := *d.f.Store()
	apps := *d.f.Apps()
	auth, api := apps[0], apps[1]
	d.withLogin(auth.ID, "auth")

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
		{auth.ID, "AUTH_JWT_SECRET", "5555555555555555"},
		{auth.ID, "AUTH_EVENTS_KEY", "6666666666666666"},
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
	for range 8 {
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
	for _, held := range []string{"AUTH_EMAIL_PROVIDER", "AUTH_EMAIL_API_KEY", "AUTH_EVENTS_KEY"} {
		if _, ok := staged[held]; ok {
			t.Fatalf("the stage kept %s", held)
		}
	}
	if got := staged["AUTH_JWT_SECRET"]; got.Key == "" || got.ValueHash == "5555555555555555" {
		t.Fatalf("stage AUTH_JWT_SECRET = %+v, want a fresh secret", got)
	}
	// A clone of this stage moves URLs off the stage's own hosts.
	stageHosts, err := (*d.f.Srv()).CloneProductionHostsForTest(ctx, state.ProjectEnvironmentCloneOperation{AccountID: d.acct.ID, ProjectID: d.project.ID, SourceEnvironment: "stage"})
	if err != nil {
		t.Fatal(err)
	}
	if stageHosts[strings.ToLower(stageAuth)] != auth.ID {
		t.Fatalf("hosts of a stage source = %v, want %s for the Auth app", stageHosts, stageAuth)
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

// A stage gets its own Data API MCP key: the stage's slot holds the new key's
// hash, apid holds the key sealed to the stage with production's subject and
// agent scopes, and production's key is untouched. An app whose tools are
// off loses the copied slot settings (ADR-590 amendment 2026-12-18).
func TestPGFullCloneIssuesTheStageItsOwnMCPKey(t *testing.T) {
	d := newDatabaseCloneFixture(t)
	ctx := t.Context()
	srv := *d.f.Srv()
	srv.ConfigureDataAPIMCPForTest(*d.f.Pool())
	store := *d.f.Store()
	apps := *d.f.Apps()
	off, on := apps[0], apps[1]
	d.withLogin(off.ID, "data_api")

	prodKey, prodHash, err := clonevalues.NewMCPKey()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := srv.SealDataAPIMCPKeyForTest(dataapimcp.Namespace(on.ID), []byte(prodKey))
	if err != nil {
		t.Fatal(err)
	}
	production := srv.DataAPIMCPKeysForTest("")
	if err := production.Put(ctx, d.acct.ID, on.ID, mcpkeystore.Key{Sealed: sealed, Subject: "agent-7", ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	const connection = "99999999-9999-4999-8999-999999999999"
	if err := production.PutAgentScope(ctx, d.acct.ID, on.ID, mcpkeystore.AgentScope{ConnectionID: connection, Name: "support-bot", Relations: []string{"orders"}}); err != nil {
		t.Fatal(err)
	}
	prodFingerprint, err := apidserver.CloneValueFingerprintForTest(prodHash)
	if err != nil {
		t.Fatal(err)
	}
	for _, app := range []string{on.ID, off.ID} {
		if err := store.UpsertAppSecretWithKidAndValueHashInScope(ctx, d.acct.ID, app, "production", clonevalues.MCPKeyHashSecret, "age1-test", prodFingerprint, []byte("sealed-hash")); err != nil {
			t.Fatal(err)
		}
	}

	op := d.admitted("stage", "mcp-key")
	current := d.step(op.OperationID)
	for range 8 {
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
	staged, err := srv.DataAPIMCPKeysForTest(stage.ID).Get(ctx, d.acct.ID, on.ID)
	if err != nil {
		t.Fatal("stage MCP key: ", err)
	}
	namespace, plain, err := srv.OpenDataAPIMCPKeyForTest(ctx, staged.Sealed)
	if err != nil || namespace != dataapimcp.EnvironmentNamespace(on.ID, stage.ID) || string(plain) == prodKey || staged.Subject != "agent-7" || !staged.ReadOnly {
		t.Fatalf("stage MCP key = %+v namespace %q, %v", staged, namespace, err)
	}
	sum := sha256.Sum256(plain)
	wantFingerprint, err := apidserver.CloneValueFingerprintForTest(hex.EncodeToString(sum[:]))
	if err != nil {
		t.Fatal(err)
	}
	secrets, err := store.ListAppSecretsInScope(ctx, d.acct.ID, on.ID, "stage")
	if err != nil {
		t.Fatal(err)
	}
	var stageHash string
	for _, secret := range secrets {
		if secret.Key == clonevalues.MCPKeyHashSecret {
			stageHash = secret.ValueHash
		}
	}
	if stageHash != wantFingerprint {
		t.Fatalf("stage slot hash fingerprint = %q, want the stage key's %q", stageHash, wantFingerprint)
	}
	if scope, err := srv.DataAPIMCPKeysForTest(stage.ID).AgentScope(ctx, d.acct.ID, on.ID, connection); err != nil || scope.Name != "support-bot" {
		t.Fatalf("stage agent scope = %+v, %v", scope, err)
	}
	if key, err := production.Get(ctx, d.acct.ID, on.ID); err != nil || string(key.Sealed) != string(sealed) {
		t.Fatalf("production MCP key changed: %v", err)
	}
	// The app whose tools are off gets no slot settings and no key.
	offSecrets, err := store.ListAppSecretsInScope(ctx, d.acct.ID, off.ID, "stage")
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range offSecrets {
		if secret.Key == clonevalues.MCPKeyHashSecret {
			t.Fatal("the stage kept the slot hash of an app without MCP data tools")
		}
	}
	if _, err := srv.DataAPIMCPKeysForTest(stage.ID).Get(ctx, d.acct.ID, off.ID); !errors.Is(err, mcpkeystore.ErrNotFound) {
		t.Fatalf("stage key for an app without tools: %v", err)
	}
}

// withLogin gives the fixture's managed database login of appID the access
// given: only a capture with a Data API or Auth login gets the value
// transform (ADR-590 amendment 2026-12-18).
func (d fullCloneFixture) withLogin(appID, access string) {
	d.t.Helper()
	tag, err := (*d.f.Pool()).Exec(d.t.Context(), `UPDATE managed_postgres_bindings SET access = $2 WHERE app_id = $1 AND environment_key = 'DATABASE_URL'`, appID, access)
	if err != nil || tag.RowsAffected() != 1 {
		d.t.Fatalf("give %s a %s login: %v (%d rows)", appID, access, err, tag.RowsAffected())
	}
}
