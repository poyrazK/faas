// public_auth_basic_e2e_test.go — issue #1839: Basic auth on the live path.
//
// The customer sets public_auth mode=basic with the gregale CLI; apid seals
// the credential to the fleet recipient; gatewayd-internal opens it with the
// fleet identity it loads from FAAS_HOST_KEY_PATH's directory, as the
// production unit's LoadCredential does. Requests arrive through
// gatewayd-public. Twice this broke between the two processes while each
// side's unit tests passed: first the unsealer was never wired (500), then
// apid and the gateway disagreed on the seal namespace (exact credentials
// got 401, credential_unavailable).

package e2e_test

import (
	"encoding/base64"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// basicAuthFleetEnv writes a fleet identity and its recipient where apid and
// gatewayd-internal read them in production, and returns the daemon env.
func basicAuthFleetEnv(t *testing.T) []string {
	t.Helper()
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	host, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := secretbox.WriteHostKeyAtPath(filepath.Join(dir, "fleet.age"), fleet); err != nil {
		t.Fatal(err)
	}
	if err := secretbox.WriteHostKeyAtPath(filepath.Join(dir, "host.age"), host); err != nil {
		t.Fatal(err)
	}
	recipientPath := filepath.Join(dir, "fleet.age.pub")
	if err := secretbox.WriteRecipientFile(recipientPath, fleet); err != nil {
		t.Fatal(err)
	}
	return []string{
		"FAAS_FLEET_AGE_RECIPIENT_PATH=" + recipientPath,
		"FAAS_HOST_KEY_PATH=" + filepath.Join(dir, "host.age"),
	}
}

func basicAuthHeader(user, pass string) map[string]string {
	return map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))}
}

// waitForBasicAuthStatus polls the public edge until a request with headers
// answers want; app changes reach the gateway asynchronously.
func waitForBasicAuthStatus(t *testing.T, f *normalPathFixture, what string, headers map[string]string, want int) (http.Header, []byte) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		header, body, status := doReqHeaders(t, f.h, f.host, http.MethodGet, "/", nil, headers)
		if status == want {
			return header, body
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: status=%d body=%q, want %d", what, status, body, want)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestE2E_NormalPath_PublicBasicAuthOpensSealedCredentials(t *testing.T) {
	f := newNormalPathFixtureWithPlanAndEnv(t, "basic-auth", api.PlanPro, basicAuthFleetEnv(t)...)
	if f == nil {
		return
	}
	_, instance := createNormalPathLiveDeployment(t, f, f.app.ID, "v1")
	f.vmmd.SetVersion(instance.ID, "v1")
	bin := buildGregale(t)
	// Start open whatever the plan's create default is.
	runPublicAuthCLI(t, bin, f.h.APIDURL, f.key, f.app.Slug, "--public-auth", api.AppPublicAuthModeOpen)
	waitForNormalPathResponse(t, f.h, f.host, "normal-path:v1\n", 10*time.Second)

	runPublicAuthCLI(t, bin, f.h.APIDURL, f.key, f.app.Slug,
		"--public-auth", api.AppPublicAuthModeBasic, "--basic-user", "editor", "--basic-pass", "first-pass-1234")
	header, _ := waitForBasicAuthStatus(t, f, "anonymous after mode=basic", nil, http.StatusUnauthorized)
	if got := header.Get("WWW-Authenticate"); got != `Basic realm="apps"` {
		t.Errorf("anonymous WWW-Authenticate = %q, want a Basic challenge", got)
	}
	if _, body, status := doReqHeaders(t, f.h, f.host, http.MethodGet, "/", nil, basicAuthHeader("editor", "wrong")); status != http.StatusUnauthorized {
		t.Fatalf("wrong password: status=%d body=%q, want 401", status, body)
	}
	if _, body := waitForBasicAuthStatus(t, f, "exact credentials", basicAuthHeader("editor", "first-pass-1234"), http.StatusOK); string(body) != "normal-path:v1\n" {
		t.Fatalf("exact credentials body = %q, want the app's response", body)
	}

	// Rotation takes effect without restarting the gateway: the new password
	// opens the app and the old one stops working.
	runPublicAuthCLI(t, bin, f.h.APIDURL, f.key, f.app.Slug,
		"--public-auth", api.AppPublicAuthModeBasic, "--basic-user", "editor", "--basic-pass", "second-pass-1234")
	waitForBasicAuthStatus(t, f, "rotated password", basicAuthHeader("editor", "second-pass-1234"), http.StatusOK)
	if _, body, status := doReqHeaders(t, f.h, f.host, http.MethodGet, "/", nil, basicAuthHeader("editor", "first-pass-1234")); status != http.StatusUnauthorized {
		t.Fatalf("old password after rotation: status=%d body=%q, want 401", status, body)
	}

	runPublicAuthCLI(t, bin, f.h.APIDURL, f.key, f.app.Slug, "--public-auth", api.AppPublicAuthModeOpen)
	waitForBasicAuthStatus(t, f, "anonymous after mode=open", nil, http.StatusOK)
}
