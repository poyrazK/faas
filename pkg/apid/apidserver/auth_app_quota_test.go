// adr: 20261206194000 — one Gregale Auth app runs outside the plan's
// deployed apps, so Auth fits beside the one app a Free account deploys.
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

func TestFreeAccountRunsOneAuthAppBesideItsApp(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "")
	t.Setenv("FAAS_APPLICATION_AUTH_ACCOUNTS", "")
	e := apidserver.Setup(t, api.PlanFree)
	create := func(slug, kind string) (int, api.AppResponse, string) {
		body := map[string]any{"slug": slug}
		if kind != "" {
			body["managed_kind"] = kind
		}
		response := e.Do(t, http.MethodPost, "/v1/apps", body, nil)
		var app api.AppResponse
		_ = json.Unmarshal(response.Body.Bytes(), &app)
		return response.Code, app, response.Body.String()
	}
	if code, _, body := create("shop", ""); code != http.StatusCreated {
		t.Fatalf("first app = %d %s", code, body)
	}
	// While Auth is dark the exemption is not offered.
	if code, _, body := create("shop-auth", "auth"); code != http.StatusUnprocessableEntity {
		t.Fatalf("Auth app with Auth off = %d %s", code, body)
	}
	if code, _, body := create("shop-auth", "users"); code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown managed kind = %d %s", code, body)
	}
	t.Setenv("FAAS_APPLICATION_AUTH_ACCOUNTS", (*e.Acct()).ID)
	code, auth, body := create("shop-auth", "auth")
	if code != http.StatusCreated || auth.ManagedKind != "auth" {
		t.Fatalf("Auth app beside Free's one app = %d %s", code, body)
	}
	if code, _, body := create("shop-auth-two", "auth"); code == http.StatusCreated {
		t.Fatalf("a second Auth app took no slot: %s", body)
	}

	// The exempt app deploys only as an Auth app: with a ready auth binding.
	deploy := func() (int, string) {
		response := e.Do(t, http.MethodPost, "/v1/apps/shop-auth/deployments", map[string]any{"image": "registry.example.com/auth@sha256:" + strings.Repeat("a", 64)}, nil)
		return response.Code, response.Body.String()
	}
	if code, body := deploy(); code != http.StatusConflict || !strings.Contains(body, api.CodeAuthAppBindingRequired) {
		t.Fatalf("deploy without an auth binding = %d %s", code, body)
	}
	apidserver.AddAuthBindingForTest(t, e, auth.ID)
	if code, body := deploy(); code != http.StatusConflict || !strings.Contains(body, api.CodeAuthAppBindingRequired) {
		t.Fatalf("deploy with a provisioning auth binding = %d %s", code, body)
	}
}

func TestAuthAppDeploysWithAReadyAuthBinding(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ACCOUNTS", "")
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	e := apidserver.Setup(t, api.PlanFree)
	response := e.Do(t, http.MethodPost, "/v1/apps", map[string]any{"slug": "solo-auth", "managed_kind": "auth"}, nil)
	var auth api.AppResponse
	if err := json.Unmarshal(response.Body.Bytes(), &auth); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", response.Code, response.Body)
	}
	apidserver.AddReadyAuthBindingForTest(t, e, auth.ID)
	deployed := e.Do(t, http.MethodPost, "/v1/apps/solo-auth/deployments", map[string]any{"image": "registry.example.com/auth@sha256:" + strings.Repeat("a", 64)}, nil)
	if strings.Contains(deployed.Body.String(), api.CodeAuthAppBindingRequired) {
		t.Fatalf("deploy with a ready auth binding refused: %d %s", deployed.Code, deployed.Body)
	}
}
