// adr: 590
package clonevalues_test

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"

	"github.com/onebox-faas/faas/pkg/apid/clonevalues"
)

func TestPlan(t *testing.T) {
	now := time.Unix(1797600000, 0)
	hosts := map[string]string{"auth.apps.example.com": "env-x-auth.deploy.example.com", "login.shop.com": "env-x-auth.deploy.example.com"}
	secrets := map[string]string{
		"AUTH_EXTERNAL_URL": "https://auth.apps.example.com",
		"AUTH_SITE_URL":     "https://shop.com/welcome",
		"DATA_API_JWKS_URL": "https://login.shop.com/auth/v1/.well-known/jwks.json",
		"DATA_API_ISSUER":   "https://auth.apps.example.com:8443",
	}
	fingerprint := func(value string) string { return "h:" + value }
	hash := func(key string) string {
		if v, ok := secrets[key]; ok {
			return fingerprint(v)
		}
		return ""
	}
	key := func() (string, string, error) { return "0A1B2C3D", `{"kty":"EC"}`, nil }
	for _, tc := range []struct {
		name string
		app  clonevalues.App
		want clonevalues.Change
	}{
		{"plain app is unchanged",
			clonevalues.App{Variables: map[string]string{"PORT": "8080", "AUTH_EMAIL_PROVIDER": "resend"}, Secrets: []string{"AUTH_EMAIL_API_KEY"}},
			clonevalues.Change{Variables: map[string]string{}, Secrets: map[string]string{}}},
		{"auth app gets a fresh key and no providers",
			clonevalues.App{Secrets: []string{"AUTH_JWT_KEY_11111111", "AUTH_JWT_SIGNER_11111111", "AUTH_JWT_KEY_22222222", "AUTH_EMAIL_PROVIDER",
				"AUTH_EMAIL_FROM", "AUTH_EMAIL_API_KEY", "GOTRUE_SMS_PROVIDER", "GOTRUE_SMS_TWILIO_AUTH_TOKEN", "GOTRUE_EXTERNAL_PHONE_ENABLED",
				"AUTH_EXTERNAL_URL", "AUTH_SITE_URL", "AUTH_SAML_PRIVATE_KEY", "AUTH_JWT_SECRET", "AUTH_EVENTS_KEY"}},
			clonevalues.Change{Variables: map[string]string{},
				Secrets: map[string]string{"AUTH_JWT_KEY_0A1B2C3D": `{"kty":"EC"}`, "AUTH_JWT_SIGNER_0A1B2C3D": "1797600000",
					"AUTH_EXTERNAL_URL": "https://env-x-auth.deploy.example.com", "AUTH_JWT_SECRET": stageJWTSecret},
				DropSecrets: []string{"AUTH_EMAIL_API_KEY", "AUTH_EMAIL_FROM", "AUTH_EMAIL_PROVIDER", "AUTH_EVENTS_KEY", "AUTH_JWT_KEY_11111111", "AUTH_JWT_KEY_22222222",
					"AUTH_JWT_SIGNER_11111111", "GOTRUE_EXTERNAL_PHONE_ENABLED", "GOTRUE_SMS_PROVIDER", "GOTRUE_SMS_TWILIO_AUTH_TOKEN"}}},
		{"auth app without signing keys gets its own JWT secret and no providers",
			clonevalues.App{Secrets: []string{"AUTH_JWT_SECRET", "AUTH_EMAIL_PROVIDER", "AUTH_EMAIL_API_KEY"}},
			clonevalues.Change{Variables: map[string]string{}, Secrets: map[string]string{"AUTH_JWT_SECRET": stageJWTSecret},
				DropSecrets: []string{"AUTH_EMAIL_API_KEY", "AUTH_EMAIL_PROVIDER"}}},
		{"auth delivery settings held as variables too, test codes kept",
			clonevalues.App{Variables: map[string]string{"GOTRUE_EXTERNAL_PHONE_ENABLED": "true", "GOTRUE_SMS_TEST_OTP": "12025550142:123456", "PORT": "8080"},
				Secrets: []string{"AUTH_JWT_SECRET", "GOTRUE_SMS_PROVIDER", "GOTRUE_SMS_TEST_OTP_VALID_UNTIL"}},
			clonevalues.Change{Variables: map[string]string{}, Secrets: map[string]string{"AUTH_JWT_SECRET": stageJWTSecret},
				DropVariables: []string{"GOTRUE_EXTERNAL_PHONE_ENABLED"}, DropSecrets: []string{"GOTRUE_SMS_PROVIDER"}}},
		{"data api URLs in variables and secrets",
			clonevalues.App{Variables: map[string]string{"DATA_API_AUTH_URL": "https://auth.apps.example.com/auth/v1", "DATA_API_ISSUER": "https://other.example.org"},
				Secrets: []string{"DATA_API_JWKS_URL", "DATA_API_ISSUER"}},
			clonevalues.Change{Variables: map[string]string{"DATA_API_AUTH_URL": "https://env-x-auth.deploy.example.com/auth/v1"},
				Secrets: map[string]string{"DATA_API_JWKS_URL": "https://env-x-auth.deploy.example.com/auth/v1/.well-known/jwks.json"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := clonevalues.Plan(tc.app, clonevalues.Options{StageHost: hosts, SecretHash: hash, Fingerprint: fingerprint, NewSigningKey: key,
				NewJWTSecret: func() (string, error) { return stageJWTSecret, nil }, Now: now})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Plan =\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

const stageJWTSecret = "stage-jwt-secret-0123456789abcdefghijklmnop"

func TestPlanRefusesWithoutKeySource(t *testing.T) {
	if _, err := clonevalues.Plan(clonevalues.App{Secrets: []string{"AUTH_JWT_KEY_11111111"}}, clonevalues.Options{}); err == nil {
		t.Fatal("an Auth app must not clone without a fresh key")
	}
	if _, err := clonevalues.Plan(clonevalues.App{Secrets: []string{"AUTH_JWT_SECRET"}}, clonevalues.Options{}); err == nil {
		t.Fatal("an Auth app must not clone without a fresh JWT secret")
	}
}

func TestNewJWTSecret(t *testing.T) {
	a, err := clonevalues.NewJWTSecret()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := clonevalues.NewJWTSecret()
	if len(a) != 64 || a == b {
		t.Fatalf("NewJWTSecret = %q, %q", a, b)
	}
}

func TestPlanMCP(t *testing.T) {
	fixed := func() (string, string, error) { return "gdsk_new", "newhash", nil }
	app := clonevalues.App{Secrets: []string{clonevalues.MCPKeyHashSecret, clonevalues.MCPKeyPermissionsSecret, "OTHER"}}

	var on clonevalues.Change
	key, err := clonevalues.PlanMCP(&on, app, true, fixed)
	if err != nil || key != "gdsk_new" || on.Secrets[clonevalues.MCPKeyHashSecret] != "newhash" || len(on.DropSecrets) != 0 {
		t.Fatalf("source key on: key %q change %+v, %v", key, on, err)
	}

	off := clonevalues.Change{DropSecrets: []string{"AUTH_EMAIL_API_KEY"}}
	key, err = clonevalues.PlanMCP(&off, app, false, fixed)
	want := []string{"AUTH_EMAIL_API_KEY", clonevalues.MCPKeyPermissionsSecret, clonevalues.MCPKeyHashSecret}
	if err != nil || key != "" || len(off.Secrets) != 0 || !slices.Equal(off.DropSecrets, want) {
		t.Fatalf("source key off: key %q change %+v, %v", key, off, err)
	}

	var none clonevalues.Change
	if key, err := clonevalues.PlanMCP(&none, clonevalues.App{Secrets: []string{"OTHER"}}, false, fixed); err != nil || key != "" || !none.Empty() {
		t.Fatalf("no slot: key %q change %+v, %v", key, none, err)
	}

	key, hash, err := clonevalues.NewMCPKey()
	sum := sha256.Sum256([]byte(key))
	if err != nil || (api.DataAPIMCPSettingsRequest{Key: key}).Validate() != nil || hash != hex.EncodeToString(sum[:]) {
		t.Fatalf("NewMCPKey = %q %q, %v", key, hash, err)
	}
}
