package fcvm

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// adr: 20261027090013 step 10 — an image session's sandbox.json is the
// version-1 marker, or version 2 when a template brings commands.
func TestSandboxManifest(t *testing.T) {
	for _, tc := range []struct {
		start, ready string
		timeout      time.Duration
		want         string
	}{
		{"", "", 0, `{"kind":"sandbox","version":1}`},
		{"serve", "", time.Minute, `{"kind":"sandbox","version":2,"start_cmd":"serve"}`},
		{"serve", "probe", 90 * time.Second, `{"kind":"sandbox","version":2,"start_cmd":"serve","ready_cmd":"probe","ready_timeout_ms":90000}`},
	} {
		got, err := sandboxManifest(tc.start, tc.ready, tc.timeout)
		if err != nil || string(got) != tc.want {
			t.Errorf("sandboxManifest(%q, %q, %v) = %s, %v; want %s", tc.start, tc.ready, tc.timeout, got, err, tc.want)
		}
	}
}

// adr: 20261207161113 §1 — a docker session's cold boot with commands
// starts Docker first, from its own file: sandbox.json keeps the keys an
// older guest-init decodes.
func TestSandboxDockerBoot(t *testing.T) {
	for _, tc := range []struct {
		docker, commands, mirror bool
		want                     string
	}{
		{false, true, true, ""},
		{true, false, true, ""},
		{true, true, false, `{}`},
		{true, true, true, `{"registry_mirror":true}`},
	} {
		got, err := sandboxDockerBoot(tc.docker, tc.commands, tc.mirror)
		if err != nil || got != tc.want {
			t.Errorf("sandboxDockerBoot(%v, %v, %v) = %q, %v; want %q", tc.docker, tc.commands, tc.mirror, got, err, tc.want)
		}
	}
}

// adr: 20261208174206 §5 — a brokered session that cold-boots with
// template commands stages the CA and placeholders for guest-init to
// install before them, and never a value.
func TestSandboxEgressTrustBoot(t *testing.T) {
	creds := &sandboxCredentials{caPEM: "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n",
		env: map[string]string{"GH_TOKEN": "gregale_ph_abcdefghijklmnopqrstuvwxyz234567"}}
	for _, tc := range []struct {
		creds    *sandboxCredentials
		commands bool
		empty    bool
	}{{nil, true, true}, {creds, false, true}, {creds, true, false}} {
		got, err := sandboxEgressTrustBoot(tc.creds, tc.commands)
		if err != nil || (got == "") != tc.empty {
			t.Errorf("sandboxEgressTrustBoot(%v, %v) = %q, %v", tc.creds != nil, tc.commands, got, err)
		}
	}
	creds.broker = nil
	got, _ := sandboxEgressTrustBoot(creds, true)
	if !strings.Contains(got, `"egress_ca":`) || !strings.Contains(got, `"GH_TOKEN":"gregale_ph_`) {
		t.Fatalf("trust boot = %s", got)
	}
	// A start command's pulls need the registry logins before Docker starts.
	if strings.Contains(got, "docker_auths") {
		t.Fatalf("trust boot without registry logins = %s", got)
	}
	creds.dockerAuths = []sandboxproto.DockerAuth{{Registry: "ghcr.io", Username: "octo",
		Placeholder: "gregale_ph_234567abcdefghijklmnopqrstuvwxyz", Hosts: []string{"ghcr.io"}}}
	got, _ = sandboxEgressTrustBoot(creds, true)
	if !strings.Contains(got, `"docker_auths":[{"registry":"ghcr.io","username":"octo","placeholder":"gregale_ph_234567`) {
		t.Fatalf("trust boot with a registry login = %s", got)
	}
}
