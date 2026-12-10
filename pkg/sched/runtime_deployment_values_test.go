// adr: 590
package sched_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasediff"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

func TestReleaseDiffKeepsTheEffectiveConfigOfAStagedStartup(t *testing.T) {
	ctx := t.Context()
	mem := state.NewMemStore()
	account, err := mem.CreateAccount(ctx, "release-config@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := mem.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "release-config"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := mem.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "release-config-api",
		RAMMB: 256, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	setProjectConfig := func(value string) {
		t.Helper()
		data, _ := json.Marshal(map[string]string{"LOG_LEVEL": value})
		vars, hash, err := api.NormalizeProjectEnvironmentConfig(data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mem.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{
			AccountID: account.ID, ProjectID: project.ID, EnvironmentSlug: "production", Values: vars, ConfigHash: hash,
		}); err != nil {
			t.Fatal(err)
		}
	}
	writeRevision := func(n int) state.ConfigRevision {
		t.Helper()
		if err := mem.UpsertAppEnvInScope(ctx, account.ID, app.ID, "default", "DIRECT", strconv.Itoa(n)); err != nil {
			t.Fatal(err)
		}
		rev, err := mem.FinishConfigChange(ctx, state.ConfigChangeFinish{AccountID: account.ID, AppID: app.ID, Scope: "default",
			Source: state.ConfigSourceEnvSet, Key: "DIRECT", Now: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return rev
	}
	deploy := func(stage bool) state.Deployment {
		t.Helper()
		d, err := mem.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:same-image", TrafficPercentExplicit: stage})
		if err != nil {
			t.Fatal(err)
		}
		if err := mem.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d
	}
	engine := sched.XNewEngine(t, mem, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	start := func(d state.Deployment) {
		t.Helper()
		if _, err := engine.Wake(ctx, app.ID, d.ID, "", ""); err != nil {
			t.Fatal(err)
		}
	}

	setProjectConfig("before-first-start")
	if err := mem.UpsertAppSecretInScope(ctx, account.ID, app.ID, "default", "TOKEN", []byte("sealed-old")); err != nil {
		t.Fatal(err)
	}
	initial := writeRevision(0)
	a := deploy(false)
	start(a)
	b := deploy(true)
	if _, err := mem.DeploymentRuntimeConfig(ctx, b.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("staged release already has startup evidence: %v", err)
	}
	setProjectConfig("when-staged-release-started")
	if err := mem.UpsertAppSecretInScope(ctx, account.ID, app.ID, "default", "TOKEN", []byte("sealed-new")); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.UpdateDeploymentTraffic(ctx, b.ID, 100); err != nil {
		t.Fatal(err)
	}
	start(b)
	setProjectConfig("edited-after-start")
	for i := 1; i <= api.ConfigRevisionsRetained; i++ {
		writeRevision(i)
	}
	if _, err := mem.GetConfigRevision(ctx, app.ID, "default", initial.Revision); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("original history revision still retained: %v", err)
	}

	from, err := mem.DeploymentRuntimeConfig(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	to, err := mem.DeploymentRuntimeConfig(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	diff := releasediff.Compare(releasediff.Inputs{App: app, From: &a, To: b, FromRuntimeConfig: &from, ToRuntimeConfig: &to})
	want := api.ReleaseDiffKey{Key: "LOG_LEVEL", Change: api.ReleaseDiffChanged,
		FromOrigin: api.ReleaseDiffProjectEnvironmentConfig, ToOrigin: api.ReleaseDiffProjectEnvironmentConfig}
	if diff.Code.Changed || !diff.Config.Known || len(diff.Config.Variables) != 1 || diff.Config.Variables[0] != want {
		t.Fatalf("configuration diff after pruning = %+v, code = %+v", diff.Config, diff.Code)
	}
	if len(diff.Config.Secrets) != 1 || diff.Config.Secrets[0].Key != "TOKEN" || diff.Config.Secrets[0].Change != api.ReleaseDiffChanged {
		t.Fatalf("secret version diff = %+v", diff.Config.Secrets)
	}
	raw, err := json.Marshal(diff.Config)
	if err != nil || strings.Contains(string(raw), "when-staged-release-started") || strings.Contains(string(raw), to.Variables["LOG_LEVEL"].Fingerprint) {
		t.Fatalf("configuration diff leaked inputs or fingerprints: %s, %v", raw, err)
	}
}

func TestReleaseDiffKeepsThePostgresBindingDeliveredAtStartup(t *testing.T) {
	ctx := t.Context()
	mem := state.NewMemStore()
	account, app, _ := sched.SeedApp(t, mem, api.PlanPro, 256, 5)
	engine := sched.XNewEngine(t, mem, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	startWith := func(name string) state.Deployment {
		t.Helper()
		err := mem.PutManagedPostgresSecret(ctx, state.AppSecret{
			AccountID: account.ID, AppID: app.ID, Scope: "default", Key: "DATABASE_URL",
			Ciphertext: []byte("sealed-value-" + name), ManagedPostgresBindingID: uuid.NewString(),
			ManagedPostgresDatabaseID: uuid.NewString(), ManagedPostgresDatabaseName: name,
			ManagedPostgresAccess: "read_write", ManagedCredentialRef: "private-" + name, ManagedCredentialGeneration: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		d, err := mem.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:release-postgres"})
		if err != nil {
			t.Fatal(err)
		}
		if err := mem.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Wake(ctx, app.ID, d.ID, "", ""); err != nil {
			t.Fatal(err)
		}
		if err := mem.DeleteManagedPostgresSecret(ctx, "private-"+name); err != nil {
			t.Fatal(err)
		}
		return d
	}
	a, b := startWith("orders-primary"), startWith("orders-v2")
	from, err := mem.DeploymentRuntimeConfig(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	to, err := mem.DeploymentRuntimeConfig(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	diff := releasediff.Compare(releasediff.Inputs{App: app, From: &a, To: b, FromRuntimeConfig: &from, ToRuntimeConfig: &to})
	items := diff.Bindings.Runtime.Items
	if len(items) != 1 || !items[0].DatabaseChanged || items[0].Key != "DATABASE_URL" ||
		items[0].From.DatabaseName != "orders-primary" || items[0].To.DatabaseName != "orders-v2" {
		t.Fatalf("recorded bindings = %+v", items)
	}
	raw, err := json.Marshal(diff.Bindings)
	for _, private := range []string{"sealed-value-", "private-", from.Postgres["DATABASE_URL"].BindingID, "credential_generation"} {
		if err != nil || private == "" || strings.Contains(string(raw), private) {
			t.Fatalf("binding diff contains private metadata, or evidence was not captured: %v", err)
		}
	}
}

type rotatingRuntimeValuesStore struct {
	Store     state.Store
	afterRead func()
	reads     int
}

func (s *rotatingRuntimeValuesStore) RuntimeAppValuesForDeployment(ctx context.Context, accountID, appID, deploymentID string) (state.RuntimeAppValuesSnapshot, error) {
	snapshot, err := s.Store.RuntimeAppValuesForDeployment(ctx, accountID, appID, deploymentID)
	s.reads++
	if err == nil && s.afterRead != nil {
		s.afterRead()
	}
	return snapshot, err
}

func TestBuildAppSpecForMigrationUsesOneOwnedValuesSnapshot(t *testing.T) {
	ctx := t.Context()
	mem := state.NewMemStore()
	account, _, _ := sched.SeedApp(t, mem, api.PlanPro, 256, 5)
	project, err := mem.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "migration-values"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := mem.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "migration-values", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "stage"}); err != nil {
		t.Fatal(err)
	}
	settings, err := state.WorkloadSettingsFromApp(app)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.PutProjectEnvironmentWorkloadSpec(ctx, account.ID, project.ID, "stage", app.ID, 0, settings); err != nil {
		t.Fatal(err)
	}
	deployment, err := mem.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "stage", Status: state.DeployLive,
		OverrideEnvSecrets: json.RawMessage(`{"MAIN_TOKEN":"secret:MAIN_TOKEN"}`),
		Sidecars:           json.RawMessage(`[{"name":"proxy","type":"sidecar","env_secrets":{"DATABASE_URL":"secret:DATABASE_URL"}}]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	instance, err := mem.CreateInstance(ctx, app.ID, deployment.ID, string(state.StateRunning), 256, "dying", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.SetDeploymentSidecarLayer(ctx, state.DeploymentSidecarLayer{DeploymentID: deployment.ID, SidecarName: "proxy", StorageKey: "apps/app/proxy.ext4"}); err != nil {
		t.Fatal(err)
	}
	write := func(scope, version string) {
		t.Helper()
		if err := mem.UpsertAppEnvInScope(ctx, account.ID, app.ID, scope, "MODE", scope+"-"+version); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"MAIN_TOKEN", "DATABASE_URL", "UNGRANTED_TOKEN"} {
			if err := mem.UpsertAppSecretInScope(ctx, account.ID, app.ID, scope, key, []byte(scope+"-"+key+"-"+version)); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("default", "production")
	write("stage", "before")
	store := &rotatingRuntimeValuesStore{Store: mem, afterRead: func() { write("stage", "after") }}
	engine := sched.XNewEngine(t, statetest.NewStore(store), &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	spec, err := engine.BuildAppSpecForMigration(ctx, instance.ID)
	if err != nil {
		t.Fatal(err)
	}
	mode := ""
	for _, row := range spec.APIEnv {
		if row.Key == "MODE" {
			mode = row.Value
		}
	}
	if store.reads != 1 || mode != "stage-before" || len(spec.SealedEnv) != 1 || spec.SealedEnv[0].Key != "MAIN_TOKEN" || string(spec.SealedEnv[0].Ciphertext) != "stage-MAIN_TOKEN-before" ||
		len(spec.Sidecars) != 1 || len(spec.Sidecars[0].SealedSecrets) != 1 || spec.Sidecars[0].SealedSecrets[0].Key != "DATABASE_URL" || string(spec.Sidecars[0].SealedSecrets[0].Ciphertext) != "stage-DATABASE_URL-before" {
		t.Fatalf("mixed boot inputs: reads=%d mode=%q main=%+v sidecars=%+v", store.reads, mode, spec.SealedEnv, spec.Sidecars)
	}
	if err := mem.MarkDeploymentSuperseded(ctx, deployment.ID); err != nil {
		t.Fatal(err)
	}
	if err := mem.DeleteProjectEnvironment(ctx, account.ID, project.ID, "stage"); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "stage"}); err != nil {
		t.Fatal(err)
	}
	write("stage", "replacement")
	if spec, err := engine.BuildAppSpecForMigration(ctx, instance.ID); err == nil || len(spec.APIEnv) != 0 || len(spec.SealedEnv) != 0 || len(spec.Sidecars) != 0 {
		t.Fatalf("old instance built replacement stage spec: %+v %v", spec, err)
	}
}

type staleSecretPolicyStore struct {
	Store       state.Store
	policyReads int
}

func (s *staleSecretPolicyStore) ListAppSecretsInScope(context.Context, string, string, string) ([]state.AppSecret, error) {
	s.policyReads++
	return nil, nil
}

func TestEngineWakeSnapshotPolicyUsesOwnedValues(t *testing.T) {
	ctx := t.Context()
	mem := state.NewMemStore()
	account, app, dep := sched.SeedApp(t, mem, api.PlanPro, 512, 5)
	if _, err := mem.CreateSnapshot(ctx, state.Snapshot{DeploymentID: dep.ID, FCVersion: "1.10.0", MemBytes: 512 << 20, StorageKey: sched.SnapshotMemKey(dep.ID)}); err != nil {
		t.Fatal(err)
	}
	if err := mem.UpsertAppSecretWithClassInScope(ctx, account.ID, app.ID, api.DefaultEnvScope, "SESSION_TOKEN", "kid", "hash", state.SecretClassEphemeral, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	store := &staleSecretPolicyStore{Store: mem}
	vmm := &sched.FakeVMM{}
	engine := sched.XNewEngine(t, statetest.NewStore(store), vmm, &sched.FakeNotifier{}, "1.10.0")
	if _, err := engine.Wake(ctx, app.ID, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if (*vmm.Restores()) != 0 || (*vmm.ColdBoots()) != 1 || store.policyReads != 0 {
		t.Fatalf("snapshot policy detached from payload: restores=%d cold=%d separate_reads=%d", (*vmm.Restores()), (*vmm.ColdBoots()), store.policyReads)
	}
}
