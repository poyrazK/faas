package apidserver_test

import (
	"bytes"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/sealdomain"
)

// adr: 20261209093623 — customer-user digest keys are account values: fleet
// and domain both open them while the domain is dual, and only the account
// domain once it is domain-only.
func TestSubjectKeySealer(t *testing.T) {
	newID := func() *agekey.Identity {
		id, err := agekey.GenerateClassicIdentity()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	fleet, domain := newID(), newID()
	key := bytes.Repeat([]byte{7}, 32)
	sealer := apidserver.SubjectKeySealer

	withAccountDomain(t, fleet, true, domain, sealdomain.WriteDomain)
	sealed, err := sealer.SealSubjectKey(key)
	if err != nil || bytes.Contains(sealed, key) {
		t.Fatalf("seal: %v", err)
	}
	if got, err := sealer.OpenSubjectKey(sealed); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("open with the domain: %x, %v", got, err)
	}
	withAccountDomain(t, fleet, false, nil, sealdomain.WriteFleet)
	if _, err := sealer.OpenSubjectKey(sealed); err == nil {
		t.Fatal("the fleet identity opened a domain-only key")
	}

	withAccountDomain(t, fleet, true, domain, sealdomain.WriteDual)
	dual, err := sealer.SealSubjectKey(key)
	if err != nil {
		t.Fatal(err)
	}
	withAccountDomain(t, fleet, false, nil, sealdomain.WriteFleet)
	if got, err := sealer.OpenSubjectKey(dual); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("fleet opens a dual key: %x, %v", got, err)
	}

	withAccountDomain(t, nil, false, nil, sealdomain.WriteAuto)
	if _, err := sealer.SealSubjectKey(key); err == nil {
		t.Fatal("sealed with no account recipient")
	}
}
