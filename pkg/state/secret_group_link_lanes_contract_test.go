// adr: 20261130214124
package state_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemSecretGroupLinkLanes(t *testing.T) {
	testSecretGroupLinkLanes(t, state.NewMemStore())
}

// An app link's production aliases are one lane that reaches deployments
// named default and production; environment links advance the environment's
// shared secret revision; a link to a deleted app reaches nothing and blocks
// nothing; and a deleted environment takes its links with it.
func testSecretGroupLinkLanes(t *testing.T, store secretGroupLinkTestStore) {
	f := seedRuntimeAppEnv(t, store)
	ctx := t.Context()
	kid := newAgeRecipient(t)
	if _, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: f.account.ID, Name: "lanes"}, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetSecretGroupValue(ctx, "lanes", state.SecretGroupValue{AccountID: f.account.ID, Key: "LANE_KEY",
		Ciphertext: []byte("sealed"), Kid: kid, ValueHash: "lane"}, 10); err != nil {
		t.Fatal(err)
	}
	link := func(target state.SecretGroupLinkTarget) state.SecretGroupLink {
		t.Helper()
		created, _, err := store.LinkSecretGroup(ctx, "lanes", state.SecretGroupLink{AccountID: f.account.ID, Target: target}, 10)
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	inherits := func(scope string) bool {
		t.Helper()
		got, err := store.RuntimeAppValuesForDeployment(ctx, f.account.ID, f.app.ID, f.deployments[scope].ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range got.InheritedSecrets {
			if row.Key == "LANE_KEY" {
				return true
			}
		}
		return false
	}

	production := state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: f.app.ID, Scope: "production"}
	if created := link(production); created.Target.Scope != state.DefaultEnvScope {
		t.Fatalf("app link scope = %q, want production folded into %q", created.Target.Scope, state.DefaultEnvScope)
	}
	if !inherits("default") || !inherits("production") || inherits("stage") {
		t.Fatalf("app link reaches default=%v production=%v stage=%v; want both production lanes only",
			inherits("default"), inherits("production"), inherits("stage"))
	}
	values, err := store.LinkedSecretGroupValues(ctx, f.account.ID, state.SecretGroupLinkTarget{},
		state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: f.app.ID, Scope: "production"})
	if err != nil || len(values) != 1 {
		t.Fatalf("linked values for the production alias = %+v, %v; want LANE_KEY", values, err)
	}
	if err := store.UnlinkSecretGroup(ctx, f.account.ID, "lanes", production); err != nil {
		t.Fatalf("unlink by the production alias: %v", err)
	}

	revisions, ok := any(store).(state.ProjectSharedSecretRevisionReader)
	if !ok {
		t.Fatal("store does not read shared secret revisions")
	}
	revision := func() string {
		t.Helper()
		got, err := revisions.ProjectEnvironmentSharedSecretRevision(ctx, f.account.ID, f.project.ID, "stage")
		if err != nil {
			t.Fatal(err)
		}
		return got.Hash
	}
	before := revision()
	link(state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: f.project.ID, EnvironmentSlug: "stage"})
	linked := revision()
	if linked == before {
		t.Fatal("linking a group to stage left its shared secret revision unchanged")
	}
	if _, err := store.SetSecretGroupValue(ctx, "lanes", state.SecretGroupValue{AccountID: f.account.ID, Key: "LANE_KEY",
		Ciphertext: []byte("rotated"), Kid: kid, ValueHash: "rotated"}, 10); err != nil {
		t.Fatal(err)
	}
	if revision() == linked {
		t.Fatal("rotating a linked group value left stage's shared secret revision unchanged")
	}

	if err := store.UnlinkSecretGroup(ctx, f.account.ID, "lanes",
		state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: f.project.ID, EnvironmentSlug: "stage"}); err != nil {
		t.Fatal(err)
	}

	gone := state.ProjectEnvironment{AccountID: f.account.ID, ProjectID: f.project.ID, Slug: "gone"}
	if _, err := store.CreateProjectEnvironment(ctx, gone); err != nil {
		t.Fatal(err)
	}
	link(state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: f.project.ID, EnvironmentSlug: "gone"})
	if err := store.DeleteProjectEnvironment(ctx, f.account.ID, f.project.ID, "gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, gone); err != nil {
		t.Fatal(err)
	}
	links, err := store.ListSecretGroupLinks(ctx, f.account.ID, "lanes")
	if err != nil || len(links) != 0 {
		t.Fatalf("links after gone was deleted and recreated = %+v, %v; want none", links, err)
	}

	link(state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: f.app.ID, Scope: "stage"})
	if err := store.DeleteSecretGroup(ctx, f.account.ID, "lanes"); !errors.Is(err, state.ErrSecretGroupLinked) {
		t.Fatalf("delete with a live app link = %v, want linked", err)
	}
	if err := store.DeleteApp(ctx, f.app.ID); err != nil {
		t.Fatal(err)
	}
	if links, err := store.ListSecretGroupLinks(ctx, f.account.ID, "lanes"); err != nil || len(links) != 0 {
		t.Fatalf("links to a deleted app = %+v, %v; want none listed", links, err)
	}
	if err := store.DeleteSecretGroup(ctx, f.account.ID, "lanes"); err != nil {
		t.Fatalf("a link to a deleted app blocked deleting the group: %v", err)
	}
}
