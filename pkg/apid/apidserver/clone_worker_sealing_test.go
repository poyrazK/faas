package apidserver_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// adr: 20261023173624 — the clone worker seals a clone checkpoint's app
// secret as apid does: to the runtime domain and bound to the account once
// the rollout turned those on, not to the fleet key, unbound.
func TestCloneWorkerSealsRuntimeSecretsLikeApid(t *testing.T) {
	prevRecipient, prevIDs, prevHMAC := *apidserver.SetSecretRecipient, *apidserver.MfaIdentities, *apidserver.HostHMACKey
	prevDomain, prevMode, prevBound := *apidserver.RuntimeDomainRecipient, *apidserver.RuntimeWriteMode, *apidserver.RuntimeSecretsBound
	prevAccount, prevAccountMode := *apidserver.AccountDomainIdentities, *apidserver.AccountWriteMode
	t.Cleanup(func() {
		*apidserver.SetSecretRecipient, *apidserver.MfaIdentities, *apidserver.HostHMACKey = prevRecipient, prevIDs, prevHMAC
		*apidserver.RuntimeDomainRecipient, *apidserver.RuntimeWriteMode, *apidserver.RuntimeSecretsBound = prevDomain, prevMode, prevBound
		*apidserver.AccountDomainIdentities, *apidserver.AccountWriteMode = prevAccount, prevAccountMode
	})

	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	domain, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"FAAS_FLEET_AGE_IDENTITY_PATH":            write("faas_fleet_age_identity", fleet.String(), 0o400),
		"FAAS_FLEET_AGE_RECIPIENT_PATH":           write("faas_fleet_age_recipient", fleet.Recipient().String(), 0o444),
		"FAAS_HOST_HMAC_KEY_PATH":                 write("faas_host_hmac_key", strings.Repeat("k", 32), 0o400),
		"FAAS_SEAL_DOMAIN_RUNTIME_RECIPIENT_PATH": write("faas_seal_domain_runtime_recipient", domain.Recipient().String(), 0o444),
		"FAAS_SEAL_DOMAIN_RUNTIME_WRITES":         "domain",
		"FAAS_RUNTIME_SECRET_BINDING":             "account",
	}
	if err := apidserver.LoadCloneWorkerSealing(func(k string) string { return env[k] }, slog.Default()); err != nil {
		t.Fatal(err)
	}
	if got := apidserver.RuntimeSecretRecipient(); got == nil || got.String() != domain.Recipient().String() {
		t.Fatalf("runtime recipient = %v, want the runtime domain's", got)
	}
	if *apidserver.RuntimeWriteMode != sealdomain.WriteDomain {
		t.Fatalf("runtime write mode = %q", *apidserver.RuntimeWriteMode)
	}
	const account = "0b6a6a1e-6f3c-4c8e-9d2a-5d1f7a3e9c10"
	if got := apidserver.RuntimeSecretBinding(account); got != (secretbox.Binding{AccountID: account}) {
		t.Fatalf("runtime binding = %+v, want the account", got)
	}

	env["FAAS_RUNTIME_SECRET_BINDING"] = "everyone"
	if err := apidserver.LoadCloneWorkerSealing(func(k string) string { return env[k] }, slog.Default()); err == nil {
		t.Fatal("an invalid binding mode started the clone worker")
	}
	env["FAAS_RUNTIME_SECRET_BINDING"] = "account"

	// Recipients the worker could not seal to fail its start, as they fail
	// apid's boot, rather than every clone (ADR-20261203090749 §2).
	hybrid, err := agekey.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	accountPath := filepath.Join(dir, "faas_seal_domain_account_identity")
	if err := secretbox.WriteHostKeyAtPath(accountPath, hybrid); err != nil {
		t.Fatal(err)
	}
	env["FAAS_SEAL_DOMAIN_ACCOUNT_IDENTITY_PATH"] = accountPath
	if err := apidserver.LoadCloneWorkerSealing(func(k string) string { return env[k] }, slog.Default()); !sealdomain.IsKindError(err) {
		t.Fatalf("a post-quantum account domain beside the classic fleet key: err = %v, want a kind error", err)
	}
	delete(env, "FAAS_SEAL_DOMAIN_ACCOUNT_IDENTITY_PATH")
	env["FAAS_SEAL_DOMAIN_RUNTIME_RECIPIENT_PATH"] = write("faas_seal_domain_runtime_recipient_pq", hybrid.Recipient().String(), 0o444)
	if err := apidserver.LoadCloneWorkerSealing(func(k string) string { return env[k] }, slog.Default()); !sealdomain.IsKindError(err) {
		t.Fatalf("a post-quantum runtime domain before slice 2: err = %v, want a kind error", err)
	}
}

// TestCheckRuntimeRecipient pins that apid's boot, not each runtime secret
// write, fails when the runtime recipient is one secretbox cannot seal to
// (ADR-20261203090749 §2).
func TestCheckRuntimeRecipient(t *testing.T) {
	prevRecipient, prevDomain, prevMode := *apidserver.SetSecretRecipient, *apidserver.RuntimeDomainRecipient, *apidserver.RuntimeWriteMode
	t.Cleanup(func() {
		*apidserver.SetSecretRecipient, *apidserver.RuntimeDomainRecipient, *apidserver.RuntimeWriteMode = prevRecipient, prevDomain, prevMode
	})
	classic, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	hybrid, err := agekey.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	get := func(id *agekey.Identity) func() *agekey.Recipient {
		if id == nil {
			return nil
		}
		return func() *agekey.Recipient { return id.Recipient() }
	}
	for _, tc := range []struct {
		name          string
		fleet, domain *agekey.Identity
		mode          sealdomain.WriteMode
		wantErr       bool
	}{
		{name: "nothing loaded", mode: sealdomain.WriteFleet},
		{name: "classic fleet", fleet: classic, mode: sealdomain.WriteFleet},
		{name: "hybrid domain staged, fleet mode", fleet: classic, domain: hybrid, mode: sealdomain.WriteFleet},
		{name: "hybrid domain, domain mode", fleet: classic, domain: hybrid, mode: sealdomain.WriteDomain, wantErr: true},
		{name: "classic domain, domain mode", fleet: hybrid, domain: classic, mode: sealdomain.WriteDomain},
		{name: "hybrid fleet, fleet mode", fleet: hybrid, mode: sealdomain.WriteFleet, wantErr: true},
		{name: "hybrid fleet, default mode", fleet: hybrid, mode: sealdomain.WriteAuto, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			*apidserver.SetSecretRecipient, *apidserver.RuntimeDomainRecipient, *apidserver.RuntimeWriteMode = get(tc.fleet), get(tc.domain), tc.mode
			if err := apidserver.CheckRuntimeRecipient(); (err != nil) != tc.wantErr {
				t.Fatalf("CheckRuntimeRecipient = %v, want error %v", err, tc.wantErr)
			}
		})
	}
}
