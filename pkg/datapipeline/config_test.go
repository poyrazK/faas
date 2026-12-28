package datapipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agekey"
)

func TestWorkerKeysRequireMatchingRecipientAndKeepRotationOverlap(t *testing.T) {
	current, _ := agekey.GenerateClassicIdentity()
	previous, _ := agekey.GenerateClassicIdentity()
	dir := t.TempDir()
	identity := filepath.Join(dir, "pipeline.age")
	recipient := identity + ".pub"
	for name, value := range map[string]string{identity: current.String(), identity + ".previous": previous.String(), recipient: current.Recipient().String()} {
		if err := os.WriteFile(name, []byte(value), 0400); err != nil {
			t.Fatal(err)
		}
	}
	c := Config{Enabled: true, Accounts: []string{uuid.NewString()}, Hosts: []string{"db.example"}, CIDRs: []string{"203.0.113.4/32"}, IdentityPath: identity, RecipientPath: recipient}
	if _, err := c.Policy(); err != nil {
		t.Fatal(err)
	}
	keys, err := c.LoadIdentities()
	if err != nil || len(keys) != 2 || keys[0].String() != current.String() || keys[1].String() != previous.String() {
		t.Fatal("rotation overlap unavailable", err)
	}
	if err = os.Chmod(recipient, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(recipient, []byte(previous.Recipient().String()+"\n"), 0400); err != nil {
		t.Fatal(err)
	}
	if _, err = c.LoadIdentities(); err == nil {
		t.Fatal("worker accepted a sealing key it cannot currently decrypt")
	}
	c.Hosts = []string{"*.example"}
	if _, err = c.Policy(); err == nil {
		t.Fatal("wildcard destination policy accepted")
	}
	c.Enabled = false
	if _, err = c.LoadIdentities(); err == nil {
		t.Fatal("disabled worker started")
	}
}

func TestPilotAccountMatchesEquivalentUUID(t *testing.T) {
	id := uuid.NewString()
	cfg := Config{Enabled: true, Accounts: []string{strings.ToUpper(id)}, Hosts: []string{"db.example"}, CIDRs: []string{"203.0.113.4/32"}, IdentityPath: "/unused/identity", RecipientPath: "/unused/recipient"}
	if _, err := cfg.Policy(); err != nil {
		t.Fatal(err)
	}
	if !cfg.Allowed(id) || !cfg.Allowed(strings.ToUpper(id)) {
		t.Fatal("equivalent account UUID was denied")
	}
	if cfg.Allowed("invalid") || cfg.Allowed(uuid.NewString()) {
		t.Fatal("unlisted account was admitted")
	}
}
