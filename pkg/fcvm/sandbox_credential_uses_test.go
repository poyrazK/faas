// Whitebox `package fcvm` (matches every existing pkg/fcvm test).
//
// adr: 20261224200000 §7 — vmmd passes rules, npm and forwards to the proxy
// behind its marker, gives the guest nothing for npm and forwards, and
// refuses a set that needs something it does not know.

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
	"github.com/onebox-faas/faas/pkg/packagefirewall"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

func TestOpenSandboxCredentialUses(t *testing.T) {
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	m, _, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
	withAgentProxy(t, m, &fakeAgentProxy{unregistered: make(chan netip.Addr, 2)})
	m.SetHostIdentities([]*agekey.Identity{fleet})
	set := "4f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f61"
	caCert, caKey, err := agentproxy.NewSessionCA(set, []string{"api.example.com", "registry.npmjs.org"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	open := func(creds ...api.SandboxSealedCredential) (*sandboxCredentials, error) {
		plain, _ := json.Marshal(api.SandboxCredentialsSealed{CACertPEM: caCert, CAKeyPEM: caKey, Credentials: creds})
		blob, err := secretbox.SealBytes(fleet.Recipient(), api.SandboxCredentialsNamespace(set), plain, api.SandboxCredentialsSealedPlainMaxBytes)
		if err != nil {
			t.Fatal(err)
		}
		return m.openSandboxCredentials(SandboxWakeRequest{CredentialsSealed: blob, CredentialsSet: set, Network: api.SandboxNetworkWeb})
	}
	marker := api.SandboxSealedCredential{Requires: api.SandboxRequestRulesFeature}
	ruled := api.SandboxSealedCredential{Env: "KEY", Placeholder: "gregale_ph_abcdefghijklmnopqrstuvwxyz234567", Value: "value-0001",
		Hosts: []string{"api.example.com"}, Allow: []api.SandboxCredentialRule{{Methods: []string{"GET"}}}, Vars: map[string]string{"BASE_URL": "https://api.example.com"}}
	npm := api.SandboxSealedCredential{Use: api.SandboxCredentialUseNPM, Placeholder: "gregale_ph_234567abcdefghijklmnopqrstuvwxyz",
		Value: "npm-token-1", Hosts: []string{"registry.npmjs.org"}}
	forward := api.SandboxSealedCredential{Use: api.SandboxCredentialUseForward, Placeholder: "gregale_ph_bbcdefghijklmnopqrstuvwxyz234567",
		Value: "fwd-token-1", Hosts: []string{"api.example.com"}, URL: "https://hook.example.com"}

	rules := api.SandboxSealedCredential{Use: api.SandboxCredentialUseRules, Placeholder: "gregale_ph_cbcdefghijklmnopqrstuvwxyz234567",
		Hosts: []string{"api.example.com"}, Allow: []api.SandboxCredentialRule{{Methods: []string{"GET"}}}}

	creds, err := open(marker, ruled, npm, forward, rules)
	if err != nil {
		t.Fatal(err)
	}
	if len(creds.env) != 2 || creds.env["KEY"] != ruled.Placeholder || creds.env["BASE_URL"] != "https://api.example.com" {
		t.Fatalf("the guest gets %v", creds.env)
	}
	b := creds.broker.Credentials
	if len(b) != 5 || b[4].Use != api.SandboxCredentialUseRules || b[4].Value != "" || b[0].Requires != api.SandboxRequestRulesFeature || b[1].Name != "KEY" || len(b[1].Allow) != 1 ||
		b[2].Use != api.SandboxCredentialUseNPM || b[3].URL != "https://hook.example.com" {
		t.Fatalf("the proxy gets %+v", b)
	}
	named := npm
	named.Env = "NPM_TOKEN"
	for name, set := range map[string][]api.SandboxSealedCredential{
		"rules without the marker": {ruled},
		"an unknown requirement":   {{Requires: "later"}, ruled},
		"npm with a variable":      {marker, named},
		"a use from later":         {marker, {Use: "later", Placeholder: rules.Placeholder, Value: "value-0001", Hosts: rules.Hosts}},
		"no placeholder":           {marker, {Env: "KEY", Value: "value-0001", Hosts: []string{"api.example.com"}}},
	} {
		if _, err := open(set...); !errors.Is(err, ErrCredentialBrokerUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// adr: 20270101150000 §5 — package rules reach the proxy with their marker,
// need no credential, and are never dropped.
func TestOpenSandboxPackageRules(t *testing.T) {
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	m, _, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
	withAgentProxy(t, m, &fakeAgentProxy{unregistered: make(chan netip.Addr, 2)})
	m.SetHostIdentities([]*agekey.Identity{fleet})
	set := "4f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f61"
	open := func(hosts []string, packages *api.SandboxPackages, creds ...api.SandboxSealedCredential) (*sandboxCredentials, error) {
		caCert, caKey, err := agentproxy.NewSessionCA(set, hosts, time.Now(), time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		plain, _ := json.Marshal(api.SandboxCredentialsSealed{CACertPEM: caCert, CAKeyPEM: caKey, Credentials: creds, Packages: packages,
			Typed: []api.SandboxTypedCredential{{Name: "login", Value: "value-0001", Hosts: []string{"example.com"}}}})
		blob, err := secretbox.SealBytes(fleet.Recipient(), api.SandboxCredentialsNamespace(set), plain, api.SandboxCredentialsSealedPlainMaxBytes)
		if err != nil {
			t.Fatal(err)
		}
		return m.openSandboxCredentials(SandboxWakeRequest{CredentialsSealed: blob, CredentialsSet: set, Network: api.SandboxNetworkRegistries})
	}
	registries := packagefirewall.Hosts()
	all := append([]string{"api.example.com"}, registries...)
	rules := &api.SandboxPackages{Malware: "block", MinAgeDays: 3, AgeExempt: []string{"npm:a"}, Deny: []string{"pypi:b"}}
	marker := api.SandboxSealedCredential{Requires: api.SandboxPackageRulesFeature}
	requests := api.SandboxSealedCredential{Requires: api.SandboxRequestRulesFeature}
	ruled := api.SandboxSealedCredential{Env: "KEY", Placeholder: "gregale_ph_abcdefghijklmnopqrstuvwxyz234567", Value: "value-0001",
		Hosts: []string{"api.example.com"}, Allow: []api.SandboxCredentialRule{{Methods: []string{"GET"}}}}

	creds, err := open(registries, rules, marker)
	if err != nil {
		t.Fatal(err)
	}
	p := creds.broker.Packages
	if p == nil || p.Malware != packagefirewall.Block || p.MinAgeDays != 3 || len(p.AgeExempt) != 1 || len(p.Deny) != 1 || creds.caPEM == "" || len(creds.env) != 0 {
		t.Fatalf("the proxy gets %+v, the guest %v", p, creds.env)
	}
	// A live update cuts the connections the old rules let through.
	if got := brokerHosts(creds.broker); len(got) != len(registries) {
		t.Fatalf("hosts to cut = %v", got)
	}
	if creds, err = open(all, rules, marker, requests, ruled); err != nil || len(creds.broker.Credentials) != 3 || creds.broker.Packages == nil {
		t.Fatalf("with a credential: %+v %v", creds, err)
	}
	for name, try := range map[string]func() (*sandboxCredentials, error){
		"rules without the marker":    func() (*sandboxCredentials, error) { return open(all, rules, requests, ruled) },
		"the marker without rules":    func() (*sandboxCredentials, error) { return open(registries, nil, marker) },
		"a marker twice":              func() (*sandboxCredentials, error) { return open(registries, rules, marker, marker) },
		"a marker after a credential": func() (*sandboxCredentials, error) { return open(all, rules, requests, ruled, marker) },
		"a CA without the registries": func() (*sandboxCredentials, error) { return open([]string{"api.example.com"}, rules, marker) },
		"a mode this node cannot read": func() (*sandboxCredentials, error) {
			return open(registries, &api.SandboxPackages{Malware: "later"}, marker)
		},
	} {
		if _, err := try(); !errors.Is(err, ErrCredentialBrokerUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
