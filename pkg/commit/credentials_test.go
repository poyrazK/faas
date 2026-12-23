package commit

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

func TestConnectionCredentialSourceBindingAndRotation(t *testing.T) {
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	source := uuid.NewString()
	raw := "postgres://relay:password@db.example.com/customer?sslmode=verify-full"
	blob, err := SealConnection(identity.Recipient(), source, raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := OpenConnection([]*agekey.Identity{identity}, source, blob)
	if err != nil || got != raw {
		t.Fatal("credential round trip failed")
	}
	if _, err := OpenConnection([]*agekey.Identity{identity}, uuid.NewString(), blob); err == nil {
		t.Fatal("credential usable for another source")
	}
	other, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenConnection([]*agekey.Identity{other, identity}, source, blob); err != nil {
		t.Fatal("rotation overlap failed")
	}
	for _, bad := range []string{
		"postgres://relay:password@db.example.com/customer?sslmode=disable",
		"postgres://relay:password@db.example.com/customer?sslmode=require",
		raw + "&host=/tmp", raw + "&sslmode=disable", raw + "&options=arbitrary",
	} {
		if err := ValidateConnection(bad); err == nil {
			t.Fatal("accepted unsafe database configuration")
		}
	}
}

func TestConnectionCanonicalizesSourceAndOpensExistingAlias(t *testing.T) {
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const source = "01234567-abcd-4def-8899-001122334455"
	alias := strings.ToUpper(source)
	raw := "postgres://relay:password@db.example.com/customer?sslmode=verify-full"
	blob, err := SealConnection(identity.Recipient(), alias, raw)
	if err != nil {
		t.Fatal(err)
	}
	identities := []*agekey.Identity{identity}
	namespace, _, err := secretbox.OpenBytesMulti(identities, blob)
	if err != nil || namespace != ConnectionNamespace(source) {
		t.Fatalf("new credential namespace %q: %v", namespace, err)
	}
	legacy, err := secretbox.SealBytesTo([]*agekey.Recipient{identity.Recipient()}, ConnectionNamespace(alias), []byte(raw), CredentialMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenConnection(identities, source, legacy); err != nil || got != raw {
		t.Fatalf("existing uppercase credential did not open: %v", err)
	}
	if _, err := OpenConnection(identities, uuid.NewString(), legacy); err == nil {
		t.Fatal("existing credential opened for a different source")
	}
}
