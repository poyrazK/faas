package state

import (
	"errors"
	"testing"
	"time"
)

// A durable clone writes the shared secrets it captured, sealed and
// unchanged, with the cloned apps' references and suppressions; publication
// proves the stage holds exactly them (ADR-20261104120000 amendment
// 2026-11-21).
func TestMemCloneSharedSecretsMaterializeAndProve(t *testing.T) {
	const app, other = "00000000000000000000000000000002", "00000000000000000000000000000003"
	m := NewMemStore()
	m.apps[app] = App{ID: app, AccountID: "acct", ProjectID: "proj"}
	m.apps[other] = App{ID: other, AccountID: "acct", ProjectID: "proj"}
	m.projectEnvironments["stage-id"] = ProjectEnvironment{ID: "stage-id", AccountID: "acct", ProjectID: "proj", Slug: "stage"}
	captured, err := normalizeCloneSharedSecrets(projectCloneSharedSecrets{
		Secrets:      []projectCloneSharedSecret{{Key: "DATABASE_PASSWORD", Ciphertext: []byte("sealed"), Kid: "kid", ValueHash: "ab", SecretVersion: 3}},
		Refs:         []projectCloneSecretRef{{AppID: app, Key: "DB_PASS", SecretName: "DATABASE_PASSWORD"}, {AppID: other, Key: "DB_PASS", SecretName: "DATABASE_PASSWORD"}},
		Suppressions: []projectCloneSecretSuppression{{AppID: app, Key: "API_TOKEN"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	scoped := captured.forApps(map[string]bool{canonicalMemUUID(app): true})
	if len(scoped.Refs) != 1 || len(scoped.Suppressions) != 1 {
		t.Fatalf("scoped to the cloned app = %+v", scoped)
	}
	clone := ProjectEnvironmentClone{AccountID: "acct", ProjectID: "proj", TargetSlug: "stage"}
	secrets, refs := m.materializeCloneSharedSecretsLocked(clone, m.projectEnvironments["stage-id"], scoped, time.Now().UTC())
	if secrets != 1 || refs != 1 {
		t.Fatalf("materialized %d secrets, %d refs", secrets, refs)
	}
	stored := m.projectEnvironmentSecrets[projectEnvironmentSecretKey("proj", "stage", "DATABASE_PASSWORD")]
	if string(stored.Ciphertext) != "sealed" || stored.Kid != "kid" || stored.SecretVersion != 3 {
		t.Fatalf("stored secret = %+v", stored)
	}
	target, err := m.cloneSharedSecretsLocked("acct", "proj", "stage")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCloneSharedSecretsProof(&scoped, target); err != nil {
		t.Fatalf("proof of the copy: %v", err)
	}
	stored.Ciphertext = []byte("other")
	m.projectEnvironmentSecrets[projectEnvironmentSecretKey("proj", "stage", "DATABASE_PASSWORD")] = stored
	if target, err = m.cloneSharedSecretsLocked("acct", "proj", "stage"); err != nil {
		t.Fatal(err)
	}
	if err := validateCloneSharedSecretsProof(&scoped, target); !errors.Is(err, ErrConflict) {
		t.Fatalf("proof accepted a changed envelope: %v", err)
	}
	if err := validateCloneSharedSecretsProof(nil, target); err != nil {
		t.Fatalf("a capture without shared secrets needs no proof: %v", err)
	}
}

// A durable clone links the stage to the secret groups its source is linked
// to, skips a group deleted since the capture, and publication proves the
// stage holds exactly the captured links (ADR-20261130214124 amendment 1).
func TestMemCloneSecretGroupLinksMaterializeAndProve(t *testing.T) {
	const group, gone = "00000000000000000000000000000010", "00000000000000000000000000000011"
	m := NewMemStore()
	m.projectEnvironments["stage-id"] = ProjectEnvironment{ID: "stage-id", AccountID: "acct", ProjectID: "proj", Slug: "stage"}
	m.secretGroups = map[string]SecretGroup{group: {ID: group, AccountID: "acct", Name: "stripe"}}
	captured, err := normalizeCloneSharedSecrets(projectCloneSharedSecrets{GroupLinks: []string{group}})
	if err != nil {
		t.Fatal(err)
	}
	if hash := cloneSharedSecretsHash(&projectCloneSharedSecrets{}); hash == cloneSharedSecretsHash(&captured) {
		t.Fatal("a capture with links hashes like one without")
	}
	clone := ProjectEnvironmentClone{AccountID: "acct", ProjectID: "proj", TargetSlug: "stage"}
	m.materializeCloneSharedSecretsLocked(clone, m.projectEnvironments["stage-id"], captured.forApps(nil), time.Now().UTC())
	target, err := m.cloneSharedSecretsLocked("acct", "proj", "stage")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCloneSharedSecretsProof(&captured, target); err != nil {
		t.Fatalf("proof of the linked stage: %v", err)
	}
	// A captured group deleted before materialization is skipped, and the
	// proof accepts the stage without it; a link that was not captured fails.
	withGone, err := normalizeCloneSharedSecrets(projectCloneSharedSecrets{GroupLinks: []string{group, gone}})
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCloneSharedSecretsProof(&withGone, target); err != nil {
		t.Fatalf("proof refused a stage without a group deleted since capture: %v", err)
	}
	if err := validateCloneSharedSecretsProof(&projectCloneSharedSecrets{}, target); !errors.Is(err, ErrConflict) {
		t.Fatalf("proof accepted a stage link that was not captured: %v", err)
	}
	// Materializing again does not link the group twice.
	m.materializeCloneSharedSecretsLocked(clone, m.projectEnvironments["stage-id"], captured.forApps(nil), time.Now().UTC())
	if n := len(m.environmentSecretGroupIDsLocked("acct", "proj", "stage")); n != 1 {
		t.Fatalf("stage holds %d links to the group after a second materialize, want 1", n)
	}
}

// A captured group that would give the stage a key another captured group
// already gives is skipped, as LinkSecretGroup refuses it; the first in ID
// order is kept and the proof accepts the stage.
func TestMemCloneSecretGroupLinksSkipConflictingGroup(t *testing.T) {
	const first, second = "00000000000000000000000000000020", "00000000000000000000000000000021"
	m := NewMemStore()
	m.projectEnvironments["qa-id"] = ProjectEnvironment{ID: "qa-id", AccountID: "acct", ProjectID: "proj", Slug: "qa"}
	m.secretGroups = map[string]SecretGroup{
		first:  {ID: first, AccountID: "acct", Name: "a"},
		second: {ID: second, AccountID: "acct", Name: "b"},
	}
	m.secretGroupValues = map[string]SecretGroupValue{
		secretGroupValueKey(first, "STRIPE_KEY"):  {GroupID: first, Key: "STRIPE_KEY"},
		secretGroupValueKey(second, "STRIPE_KEY"): {GroupID: second, Key: "STRIPE_KEY"},
	}
	captured, err := normalizeCloneSharedSecrets(projectCloneSharedSecrets{GroupLinks: []string{second, first}})
	if err != nil {
		t.Fatal(err)
	}
	clone := ProjectEnvironmentClone{AccountID: "acct", ProjectID: "proj", TargetSlug: "qa"}
	m.materializeCloneSharedSecretsLocked(clone, m.projectEnvironments["qa-id"], captured.forApps(nil), time.Now().UTC())
	linked := m.environmentSecretGroupIDsLocked("acct", "proj", "qa")
	if len(linked) != 1 || linked[0] != first {
		t.Fatalf("qa links = %v, want only %s", linked, first)
	}
	target, err := m.cloneSharedSecretsLocked("acct", "proj", "qa")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCloneSharedSecretsProof(&captured, target); err != nil {
		t.Fatalf("proof refused the stage without the conflicting group: %v", err)
	}
}

func TestNormalizeCloneSharedSecretsRefusesDuplicatesAndBadRows(t *testing.T) {
	secret := projectCloneSharedSecret{Key: "K", Ciphertext: []byte("c"), Kid: "kid", ValueHash: "h", SecretVersion: 1}
	for name, in := range map[string]projectCloneSharedSecrets{
		"duplicate secret": {Secrets: []projectCloneSharedSecret{secret, secret}},
		"empty envelope":   {Secrets: []projectCloneSharedSecret{{Key: "K", Kid: "kid", ValueHash: "h", SecretVersion: 1}}},
		"bad key":          {Secrets: []projectCloneSharedSecret{{Key: "1K", Ciphertext: []byte("c"), Kid: "kid", ValueHash: "h", SecretVersion: 1}}},
		"duplicate ref":    {Refs: []projectCloneSecretRef{{AppID: "a", Key: "K", SecretName: "S"}, {AppID: "a", Key: "K", SecretName: "T"}}},
		"duplicate group":  {GroupLinks: []string{"00000000000000000000000000000010", "00000000000000000000000000000010"}},
		"empty group":      {GroupLinks: []string{""}},
	} {
		if _, err := normalizeCloneSharedSecrets(in); !errors.Is(err, ErrConflict) {
			t.Fatalf("%s accepted: %v", name, err)
		}
	}
}
