// Whitebox `package fcvm` (matches every existing pkg/fcvm test).
//
// adr: 20261207161113 §12 — vmmd opens a Docker session's registry
// credential like any brokered one, but gives guest-init a registry login
// instead of a variable, and refuses a credential that is both or neither.

package fcvm

import (
	"encoding/json"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

func TestOpenSandboxRegistryCredentials(t *testing.T) {
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	m, _, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
	withAgentProxy(t, m, &fakeAgentProxy{unregistered: make(chan netip.Addr, 2)})
	m.SetHostIdentities([]*agekey.Identity{fleet})
	set := "4f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f60"
	ns := api.SandboxCredentialsNamespace(set)
	password, err := secretbox.SealBytes(fleet.Recipient(), ns, []byte("ghp_registry_secret"), 4096)
	if err != nil {
		t.Fatal(err)
	}
	caCert, caKey, err := agentproxy.NewSessionCA(set, []string{"ghcr.io", "api.example.com"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	const regPH, envPH = "gregale_ph_abcdefghijklmnopqrstuvwxyz234567", "gregale_ph_234567abcdefghijklmnopqrstuvwxyz"
	seal := func(creds ...api.SandboxSealedCredential) SandboxWakeRequest {
		plain, _ := json.Marshal(api.SandboxCredentialsSealed{CACertPEM: caCert, CAKeyPEM: caKey, Credentials: creds})
		blob, err := secretbox.SealBytes(fleet.Recipient(), ns, plain, api.SandboxCredentialsSealedPlainMaxBytes)
		if err != nil {
			t.Fatal(err)
		}
		return SandboxWakeRequest{CredentialsSealed: blob, CredentialsSet: set, Network: api.SandboxNetworkRegistries}
	}
	registry := api.SandboxSealedCredential{Placeholder: regPH, ValueSealed: password, Hosts: []string{"ghcr.io"},
		DockerRegistry: "ghcr.io", DockerUsername: "octo"}
	env := api.SandboxSealedCredential{Env: "API_KEY", Placeholder: envPH, Value: "inline-value", Hosts: []string{"api.example.com"}}
	creds, err := m.openSandboxCredentials(seal(registry, env))
	if err != nil {
		t.Fatal(err)
	}
	if len(creds.env) != 1 || creds.env["API_KEY"] != envPH {
		t.Fatalf("env = %v", creds.env)
	}
	if len(creds.dockerAuths) != 1 || creds.dockerAuths[0].Registry != "ghcr.io" || creds.dockerAuths[0].Username != "octo" ||
		creds.dockerAuths[0].Placeholder != regPH || creds.dockerAuths[0].Hosts[0] != "ghcr.io" {
		t.Fatalf("docker auths = %+v", creds.dockerAuths)
	}
	if len(creds.broker.Credentials) != 2 || creds.broker.Credentials[0].Value != "ghp_registry_secret" {
		t.Fatalf("broker = %+v", creds.broker.Credentials)
	}
	both := registry
	both.Env = "ALSO_ENV"
	noUser := registry
	noUser.DockerUsername = ""
	for name, c := range map[string]api.SandboxSealedCredential{"both": both, "no username": noUser} {
		if _, err := m.openSandboxCredentials(seal(c)); !errors.Is(err, ErrCredentialBrokerUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
