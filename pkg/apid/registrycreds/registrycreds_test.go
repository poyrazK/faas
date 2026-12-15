// adr: 20261205140000
package registrycreds_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/registrycreds"
	"github.com/onebox-faas/faas/pkg/reposcan"
)

func TestRegistryImagesSkipsUploadsAndKeysByPullHost(t *testing.T) {
	images := registrycreds.RegistryImages([]reposcan.Workload{
		{Name: "web", Image: "ghcr.io/acme/web:1"},
		{Name: "api", Image: "nginx:1.27"},
		{Name: "local", Image: "acme/local:dev"},
		{Name: "built"},
	}, map[string]string{"local": ""})
	if len(images) != 2 || images[0].Service != "api" || images[0].Host != "registry-1.docker.io" || images[1].Host != "ghcr.io" {
		t.Fatalf("images = %+v", images)
	}
}

func TestDeployCredentials(t *testing.T) {
	images := []registrycreds.Image{{Service: "web", Image: "ghcr.io/acme/web:1", Host: "ghcr.io"}}
	pro := api.MustLimitsFor(api.PlanPro)
	cred := func(registry string) api.PutAppRegistryCredentialRequest {
		return api.PutAppRegistryCredentialRequest{Registry: registry, Username: "bot", Password: "pw"}
	}
	for _, tc := range []struct {
		name   string
		creds  []api.PutAppRegistryCredentialRequest
		limits api.Limits
		code   string
	}{
		{name: "none", limits: pro},
		{name: "used host", creds: []api.PutAppRegistryCredentialRequest{cred("https://GHCR.io/")}, limits: pro},
		{name: "unused host", creds: []api.PutAppRegistryCredentialRequest{cred("https://quay.io")}, limits: pro, code: api.CodeValidation},
		{name: "twice", creds: []api.PutAppRegistryCredentialRequest{cred("https://ghcr.io"), cred("https://ghcr.io")}, limits: pro, code: api.CodeValidation},
		{name: "cleartext", creds: []api.PutAppRegistryCredentialRequest{cred("http://ghcr.io")}, limits: pro, code: api.CodeInvalidRegistryHost},
		{name: "free plan", creds: []api.PutAppRegistryCredentialRequest{cred("https://ghcr.io")}, limits: api.MustLimitsFor(api.PlanFree), code: api.CodePlanRegistryCredentialNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, prob := registrycreds.DeployCredentials(tc.creds, images, tc.limits)
			if tc.code != "" {
				if prob == nil || prob.Code != tc.code {
					t.Fatalf("problem = %+v, want %s", prob, tc.code)
				}
				return
			}
			if prob != nil {
				t.Fatalf("problem = %+v", prob)
			}
			if len(out) != len(tc.creds) || (len(out) == 1 && out[0].Registry != "ghcr.io") {
				t.Fatalf("normalized = %+v", out)
			}
		})
	}
}

func TestRefusalNamesRefusedAndMissingImagesOnly(t *testing.T) {
	images := []registrycreds.Image{
		{Service: "web", Image: "ghcr.io/acme/web:1", Host: "ghcr.io"},
		{Service: "api", Image: "ghcr.io/acme/api:1", Host: "ghcr.io"},
		{Service: "cache", Image: "redis:7", Host: "registry-1.docker.io"},
		{Service: "flaky", Image: "quay.io/x/y:1", Host: "quay.io"},
	}
	ok := registrycreds.Refusal(images, []registrycreds.CheckResult{
		{Service: "web", Status: registrycreds.CheckPullable}, {Service: "flaky", Status: registrycreds.CheckUnknown},
	}, "shop")
	if ok != nil {
		t.Fatalf("pullable and unknown images refused: %+v", ok)
	}
	prob := registrycreds.Refusal(images, []registrycreds.CheckResult{
		{Service: "api", Status: registrycreds.CheckRefused}, {Service: "cache", Status: registrycreds.CheckNotFound},
	}, "shop")
	if prob == nil || prob.Code != api.CodeRegistryImageUnavailable {
		t.Fatalf("problem = %+v", prob)
	}
	for _, want := range []string{`service "api"`, `service "cache"`, "registry set --project shop", "--docker-config"} {
		if !strings.Contains(prob.Detail, want) {
			t.Errorf("detail %q lacks %q", prob.Detail, want)
		}
	}
}

func TestNormalizeHost(t *testing.T) {
	for raw, want := range map[string]string{"https://GHCR.io/": "ghcr.io", " https://registry.example.com:5000 ": "registry.example.com:5000"} {
		if got, err := registrycreds.NormalizeHost(raw); err != nil || got != want {
			t.Errorf("NormalizeHost(%q) = %q %v, want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "ghcr.io", "http://ghcr.io", "https://ghcr.io/acme"} {
		if _, err := registrycreds.NormalizeHost(raw); err == nil {
			t.Errorf("NormalizeHost(%q) accepted", raw)
		}
	}
}
