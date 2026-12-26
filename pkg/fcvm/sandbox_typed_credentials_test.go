// Whitebox `package fcvm` (matches every existing pkg/fcvm test).
//
// adr: 20261124075005 amendment 27 §2 — vmmd opens a desktop session's
// typed credential for one type_secret action: an inline or secret group
// value, a TOTP seed's current code, and refuses a name the session lacks
// or a blob sealed for another session.

package fcvm

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

func TestSandboxTypedCredential(t *testing.T) {
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	m, _, _ := newPureManager()
	m.SetHostIdentities([]*agekey.Identity{fleet})
	set := "4f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f60"
	ns := api.SandboxCredentialsNamespace(set)
	groupValue, err := secretbox.SealBytes(fleet.Recipient(), ns, []byte("from-a-group"), 4096)
	if err != nil {
		t.Fatal(err)
	}
	seal := func(namespace string) []byte {
		plain, _ := json.Marshal(api.SandboxCredentialsSealed{Typed: []api.SandboxTypedCredential{
			{Name: "acme", Value: "hunter2", Hosts: []string{"login.acme.com"}},
			{Name: "acme-2fa", Value: "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", TOTP: true, Hosts: []string{"login.acme.com"}},
			{Name: "group", ValueSealed: groupValue, Hosts: []string{"*.acme.com"}},
		}})
		blob, err := secretbox.SealBytes(fleet.Recipient(), namespace, plain, api.SandboxCredentialsSealedPlainMaxBytes)
		if err != nil {
			t.Fatal(err)
		}
		return blob
	}
	req := SandboxWakeRequest{CredentialsSealed: seal(ns), CredentialsSet: set}
	for name, want := range map[string]string{"acme": "hunter2", "acme-2fa": "287082", "group": "from-a-group"} {
		value, sites, code, err := m.SandboxTypedCredential(req, name, time.Unix(59, 0))
		if err != nil || value != want || len(sites) != 1 || code != (name == "acme-2fa") {
			t.Fatalf("%s: %q %v %v; want %q", name, value, sites, err, want)
		}
	}
	// Typed credentials need no broker: this manager has no egress gateway.
	req.Network = api.SandboxNetworkWeb
	if creds, err := m.openSandboxCredentials(req); err != nil || creds != nil {
		t.Fatalf("typed only, no gateway: %+v %v; want no broker", creds, err)
	}
	brokered, _ := json.Marshal(api.SandboxCredentialsSealed{Credentials: []api.SandboxSealedCredential{{Env: "TOKEN"}}})
	blob, err := secretbox.SealBytes(fleet.Recipient(), ns, brokered, api.SandboxCredentialsSealedPlainMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.openSandboxCredentials(SandboxWakeRequest{CredentialsSealed: blob, CredentialsSet: set, Network: api.SandboxNetworkWeb}); !errors.Is(err, ErrCredentialBrokerUnsupported) ||
		!strings.Contains(err.Error(), "no agent egress proxy") {
		t.Fatalf("brokered, no gateway: %v", err)
	}
	if _, _, _, err := m.SandboxTypedCredential(req, "other", time.Now()); !errors.Is(err, ErrTypedCredentialUnknown) {
		t.Fatalf("unknown name: %v", err)
	}
	other := SandboxWakeRequest{CredentialsSealed: seal(api.SandboxCredentialsNamespace("other-set")), CredentialsSet: set}
	if _, _, _, err := m.SandboxTypedCredential(other, "acme", time.Now()); !errors.Is(err, ErrCredentialBrokerUnsupported) {
		t.Fatalf("another session's blob: %v", err)
	}
	if _, _, _, err := m.SandboxTypedCredential(SandboxWakeRequest{}, "acme", time.Now()); !errors.Is(err, ErrTypedCredentialUnknown) {
		t.Fatalf("no credentials: %v", err)
	}
}
