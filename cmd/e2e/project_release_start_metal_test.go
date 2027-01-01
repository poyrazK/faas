//go:build metal

// adr: 20261223170000 — a project's first production release on real guests:
// production answers every request while it moves to the copies, and a copy
// that does not answer changes nothing.
package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/state"
)

type releaseStartMetal struct {
	h       *e2etest.Harness
	store   *state.PgStore
	owner   *api.Client
	project state.Project
	apps    map[string]state.App
}

func TestProjectReleaseStartMetal(t *testing.T) {
	f := newReleaseStartMetal(t)
	if f == nil {
		return
	}
	for slug := range f.apps {
		f.serves(t, slug, "before", "sealed-before")
	}

	t.Run("a copy that fails changes nothing", func(t *testing.T) {
		// The running instance keeps the old configuration; the copy boots with
		// the broken one and answers its probe with 500.
		mustReleaseStart(t, f.owner.PutAppEnvInScope(t.Context(), "rs-web", "", "FIXTURE_FAIL_REQUESTS", "1"))
		stop := f.watch(t)
		_, err := f.start(t)
		stop()
		var refused *api.APIError
		if !errors.As(err, &refused) || refused.Problem.Status != http.StatusConflict {
			t.Fatalf("start with a broken copy = %v, want 409", err)
		}
		for slug, app := range f.apps {
			f.serves(t, slug, "before", "sealed-before")
			values, err := f.store.ListAppEnvInScope(t.Context(), app.AccountID, app.ID, "production")
			mustReleaseStart(t, err)
			if len(values) != 0 {
				t.Errorf("%s keeps %d copied variables after a failed start", slug, len(values))
			}
		}
		if _, err := f.owner.GetActiveProjectReleaseSet(t.Context(), f.project.Slug, "production"); err == nil {
			t.Fatal("a failed start left an active release")
		}
		mustReleaseStart(t, f.owner.DeleteAppEnvInScope(t.Context(), "rs-web", "", "FIXTURE_FAIL_REQUESTS"))
	})

	t.Run("production moves without a failed request", func(t *testing.T) {
		stop := f.watch(t)
		started := time.Now()
		out, err := f.start(t)
		if err != nil {
			t.Fatalf("start: %v", err)
		}
		took := time.Since(started)
		// Requests after the switch, and while the old deployments retire.
		time.Sleep(10 * time.Second)
		requests := stop()
		t.Logf("RELEASE_START took=%s requests=%d", took.Round(time.Millisecond), requests)
		if len(out.Release.Members) != len(f.apps) {
			t.Fatalf("release members = %+v, want %d", out.Release.Members, len(f.apps))
		}
		for _, member := range out.Release.Members {
			d, err := f.store.DeploymentByID(t.Context(), member.DeploymentID)
			mustReleaseStart(t, err)
			if d.Scope != "production" || d.Status != state.DeployLive {
				t.Errorf("member %s runs a %s deployment in %q", member.AppID, d.Status, d.Scope)
			}
			f.runs(t, d)
		}
		for slug := range f.apps {
			f.serves(t, slug, "before", "sealed-before")
		}
	})

	t.Run("later values reach the release after a wake", func(t *testing.T) {
		mustReleaseStart(t, f.owner.PutAppEnvInScope(t.Context(), "rs-web", "", "FIXTURE_MARKER", "after"))
		mustReleaseStart(t, f.owner.SetSecret(t.Context(), "rs-web", "DEPLOYMENT_MARKER", "sealed-after"))
		f.park(t, "rs-web")
		f.serves(t, "rs-web", "after", "sealed-after")
		f.serves(t, "rs-api", "before", "sealed-before")
	})
}

func newReleaseStartMetal(t *testing.T) *releaseStartMetal {
	t.Helper()
	if os.Getenv("FAAS_TEST_KERNEL") == "" {
		t.Skip("FAAS_TEST_KERNEL unset")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil {
		t.Skipf("/dev/kvm not available: %v", err)
	}
	pool := pgtest.OpenMigrated(t)
	if pool == nil {
		return nil
	}
	mustReleaseStart(t, dbMigrateUp(t, pool))
	keys := t.TempDir()
	preSeedHostKey(t, filepath.Join(keys, "host.age"), filepath.Join(keys, "host.age.pub"))
	t.Setenv("FAAS_HOST_KEY_PATH", filepath.Join(keys, "host.age"))
	t.Setenv("FAAS_HOST_AGE_RECIPIENT_PATH", filepath.Join(keys, "host.age.pub"))
	registry := e2etest.NewFakeRegistry()
	t.Cleanup(registry.Close)
	builder, _ := e2etest.HelloImage("onebox-faas/builder-base", "")
	e2etest.OverrideBuilderBase(t, registry.AddImage("onebox-faas/builder-base", builder))
	base, _ := e2etest.BaseLayerImage("onebox-faas/deploy-base", helloBody)
	_ = registry.AddImage("onebox-faas/deploy-base", base)
	e2etest.OverrideDeployBase(t, registry.Host()+"/onebox-faas/deploy-base:latest")
	image, _ := e2etest.HelloImageAboveBaseWithArgs("library/rs", helloBody, "-contract")
	ref := registry.AddImage("library/rs", image)

	f := &releaseStartMetal{h: e2etest.Start(t, pool, e2etest.DeployWake), store: state.NewPgStore(pool), apps: map[string]state.App{}}
	t.Cleanup(func() {
		if t.Failed() {
			f.h.DumpLogs(t)
		}
	})
	f.owner = api.NewClient(f.h.APIDURL, f.h.SeedAccount(t.Context(), api.PlanPro))
	who, err := f.owner.Whoami(t.Context())
	mustReleaseStart(t, err)
	_, err = f.store.UpsertRuntimeConfig(t.Context(), state.RuntimeConfigUpdate{Key: "project_release_start_enabled", Scope: state.RuntimeConfigScopeGlobal,
		DesiredValue: json.RawMessage(`true`), ApplyMode: state.RuntimeConfigApplyHot, ActorID: who.ID, Reason: "release start metal"})
	mustReleaseStart(t, err)
	mustReleaseStart(t, f.h.SetAPIDEnv("FAAS_ROUTE_PROBE_URL", f.h.GatewayURL))
	mustReleaseStart(t, f.h.RestartAPID())
	f.project, err = f.store.CreateProject(t.Context(), state.Project{AccountID: who.ID, Slug: "release-start"})
	mustReleaseStart(t, err)
	_, err = f.store.UpdateProjectEnvironmentProtection(t.Context(), who.ID, f.project.ID, "production", false)
	mustReleaseStart(t, err)
	for _, name := range []string{"web", "api"} {
		app := state.App{AccountID: who.ID, ProjectID: f.project.ID, Slug: "rs-" + name, WorkloadName: name, Type: state.AppTypeApp,
			Status: state.AppActive, RAMMB: 256, MaxConcurrency: 2, PublicAuthMode: api.AppPublicAuthModeOpen}
		app.Manifest.RevisionPinTTLSeconds = 3600
		app, err = f.store.CreateApp(t.Context(), app)
		mustReleaseStart(t, err)
		f.apps[app.Slug] = app
		// Parked guests keep the harness teardown and leakcheck clean.
		t.Cleanup(func() { f.park(t, app.Slug) })
		mustReleaseStart(t, f.owner.PutAppEnvInScope(t.Context(), app.Slug, "", "FIXTURE_MARKER", "before"))
		mustReleaseStart(t, f.owner.SetSecret(t.Context(), app.Slug, "DEPLOYMENT_MARKER", "sealed-before"))
		raw, status := doReq(t, f.h, f.owner.Token(), http.MethodPost, "/v1/apps/"+app.Slug+"/deployments", api.CreateDeploymentRequest{Image: ref})
		if status != http.StatusAccepted {
			t.Fatalf("deploy %s = %d %s", app.Slug, status, raw)
		}
		var d api.DeploymentResponse
		mustReleaseStart(t, json.Unmarshal(raw, &d))
		// The first deployment can stage base images on a shared node.
		_, err = e2etest.WaitForDeploymentLive(t.Context(), t, pool, d.ID, 10*time.Minute)
		mustReleaseStart(t, err)
	}
	return f
}

func (f *releaseStartMetal) start(t *testing.T) (api.StartProjectReleaseResponse, error) {
	t.Helper()
	plan, err := f.owner.PlanProjectReleaseStart(t.Context(), f.project.Slug, false)
	mustReleaseStart(t, err)
	if !plan.Ready || len(plan.Apps) != len(f.apps) {
		t.Fatalf("plan = %+v", plan)
	}
	return f.owner.StartProjectRelease(t.Context(), f.project.Slug, api.StartProjectReleaseRequest{PlanHash: plan.PlanHash})
}

// get asks the gateway for one page of an app.
func (f *releaseStartMetal) get(ctx context.Context, slug, path string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.h.GatewayURL+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Host = slug + ".apps.test.example"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

// serves waits until the app answers with the given variable and secret.
func (f *releaseStartMetal) serves(t *testing.T, slug, variable, secret string) {
	t.Helper()
	last := ""
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		status, body, err := f.get(t.Context(), slug, "/contract")
		var got struct {
			Marker string `json:"marker"`
			Secret string `json:"deployment_marker"`
		}
		if err == nil && status == http.StatusOK && json.Unmarshal(body, &got) == nil && got.Marker == variable && got.Secret == secret {
			return
		}
		last = fmt.Sprintf("%d %s (%v)", status, truncateForLog(string(body)), err)
	}
	t.Fatalf("%s does not serve variable %q and secret %q: %s", slug, variable, secret, last)
}

// watch sends every app a steady flow of requests. The returned function ends
// it, fails the test for each app with a failed request, and counts them all.
func (f *releaseStartMetal) watch(t *testing.T) func() int {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	var mu sync.Mutex
	total, failed := 0, map[string][]string{}
	for slug := range f.apps {
		wg.Go(func() {
			for ctx.Err() == nil {
				at := time.Now()
				status, body, err := f.get(context.WithoutCancel(ctx), slug, "/")
				mu.Lock()
				total++
				if err != nil || status != http.StatusOK {
					failed[slug] = append(failed[slug], fmt.Sprintf("%s: %d %s (%v)", at.Format("15:04:05.000"), status, truncateForLog(string(body)), err))
				}
				mu.Unlock()
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
	return func() int {
		t.Helper()
		cancel()
		wg.Wait()
		for slug, list := range failed {
			t.Errorf("%d of the requests to %s failed, first %s", len(list), slug, list[0])
		}
		if total < 20 {
			t.Errorf("only %d requests were sent", total)
		}
		return total
	}
}

// runs checks that a booted guest of the deployment serves.
func (f *releaseStartMetal) runs(t *testing.T, d state.Deployment) {
	t.Helper()
	instances, err := f.store.ListInstancesForApp(t.Context(), d.AppID)
	mustReleaseStart(t, err)
	for _, i := range instances {
		if i.DeploymentID == d.ID && i.State == string(state.StateRunning) {
			return
		}
	}
	t.Errorf("no running guest of release deployment %s: %+v", d.ID, instances)
}

func (f *releaseStartMetal) park(t *testing.T, slug string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Minute)
	defer cancel()
	for {
		raw, status := doReq(t, f.h, f.owner.Token(), http.MethodPost, "/v1/apps/"+slug+"/park", nil)
		if status/100 == 2 {
			break
		}
		// A snapshot being captured outlasts one park request.
		if status != http.StatusServiceUnavailable || ctx.Err() != nil {
			t.Errorf("park %s = %d %s", slug, status, raw)
			return
		}
		time.Sleep(time.Second)
	}
	for ctx.Err() == nil {
		instances, err := f.store.ListInstancesForApp(ctx, f.apps[slug].ID)
		live := err != nil
		for _, i := range instances {
			switch state.State(i.State) {
			case state.StateParked, state.StateStopped, state.StateFailed:
			default:
				live = true
			}
		}
		if !live {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Errorf("%s still has guests a minute after park", slug)
}

func mustReleaseStart(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
