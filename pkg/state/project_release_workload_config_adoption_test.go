package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseWorkloadConfigAdoption(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	account, err := store.CreateAccount(ctx, "adoption@example.com", api.PlanPro)
	check(err)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "adoption"})
	check(err)
	const scope = "staging"
	const key = "QUEUE_BATCH_SIZE"
	env, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: scope})
	check(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "worker",
		Status: state.AppActive, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	check(err)
	deployment, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: scope, ImageDigest: "sha256:adoption"})
	check(err)
	check(store.MarkDeploymentLive(ctx, deployment.ID))
	members := []state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: deployment.ID}}
	release, err := store.PublishProjectReleaseSet(ctx, account.ID, project.ID, scope, 1800, members)
	check(err)
	boot := func(inputs state.RuntimeConfigInputs) {
		t.Helper()
		instance, err := store.CreateInstanceWithMode(ctx, app.ID, deployment.ID, string(state.StateColdBooting), 128,
			state.DefaultLocalNodeName, "", string(state.InstanceModeService))
		check(err)
		inputs.Scope, inputs.Boundary = scope, time.Now()
		_, err = store.PublishInstanceRuntimeWithConfig(ctx, instance.ID, instance.State, "fixture", "10.0.0.2", 1000, instance.WakeID, inputs)
		check(err)
	}
	check(store.UpsertAppEnvInScope(ctx, account.ID, app.ID, scope, key, "20"))
	boot(state.RuntimeConfigInputs{Variables: map[string]string{key: "20"}})
	check(store.UpsertAppEnvInScope(ctx, account.ID, app.ID, scope, key, "10"))
	boot(state.RuntimeConfigInputs{Variables: map[string]string{key: "10"}})
	boot(state.RuntimeConfigInputs{ProjectConfig: &state.RuntimeProjectConfig{EnvironmentID: env.ID}, InheritedSecretKeys: []string{}})
	boot(state.RuntimeConfigInputs{Variables: map[string]string{key: "10"}, SecretVersions: map[string]int64{scope + "/" + key: 1}})
	targets := []state.ProjectReleaseWorkloadConfigTarget{{AppID: app.ID, AppSlug: app.Slug, DeploymentID: deployment.ID, Keys: []string{key}, KeyCount: 1}}
	read := func() api.ProjectReleaseWorkloadConfigAdoption {
		t.Helper()
		adoption, err := store.ProjectReleaseWorkloadConfigAdoption(ctx, account.ID, project.ID, scope, release.ID, targets)
		check(err)
		return adoption
	}
	active := read()
	if active.ObservedAt == nil || active.Status != api.ProjectReleaseConfigAdoptionObserved || len(active.Workloads) != 1 {
		t.Fatalf("active observation = %+v", active)
	}
	counts := active.Workloads[0]
	if counts.Running != 4 || counts.Matching != 1 || counts.Different != 2 || counts.Unknown != 1 || counts.CheckedKeyCount != 1 {
		t.Fatalf("workload counts = %+v", counts)
	}
	check(store.UpsertAppEnvInScope(ctx, account.ID, app.ID, scope, key, ""))
	counts = read().Workloads[0]
	if counts.Running != 4 || counts.Matching != 0 || counts.Different != 3 || counts.Unknown != 1 {
		t.Fatalf("an empty value should differ from proven absence: %+v", counts)
	}
	check(store.DeleteAppEnvInScope(ctx, account.ID, app.ID, scope, key))
	counts = read().Workloads[0]
	if counts.Running != 4 || counts.Matching != 1 || counts.Different != 2 || counts.Unknown != 1 {
		t.Fatalf("adoption after deleting the override = %+v", counts)
	}
	publishConfig := func(raw string) int64 {
		t.Helper()
		values, hash, err := api.NormalizeProjectEnvironmentConfig([]byte(raw))
		check(err)
		config, err := store.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{
			AccountID: account.ID, ProjectID: project.ID, EnvironmentSlug: scope, Values: values, ConfigHash: hash,
		})
		check(err)
		return config.Version
	}
	inherited := publishConfig(`{"QUEUE_BATCH_SIZE":20}`)
	boot(state.RuntimeConfigInputs{ProjectConfig: &state.RuntimeProjectConfig{EnvironmentID: env.ID, Version: inherited}})
	cleared := publishConfig(`{"QUEUE_BATCH_SIZE":{"document_only":true}}`)
	boot(state.RuntimeConfigInputs{
		ProjectConfig: &state.RuntimeProjectConfig{EnvironmentID: env.ID, Version: cleared}, InheritedSecretKeys: []string{},
	})
	boot(state.RuntimeConfigInputs{})
	boot(state.RuntimeConfigInputs{ProjectConfig: &state.RuntimeProjectConfig{EnvironmentID: env.ID, Version: cleared + 1}})
	counts = read().Workloads[0]
	if counts.Running != 8 || counts.Matching != 2 || counts.Different != 3 || counts.Unknown != 3 {
		t.Fatalf("adoption after removing the shared fallback = %+v", counts)
	}
	_, err = store.SetProjectEnvironmentSecret(ctx, state.ProjectEnvironmentSecret{
		AccountID: account.ID, ProjectID: project.ID, EnvironmentSlug: scope, Key: key,
		Ciphertext: []byte("sealed-fixture"), Kid: "fixture", ValueHash: "fixture",
	}, 10)
	check(err)
	boot(state.RuntimeConfigInputs{
		ProjectConfig: &state.RuntimeProjectConfig{EnvironmentID: env.ID, Version: cleared}, InheritedSecretKeys: []string{key},
	})
	boot(state.RuntimeConfigInputs{ProjectConfig: &state.RuntimeProjectConfig{EnvironmentID: env.ID, Version: cleared}})
	check(store.DeleteProjectEnvironmentSecret(ctx, account.ID, project.ID, scope, key))
	counts = read().Workloads[0]
	if counts.Running != 10 || counts.Matching != 2 || counts.Different != 4 || counts.Unknown != 4 {
		t.Fatalf("adoption after removing a sealed fallback = %+v", counts)
	}
	const source = "SEALED_BATCH_SIZE"
	check(store.UpsertAppSecretInScope(ctx, account.ID, app.ID, scope, source, []byte("sealed-fixture")))
	check(store.SetAppEnvironmentSecretReference(ctx, state.AppEnvironmentSecretReferenceTarget{
		AccountID: account.ID, AppID: app.ID, EnvironmentID: env.ID, Scope: scope,
	}, key, api.SecretRefPrefix+source))
	counts = read().Workloads[0]
	if counts.Running != 10 || counts.Matching != 0 || counts.Different != 0 || counts.Unknown != 10 {
		t.Fatalf("a scoped secret alias is opaque to the plain config review: %+v", counts)
	}
	_, err = store.PublishProjectReleaseSet(ctx, account.ID, project.ID, scope, 1800, members)
	check(err)
	inactive := read()
	if inactive.Status != api.ProjectReleaseConfigAdoptionInactive || len(inactive.Workloads) != 0 {
		t.Fatalf("inactive observation = %+v", inactive)
	}
}
