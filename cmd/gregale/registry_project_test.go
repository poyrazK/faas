// adr: 20261205140000
package main_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// `registry set|list|rm --project` address the project's credentials, and
// exactly one of --app and --project is required.
func TestRegistryProjectOwner(t *testing.T) {
	stored := `{"registry":"ghcr.io","username":"bot","created_at":"2026-12-05T00:00:00Z","updated_at":"2026-12-05T00:00:00Z"}`
	main.ResetJSONOut(t)
	f := main.AuthedFakeAPI(t, stored, http.StatusOK)
	config := writeDockerConfig(t, `{"auths":{"ghcr.io":{"auth":"`+base64.StdEncoding.EncodeToString([]byte("bot:ghp_tok"))+`"}}}`)
	if code := main.CmdRegistrySet([]string{"--project", "shop", "--registry", "ghcr.io", "--docker-config", config}); code != 0 {
		t.Fatalf("set exit = %d", code)
	}
	if *f.SawMethod() != http.MethodPut || *f.SawPath() != "/v1/projects/shop/registry-credentials" {
		t.Fatalf("set called %s %s", *f.SawMethod(), *f.SawPath())
	}
	var body map[string]any
	if err := json.Unmarshal(*f.SawBody(), &body); err != nil || body["username"] != "bot" || body["password"] != "ghp_tok" {
		t.Fatalf("set body = %v %v", body, err)
	}

	main.ResetJSONOut(t)
	f = main.AuthedFakeAPI(t, `{"credentials":[`+stored+`],"quota_max":5,"count":1}`, http.StatusOK)
	if code := main.CmdRegistryList([]string{"--project", "shop"}); code != 0 || *f.SawPath() != "/v1/projects/shop/registry-credentials" {
		t.Fatalf("list exit = %d path %s", code, *f.SawPath())
	}

	main.ResetJSONOut(t)
	f = main.AuthedFakeAPI(t, ``, http.StatusNoContent)
	if code := main.CmdRegistryRm([]string{"--project", "shop", "--registry", "https://ghcr.io"}); code != 0 ||
		*f.SawMethod() != http.MethodDelete || *f.SawPath() != "/v1/projects/shop/registry-credentials" {
		t.Fatalf("rm exit = %d called %s %s", code, *f.SawMethod(), *f.SawPath())
	}

	for name, args := range map[string][]string{
		"neither": {"--registry", "ghcr.io"},
		"both":    {"--app", "demo", "--project", "shop", "--registry", "ghcr.io"},
	} {
		t.Run(name, func(t *testing.T) {
			main.ResetJSONOut(t)
			f := main.AuthedFakeAPI(t, `{}`, http.StatusOK)
			if code := main.CmdRegistryList(args); code == 0 {
				t.Fatal("list succeeded")
			}
			if *f.SawMethod() != "" {
				t.Fatalf("refused list still called %s %s", *f.SawMethod(), *f.SawPath())
			}
		})
	}
}

// A project deploy's --docker-config sends the credential for each registry
// its images use; registries the config has no login for are public.
func TestProjectRegistryCredentialsFromDockerConfig(t *testing.T) {
	dir := t.TempDir()
	compose := "services:\n  web:\n    image: ghcr.io/acme/web:1\n  cache:\n    image: redis:7\n  api:\n    build: ./api\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o600); err != nil {
		t.Fatal(err)
	}
	config := writeDockerConfig(t, `{"auths":{"ghcr.io":{"auth":"`+base64.StdEncoding.EncodeToString([]byte("bot:ghp_tok"))+`"}}}`)
	creds, err := main.ProjectRegistryCredentials(t.Context(), dir, config)
	if err != nil {
		t.Fatal(err)
	}
	if len(creds) != 1 || creds[0].Registry != "https://ghcr.io" || creds[0].Username != "bot" || creds[0].Password != "ghp_tok" {
		t.Fatalf("creds = %+v", creds)
	}
	if creds, err := main.ProjectRegistryCredentials(t.Context(), dir, ""); err != nil || creds != nil {
		t.Fatalf("without --docker-config = %+v %v", creds, err)
	}
}
