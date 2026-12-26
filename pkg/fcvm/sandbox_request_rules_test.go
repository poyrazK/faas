// Whitebox `package fcvm` (matches every existing pkg/fcvm test).
//
// adr: 20261226014200 §3–§4 — vmmd hands a session's request rules to the
// proxy, and what apid seals for them reads as no credentials to a vmmd
// that does not know them.

package fcvm

import (
	"encoding/json"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

func TestOpenSandboxRequestRules(t *testing.T) {
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	m, _, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
	withAgentProxy(t, m, &fakeAgentProxy{unregistered: make(chan netip.Addr, 2)})
	m.SetHostIdentities([]*agekey.Identity{fleet})
	set := "4f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f60"
	caCert, caKey, err := agentproxy.NewSessionCA(set, []string{"api.example.com"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	namespace := api.SandboxCredentialsNamespace(set)
	secret := api.SandboxCredentialSecret{Group: "ci", Key: "HOOK"}
	hook, err := secretbox.SealBytes(fleet.Recipient(), namespace, []byte("hook-secret-1"), api.SandboxCredentialValueMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := json.Marshal(api.SandboxCredentialsSealed{CACertPEM: caCert, CAKeyPEM: caKey,
		RequestRules: []api.SandboxRequestRule{{Hosts: []string{"api.example.com"}, Action: api.SandboxRequestBlock},
			{Hosts: []string{"api.example.com"}, Action: api.SandboxRequestForward, Forward: &api.SandboxRequestForwardTo{URL: "https://hook.example.com/", Secret: secret}}},
		ForwardKeys: []api.SandboxSealedForwardKey{{Secret: secret, ValueSealed: hook}}}.Envelope())
	// The fields a vmmd from before the rules reads.
	var old struct {
		CACertPEM   string            `json:"ca_cert_pem"`
		Credentials []json.RawMessage `json:"credentials"`
		Typed       []json.RawMessage `json:"typed"`
	}
	if err := json.Unmarshal(plain, &old); err != nil || old.CACertPEM != "" || len(old.Credentials)+len(old.Typed) != 0 {
		t.Fatalf("an older vmmd would run the session without its rules: %s", plain)
	}
	blob, err := secretbox.SealBytes(fleet.Recipient(), api.SandboxCredentialsNamespace(set), plain, api.SandboxCredentialsSealedPlainMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := m.openSandboxCredentials(SandboxWakeRequest{CredentialsSealed: blob, CredentialsSet: set, Network: api.SandboxNetworkWeb})
	if err != nil {
		t.Fatal(err)
	}
	if creds == nil || len(creds.broker.Rules) != 2 || len(creds.broker.ForwardKeys) != 1 || creds.broker.ForwardKeys[0].Value != "hook-secret-1" || len(creds.broker.Credentials) != 0 || creds.caPEM != caCert || len(creds.env) != 0 {
		t.Fatalf("creds = %+v", creds)
	}
}
