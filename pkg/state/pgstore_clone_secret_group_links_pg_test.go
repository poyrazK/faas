//go:build !no_pg

package state

import (
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// A durable clone's materialization skips a captured group that has been
// deleted, and one that would give the stage a key an already linked group
// gives (ADR-20261130214124 amendment 1): the first in ID order is kept.
func TestPgLinkCloneSecretGroupsSkipsDeletedAndConflicting(t *testing.T) {
	s := NewPgStore(pgtest.OpenMigrated(t))
	ctx := t.Context()
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	kid := identity.Recipient().String()
	acct, err := s.CreateAccount(ctx, "clone-links-"+uuid.NewString()[:8]+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, Project{AccountID: acct.ID, Slug: "clone-links-" + uuid.NewString()[:8]})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateProjectEnvironment(ctx, ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "qa"}); err != nil {
		t.Fatal(err)
	}
	groups := map[string]string{}
	for _, name := range []string{"a", "b"} {
		group, err := s.CreateSecretGroup(ctx, SecretGroup{AccountID: acct.ID, Name: name}, 10)
		if err != nil {
			t.Fatal(err)
		}
		groups[name] = group.ID
		if _, err := s.SetSecretGroupValue(ctx, name, SecretGroupValue{AccountID: acct.ID, Key: "STRIPE_KEY",
			Ciphertext: []byte(name), Kid: kid, ValueHash: name}, 10); err != nil {
			t.Fatal(err)
		}
	}
	first, second := groups["a"], groups["b"]
	if canonicalMemUUID(second) < canonicalMemUUID(first) {
		first, second = second, first
	}
	captured, err := normalizeCloneSharedSecrets(projectCloneSharedSecrets{GroupLinks: []string{second, first, uuid.NewString()}})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := linkCloneSecretGroupsTx(ctx, tx, sqlc.New(), mustPgUUID(acct.ID), mustPgUUID(project.ID), "qa", captured.GroupLinks); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	target, err := readCloneSharedSecretsDB(ctx, s.pool, acct.ID, project.ID, "qa")
	if err != nil {
		t.Fatal(err)
	}
	if len(target.GroupLinks) != 1 || canonicalMemUUID(target.GroupLinks[0]) != canonicalMemUUID(first) {
		t.Fatalf("qa links = %v, want only %s", target.GroupLinks, first)
	}
	if err := validateCloneSharedSecretsProof(&captured, target); err != nil {
		t.Fatalf("proof refused the stage without the deleted and conflicting groups: %v", err)
	}
}
