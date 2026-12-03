// adr: 20261130214124
package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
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
	// App links leave with the app: a restored app starts unlinked.
	if _, err := store.RestoreApp(ctx, f.app.ID, api.MustLimitsFor(api.PlanScale)); err != nil {
		t.Fatal(err)
	}
	if links, err := store.ListSecretGroupLinks(ctx, f.account.ID, "lanes"); err != nil || len(links) != 0 {
		t.Fatalf("links after the app was restored = %+v, %v; want none", links, err)
	}
	if err := store.DeleteSecretGroup(ctx, f.account.ID, "lanes"); err != nil {
		t.Fatalf("a link to a deleted app blocked deleting the group: %v", err)
	}
}

func TestMemSecretGroupReachStaleInstances(t *testing.T) {
	testSecretGroupReachStaleInstances(t, state.NewMemStore())
}

// An instance that booted before a group value changed counts as stale until
// it boots again, and an unset keeps it stale after its retained version is
// purged.
func testSecretGroupReachStaleInstances(t *testing.T, store secretGroupLinkTestStore) {
	f := seedRuntimeAppEnv(t, store)
	ctx := t.Context()
	kid := newAgeRecipient(t)
	if _, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: f.account.ID, Name: "stale"}, 10); err != nil {
		t.Fatal(err)
	}
	set := func(key, hash string) {
		t.Helper()
		if _, err := store.SetSecretGroupValue(ctx, "stale", state.SecretGroupValue{AccountID: f.account.ID, Key: key,
			Ciphertext: []byte(hash), Kid: kid, ValueHash: hash}, 10); err != nil {
			t.Fatal(err)
		}
	}
	set("STALE_KEY", "v1")
	set("GONE_KEY", "g1")
	if _, _, err := store.LinkSecretGroup(ctx, "stale", state.SecretGroupLink{AccountID: f.account.ID,
		Target: state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: f.app.ID, Scope: "stage"}}, 10); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	node := runtimeSecretNodeForTest(t, store)
	guarded := state.WithRuntimeGenerationGuard(ctx, f.app.ID, secretGroupTestGeneration(t, store, f.app.ID))
	inst, err := store.CreateInstance(guarded, f.app.ID, f.deployments["stage"].ID, string(state.StateColdBooting), 256, node, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateInstanceState(ctx, inst.ID, string(state.StateRunning)); err != nil {
		t.Fatal(err)
	}
	stale := func() (booted, stale int) {
		t.Helper()
		reach, err := store.SecretGroupReach(ctx, f.account.ID, "stale")
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range reach {
			if row.Scope == "stage" {
				return row.Booted, row.Stale
			}
		}
		t.Fatalf("reach = %+v; want the stage scope", reach)
		return 0, 0
	}
	if booted, n := stale(); booted != 1 || n != 0 {
		t.Fatalf("after boot: booted %d stale %d; want 1 and 0", booted, n)
	}
	time.Sleep(20 * time.Millisecond)
	if err := store.DeleteSecretGroupValue(ctx, f.account.ID, "stale", "GONE_KEY"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PurgeSecretGroupValueVersions(ctx, f.account.ID, "stale", "GONE_KEY"); err != nil {
		t.Fatal(err)
	}
	if booted, n := stale(); booted != 1 || n != 1 {
		t.Fatalf("after an unset with its history purged: booted %d stale %d; want 1 and 1", booted, n)
	}
}

func TestMemSecretGroupCloneLinks(t *testing.T) {
	testSecretGroupCloneLinks(t, state.NewMemStore())
}

// A clone of an environment is linked to the groups its source is linked to,
// so its services boot with the same group keys (ADR-20261130214124
// amendment 1); the source keeps its links.
func testSecretGroupCloneLinks(t *testing.T, store secretGroupLinkTestStore) {
	f := seedRuntimeAppEnv(t, store)
	ctx := t.Context()
	if _, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: f.account.ID, Name: "cloned"}, 10); err != nil {
		t.Fatal(err)
	}
	stage := state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: f.project.ID, EnvironmentSlug: "stage"}
	if _, _, err := store.LinkSecretGroup(ctx, "cloned", state.SecretGroupLink{AccountID: f.account.ID, Target: stage}, 10); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CloneProjectEnvironment(ctx, state.ProjectEnvironmentClone{
		AccountID: f.account.ID, ProjectID: f.project.ID, SourceSlug: "stage", TargetSlug: "qa",
	}, api.MustLimitsFor(api.PlanPro)); err != nil {
		t.Fatal(err)
	}
	links, err := store.ListSecretGroupLinks(ctx, f.account.ID, "cloned")
	if err != nil {
		t.Fatal(err)
	}
	envs := map[string]bool{}
	for _, link := range links {
		envs[link.Target.EnvironmentSlug] = true
	}
	if len(links) != 2 || !envs["stage"] || !envs["qa"] {
		t.Fatalf("links after cloning stage to qa = %+v; want stage and qa", links)
	}
}

func TestMemSecretGroupRotateMustExist(t *testing.T) {
	testSecretGroupRotateMustExist(t, state.NewMemStore())
}

// A rotate (MustExist) replaces an existing key only: once the key is unset
// it is ErrNotFound and does not bring the key back.
func testSecretGroupRotateMustExist(t *testing.T, store secretGroupLinkTestStore) {
	f := seedRuntimeAppEnv(t, store)
	ctx := t.Context()
	kid := newAgeRecipient(t)
	if _, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: f.account.ID, Name: "rotate"}, 10); err != nil {
		t.Fatal(err)
	}
	value := func(hash string, mustExist bool) state.SecretGroupValue {
		return state.SecretGroupValue{AccountID: f.account.ID, Key: "ROTATED", Ciphertext: []byte(hash), Kid: kid, ValueHash: hash, MustExist: mustExist}
	}
	if _, err := store.SetSecretGroupValue(ctx, "rotate", value("new", true), 10); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("rotate of a missing key = %v, want not found", err)
	}
	if _, err := store.SetSecretGroupValue(ctx, "rotate", value("v1", false), 10); err != nil {
		t.Fatal(err)
	}
	if got, err := store.SetSecretGroupValue(ctx, "rotate", value("v2", true), 10); err != nil || got.SecretVersion != 2 {
		t.Fatalf("rotate of an existing key = %+v, %v", got, err)
	}
	if err := store.DeleteSecretGroupValue(ctx, f.account.ID, "rotate", "ROTATED"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetSecretGroupValue(ctx, "rotate", value("v3", true), 10); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("rotate after unset = %v, want not found", err)
	}
	if values, err := store.ListSecretGroupValues(ctx, f.account.ID, "rotate"); err != nil || len(values) != 0 {
		t.Fatalf("values after a refused rotate = %+v, %v; want none", values, err)
	}
}

func secretGroupTestGeneration(t *testing.T, store secretGroupLinkTestStore, appID string) int64 {
	t.Helper()
	g, err := any(store).(state.AppRuntimeGenerationReader).AppRuntimeGeneration(t.Context(), appID)
	if err != nil {
		t.Fatal(err)
	}
	return g
}
