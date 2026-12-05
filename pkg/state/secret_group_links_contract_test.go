// adr: 20261130214124
package state_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type secretGroupLinkTestStore = contractTestStore

func TestMemSecretGroupLinks(t *testing.T) {
	testSecretGroupLinks(t, state.NewMemStore())
}

// Linked groups reach a deployment beside its project environment secrets:
// environment groups lose to the project environment's own secrets, app
// groups win over both, and the app's own variables and secrets win over a
// group.
// Within one layer no group outranks another, so a second group giving a
// target the same key is refused.
func testSecretGroupLinks(t *testing.T, store secretGroupLinkTestStore) {
	f := seedRuntimeAppEnv(t, store)
	ctx := t.Context()
	kid := newAgeRecipient(t)
	group := func(name string, keys ...string) {
		t.Helper()
		if _, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: f.account.ID, Name: name}, 10); err != nil {
			t.Fatal(err)
		}
		for _, key := range keys {
			if _, err := store.SetSecretGroupValue(ctx, name, state.SecretGroupValue{AccountID: f.account.ID, Key: key,
				Ciphertext: []byte(name + "-" + key), Kid: kid, ValueHash: fmt.Sprintf("%.16s", name+key)}, 10); err != nil {
				t.Fatal(err)
			}
		}
	}
	production := state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: f.project.ID, EnvironmentSlug: "production"}
	appDefault := state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: f.app.ID, Scope: "default"}
	link := func(name string, target state.SecretGroupLinkTarget) (state.SecretGroupLink, bool, error) {
		return store.LinkSecretGroup(ctx, name, state.SecretGroupLink{AccountID: f.account.ID, Target: target, CreatedBy: f.account.ID}, 3)
	}

	if _, err := store.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{AccountID: f.account.ID, ProjectID: f.project.ID,
		EnvironmentSlug: "production", Key: "STRIPE_KEY", Ciphertext: []byte("project-STRIPE_KEY"), Kid: kid, ValueHash: "project"}, 10); err != nil {
		t.Fatal(err)
	}
	group("shared", "STRIPE_KEY", "SENTRY_DSN", "MODE")
	group("override", "STRIPE_KEY")
	created, isNew, err := link("shared", production)
	if err != nil || !isNew || created.ProjectSlug != f.project.Slug || created.Target != production {
		t.Fatalf("link = %+v %v, %v", created, isNew, err)
	}
	if again, isNew, err := link("shared", production); err != nil || isNew || again.ID != created.ID {
		t.Fatalf("relink = %+v %v, %v; want the existing link", again, isNew, err)
	}
	sources := func(scope string) map[string]string {
		t.Helper()
		got, err := store.RuntimeAppValuesForDeployment(ctx, f.account.ID, f.app.ID, f.deployments[scope].ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := state.NewRuntimeAppConfigFence(got); err != nil {
			t.Fatalf("fence over %+v: %v", got.InheritedSecrets, err)
		}
		out := map[string]string{}
		for _, row := range got.InheritedSecrets {
			out[row.Key] = row.Source + "=" + string(row.Ciphertext)
		}
		return out
	}
	want := map[string]string{"STRIPE_KEY": "=project-STRIPE_KEY", "SENTRY_DSN": "group:shared=shared-SENTRY_DSN"}
	if got := sources("default"); !sameStrings(got, want) {
		t.Fatalf("environment link = %v, want %v (project secret wins, the app's MODE variable wins)", got, want)
	}
	if got := sources("stage"); len(got) != 0 {
		t.Fatalf("stage = %v, want nothing from a production link", got)
	}
	if _, _, err := link("override", appDefault); err != nil {
		t.Fatal(err)
	}
	want["STRIPE_KEY"] = "group:override=override-STRIPE_KEY"
	if got := sources("default"); !sameStrings(got, want) {
		t.Fatalf("app link = %v, want %v (an app group wins)", got, want)
	}
	if err := store.UpsertAppSecretInScope(ctx, f.account.ID, f.app.ID, "default", "STRIPE_KEY", []byte("own")); err != nil {
		t.Fatal(err)
	}
	delete(want, "STRIPE_KEY")
	if got := sources("default"); !sameStrings(got, want) {
		t.Fatalf("with an app secret = %v, want %v (the app's own secret wins)", got, want)
	}

	group("duplicate", "SENTRY_DSN")
	var conflict *state.SecretGroupKeyConflict
	if _, _, err := link("duplicate", production); !errors.As(err, &conflict) || conflict.Key != "SENTRY_DSN" || conflict.OtherGroup != "shared" {
		t.Fatalf("overlapping link = %v, want a SENTRY_DSN conflict with shared", err)
	}
	group("empty")
	if _, _, err := link("empty", production); err != nil {
		t.Fatalf("a group with no shared key links: %v", err)
	}
	if _, err := store.SetSecretGroupValue(ctx, "empty", state.SecretGroupValue{AccountID: f.account.ID, Key: "SENTRY_DSN",
		Ciphertext: []byte("x"), Kid: kid, ValueHash: "x"}, 10); !errors.Is(err, state.ErrSecretGroupKeyConflict) {
		t.Fatalf("new key another linked group provides = %v, want a conflict", err)
	}
	if _, err := store.SetSecretGroupValue(ctx, "shared", state.SecretGroupValue{AccountID: f.account.ID, Key: "SENTRY_DSN",
		Ciphertext: []byte("rotated"), Kid: kid, ValueHash: "rotated"}, 10); err != nil {
		t.Fatalf("rotating an existing key: %v", err)
	}
	if _, _, err := link("override", state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetApp, AppID: f.app.ID, Scope: "stage"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := link("override", state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: f.project.ID, EnvironmentSlug: "stage"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := link("override", state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: f.project.ID, EnvironmentSlug: "other"}); !errors.Is(err, state.ErrSecretGroupLinkLimit) {
		t.Fatalf("fourth link at a limit of 3 = %v, want the limit", err)
	}
	if _, _, err := link("shared", state.SecretGroupLinkTarget{Kind: state.SecretGroupTargetEnvironment, ProjectID: f.project.ID, EnvironmentSlug: "missing"}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("missing environment = %v, want not found", err)
	}
	other, err := store.CreateAccount(ctx, "secret-group-links-other-"+f.app.Slug+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateSecretGroup(ctx, state.SecretGroup{AccountID: other.ID, Name: "foreign"}, 10); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.LinkSecretGroup(ctx, "foreign", state.SecretGroupLink{AccountID: other.ID, Target: appDefault}, 3); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("linking into another namespace = %v, want not found", err)
	}

	// override reaches the app in default and stage, once each, through an
	// app link and an environment link that both cover stage.
	reach, err := store.SecretGroupReach(ctx, f.account.ID, "override")
	if err != nil || len(reach) != 2 || reach[0].Scope != "default" || reach[1].Scope != "stage" || reach[0].AppSlug != f.app.Slug || reach[0].Booted != 0 {
		t.Fatalf("reach = %+v, %v; want the app in default and stage", reach, err)
	}
	if _, err := store.SecretGroupReach(ctx, f.account.ID, "missing"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("reach of a missing group = %v, want not found", err)
	}

	links, err := store.ListSecretGroupLinks(ctx, f.account.ID, "override")
	if err != nil || len(links) != 3 || links[0].Target.Kind != state.SecretGroupTargetApp || links[0].AppSlug != f.app.Slug {
		t.Fatalf("links = %+v, %v", links, err)
	}
	if err := store.DeleteSecretGroup(ctx, f.account.ID, "shared"); !errors.Is(err, state.ErrSecretGroupLinked) {
		t.Fatalf("deleting a linked group = %v, want linked", err)
	}
	env, err := store.ProjectEnvironmentBySlug(ctx, f.account.ID, f.project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	presenceReader := store.(state.SecretGroupReleasePresenceReader)
	presence, err := presenceReader.ReadSecretGroupReleasePresence(ctx, env, f.app.ID, "production")
	beforeUnlink := time.Now().UTC()
	if err != nil || presence.KnownFrom.IsZero() || presence.KnownFrom.After(beforeUnlink) ||
		!presence.Keys["SENTRY_DSN"] || !presence.Keys["STRIPE_KEY"] {
		t.Fatalf("linked group key presence = %+v, %v", presence, err)
	}
	if err := store.UnlinkSecretGroup(ctx, f.account.ID, "shared", production); err != nil {
		t.Fatal(err)
	}
	presence, err = presenceReader.ReadSecretGroupReleasePresence(ctx, env, f.app.ID, "default")
	if err != nil || !presence.KnownFrom.After(beforeUnlink) || presence.Keys["SENTRY_DSN"] || !presence.Keys["STRIPE_KEY"] {
		t.Fatalf("group key presence after unlink = %+v, %v", presence, err)
	}
	if err := store.UnlinkSecretGroup(ctx, f.account.ID, "shared", production); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second unlink = %v, want not found", err)
	}
	if err := store.DeleteSecretGroup(ctx, f.account.ID, "shared"); err != nil {
		t.Fatalf("deleting an unlinked group: %v", err)
	}
	if got := sources("default"); len(got) != 0 {
		t.Fatalf("after unlink = %v, want nothing inherited", got)
	}
}

func sameStrings(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
