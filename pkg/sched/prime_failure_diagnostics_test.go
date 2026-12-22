package sched_test

// adr: 117 — snapshot_prepare timeout failures retain a typed deployment
// error and an operator-visible phase instead of a raw deadline string.

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/whycopy"
)

func TestMarkPrimeFailedClassifiesSchedulerDeadline(t *testing.T) {
	store := state.NewMemStore()
	_, _, dep := sched.SeedApp(t, store, api.PlanScale, 1024, 10)
	if err := store.UpdateDeploymentStatus(context.Background(), dep.ID, state.DeploySnapshotting, ""); err != nil {
		t.Fatalf("mark deployment snapshotting: %v", err)
	}

	e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	e.MarkPrimeFailed(context.Background(), dep.ID, errors.Join(errors.New("sched: prime: cold boot"), context.DeadlineExceeded))

	got, err := store.DeploymentByID(context.Background(), dep.ID)
	if err != nil {
		t.Fatalf("load deployment: %v", err)
	}
	if got.Status != state.DeployFailed {
		t.Fatalf("status = %q, want %q", got.Status, state.DeployFailed)
	}
	if got.ErrorCode != api.CodeStageSnapshotPrepareTimeout {
		t.Fatalf("error code = %q, want %q", got.ErrorCode, api.CodeStageSnapshotPrepareTimeout)
	}
	if !strings.Contains(got.Error, "startup_phase=scheduler_timeout") {
		t.Fatalf("error = %q, want scheduler startup phase", got.Error)
	}
}

// Deploy-path probe 2026-11-21 (R3-2): a prime that ran out its budget named
// the plain cold-boot budget even for an app with a raised startup deadline,
// and its fix text never mentioned startup_deadline_s.
func TestMarkPrimeFailedNamesTheStartupDeadlineBudget(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "deadline@prime.test", api.PlanScale)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "slow-start", Type: state.AppTypeApp, Status: state.AppActive,
		RAMMB: 512, MaxConcurrency: 1, IdleTimeoutS: 60, Manifest: state.AppManifest{StartupDeadlineS: 120}})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:slow", Status: state.DeploySnapshotting})
	if err != nil {
		t.Fatal(err)
	}
	e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	e.MarkPrimeFailed(ctx, dep.ID, errors.Join(errors.New("sched: prime: cold boot"), context.DeadlineExceeded))
	got, err := store.DeploymentByID(ctx, dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := e.PrimeColdBootBudget(120).String(); !strings.Contains(got.Error, "exceeded the "+want+" cold-boot RPC budget") {
		t.Fatalf("error = %q, want the %s budget the prime had", got.Error, want)
	}
	if !strings.Contains(got.ErrorFix, "startup_deadline_s") {
		t.Fatalf("fix = %q, want the startup_deadline_s advice", got.ErrorFix)
	}
}

func TestMarkPrimeFailedExplainsBeforeCheckpointFailure(t *testing.T) {
	store := state.NewMemStore()
	_, _, dep := sched.SeedApp(t, store, api.PlanScale, 1024, 10)
	if err := store.UpdateDeploymentStatus(context.Background(), dep.ID, state.DeploySnapshotting, ""); err != nil {
		t.Fatal(err)
	}

	e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	cause := api.NewProblem(422, api.CodeBeforeCheckpointFailed, "Before checkpoint callback failed", "guest callback rejected capture")
	e.MarkPrimeFailed(context.Background(), dep.ID, errors.Join(errors.New("private vmmd detail"), cause))

	got, err := store.DeploymentByID(context.Background(), dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != state.DeployFailed || got.ErrorCode != api.CodeBeforeCheckpointFailed {
		t.Fatalf("deployment status/code = %s/%s", got.Status, got.ErrorCode)
	}
	if got.ErrorHint == "" || got.ErrorWhy == "" || got.ErrorFix == "" {
		t.Fatalf("missing callback guidance: hint=%q why=%q fix=%q", got.ErrorHint, got.ErrorWhy, got.ErrorFix)
	}
	if strings.Contains(got.Error, "private vmmd detail") || !strings.Contains(got.Error, "before_checkpoint") {
		t.Fatalf("deployment error = %q, want safe hook-specific message", got.Error)
	}
}

func TestMarkPrimeFailedPersistsStartupPhaseGuidance(t *testing.T) {
	for _, tc := range []struct{ phase, want string }{
		{"guest_startup", "guest did not answer"},
		{"handler_healthcheck", "answered readiness probes"},
		{"image_healthcheck", "fresh successful result"},
	} {
		t.Run(tc.phase, func(t *testing.T) {
			ctx := context.Background()
			store := state.NewMemStore()
			_, _, dep := sched.SeedApp(t, store, api.PlanScale, 1024, 10)
			if err := store.UpdateDeploymentStatus(ctx, dep.ID, state.DeploySnapshotting, ""); err != nil {
				t.Fatal(err)
			}
			e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
			problem := api.NewProblem(422, api.CodeAppStartupTimeout, "startup timeout", "startup_phase="+tc.phase+": deadline elapsed")
			e.MarkPrimeFailed(ctx, dep.ID, problem)
			got, err := store.DeploymentByID(ctx, dep.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != state.DeployFailed || got.ErrorCode != api.CodeAppStartupTimeout || !strings.Contains(got.ErrorWhy, tc.want) || got.ErrorFix == "" {
				t.Fatalf("status=%s code=%s why=%q fix=%q", got.Status, got.ErrorCode, got.ErrorWhy, got.ErrorFix)
			}
		})
	}
}

// #5709: a release whose /healthz answered 503 was refused as
// "cold_boot_timeout: instance=…". The watchdog stops the priming guest and
// fails the deployment first; vmmd's reason for that guest arrives after it
// and now replaces the generic timeout. Any other terminal reason stays.
func TestMarkPrimeFailedRefinesTheWatchdogTimeout(t *testing.T) {
	healthcheck := api.NewProblem(422, api.CodeAppStartupTimeout, "app healthcheck did not become ready in time",
		"startup_phase=handler_healthcheck: guest i-1 answered 9 readiness probes at /healthz without a 2xx response (last status 503) before 24s")
	for _, tc := range []struct {
		name      string
		code      string
		message   string
		cause     error
		wantError string
	}{
		{"watchdog timeout, then vmmd's reason", api.CodeAppStartupTimeout, "cold_boot_timeout: instance=i-1", healthcheck, "last status 503"},
		{"watchdog timeout, then an untyped error", api.CodeAppStartupTimeout, "cold_boot_timeout: instance=i-1", errors.New("vmm: readiness: context canceled"), "cold_boot_timeout: instance=i-1"},
		// Production's form of the same cancellation: vmmd's catch-all code
		// (2026-11-15 agent eval, a Spring app at the 30 s default window).
		{"watchdog timeout, then vmmd's catch-all", api.CodeAppStartupTimeout, "cold_boot_timeout: instance=i-1",
			api.NewProblem(500, "internal", "internal", "cold boot: vmm: readiness: context canceled"), "cold_boot_timeout: instance=i-1"},
		{"another failure is kept", api.CodeDeployFailed, "image scan refused", healthcheck, "image scan refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := state.NewMemStore()
			_, _, dep := sched.SeedApp(t, store, api.PlanScale, 1024, 10)
			if _, err := store.SetDeploymentFailedEx(context.Background(), dep.ID, tc.code, tc.message, "", "", "", nil); err != nil {
				t.Fatal(err)
			}
			e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
			e.MarkPrimeFailed(context.Background(), dep.ID, tc.cause)
			got, err := store.DeploymentByID(context.Background(), dep.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != state.DeployFailed || !strings.Contains(got.Error, tc.wantError) {
				t.Fatalf("status=%s error=%q, want failed with %q", got.Status, got.Error, tc.wantError)
			}
		})
	}
}

// Production 2026-12-22: most customer deploy failures were an app stopping
// on an unset variable, and the stored fix never named it.
func TestMarkPrimeFailedNamesTheMissingVariable(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		app    state.App
		scope  string
		kind   state.DeploymentKind
		grants string
		want   string
	}{
		"environment": {app: state.App{Slug: "shop"}, scope: "staging", want: "gregale env set --app shop --env staging SUPABASE_URL=<value>"},
		"PR branch":   {app: state.App{Slug: "shop"}, scope: "pr-12", kind: state.DeploymentKindPreview, want: "gregale env set --app shop --env pr-preview SUPABASE_URL=<value>"},
		"not granted": {app: state.App{Slug: "shop"}, grants: `{"DATABASE_URL":"secret:DATABASE_URL"}`, want: "add `SUPABASE_URL: secret:SUPABASE_URL` to env_secrets"},
		"alias":       {app: state.App{Slug: "shop"}, grants: `{"SUPABASE_URL":"secret:SUPA_LIVE"}`, want: "gregale env set --app shop SUPA_LIVE=<value>"},
		"production":  {app: state.App{Slug: "shop"}, want: "gregale env set --app shop SUPABASE_URL=<value>"},
		"preview":     {app: state.App{Slug: "pr-7-shop", PreviewOfSlug: "shop", PreviewPrNumber: 7}, want: "gregale env set --app shop --env pr-preview SUPABASE_URL=<value>"},
	} {
		t.Run(name, func(t *testing.T) {
			store := state.NewMemStore()
			account, err := store.CreateAccount(ctx, name+"@prime.test", api.PlanScale)
			if err != nil {
				t.Fatal(err)
			}
			tc.app.AccountID, tc.app.Type, tc.app.Status = account.ID, state.AppTypeApp, state.AppActive
			tc.app.RAMMB, tc.app.MaxConcurrency, tc.app.IdleTimeoutS = 512, 1, 60
			app, err := store.CreateApp(ctx, tc.app)
			if err != nil {
				t.Fatal(err)
			}
			dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: cmp.Or(tc.kind, state.DeploymentKindImage), Scope: tc.scope, ImageDigest: "sha256:env", Status: state.DeploySnapshotting, OverrideEnvSecrets: []byte(tc.grants)})
			if err != nil {
				t.Fatal(err)
			}
			e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
			e.MarkPrimeFailed(ctx, dep.ID, api.NewProblem(422, api.CodeAppStartupCrash, "app exited during startup",
				"workload stopped during startup (guest g exited before becoming ready): RuntimeError: SUPABASE_URL is required in production"))
			got, err := store.DeploymentByID(ctx, dep.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.ErrorCode != api.CodeAppStartupCrash || !strings.Contains(got.ErrorWhy, "SUPABASE_URL") || !strings.Contains(got.ErrorFix, tc.want) {
				t.Fatalf("code %q why %q fix %q, want %q", got.ErrorCode, got.ErrorWhy, got.ErrorFix, tc.want)
			}
		})
	}
}

// An environment can keep a secret from an app or read it from another name;
// setting the variable itself then changes nothing.
func TestMarkPrimeFailedFollowsTheEnvironmentsSecrets(t *testing.T) {
	ctx := context.Background()
	const missing = "workload stopped during startup (guest g exited before becoming ready): STRIPE_KEY must be set"
	for name, tc := range map[string]struct {
		suppress bool
		want     string
	}{
		"alias":      {want: "gregale env set --app secret-api --env staging STRIPE_STAGING=<value>"},
		"suppressed": {suppress: true, want: "gregale env ref set --app secret-api --environment staging STRIPE_KEY=secret:STRIPE_KEY"},
	} {
		t.Run(name, func(t *testing.T) {
			store, account, app, _ := sched.XSecretEnvironment(t)
			if err := store.PutAppEnvironmentSecretReference(ctx, account.ID, app.ID, "staging", "STRIPE_KEY", "secret:STRIPE_STAGING"); err != nil {
				t.Fatal(err)
			}
			if tc.suppress {
				if err := store.DeleteAppEnvironmentSecretReference(ctx, account.ID, app.ID, "staging", "STRIPE_KEY"); err != nil {
					t.Fatal(err)
				}
			}
			dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Scope: "staging", ImageDigest: "sha256:env", Status: state.DeploySnapshotting})
			if err != nil {
				t.Fatal(err)
			}
			e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
			e.MarkPrimeFailed(ctx, dep.ID, api.NewProblem(422, api.CodeAppStartupCrash, "app exited during startup", missing))
			got, err := store.DeploymentByID(ctx, dep.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got.ErrorFix, tc.want) {
				t.Fatalf("why %q fix %q, want %q", got.ErrorWhy, got.ErrorFix, tc.want)
			}
		})
	}
}

// vmmd withholds an object store's own text; the deployment says it was a
// platform problem.
func TestMarkPrimeFailedExplainsArtifactStorage(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	_, _, dep := sched.SeedApp(t, store, api.PlanScale, 1024, 10)
	if err := store.UpdateDeploymentStatus(ctx, dep.ID, state.DeploySnapshotting, ""); err != nil {
		t.Fatal(err)
	}
	e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	e.MarkPrimeFailed(ctx, dep.ID, api.NewProblem(500, "internal", "vmmd operation failed", whycopy.ArtifactStorageFailedDetail))
	got, err := store.DeploymentByID(ctx, dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ErrorCode != api.CodeDeployFailed || got.Error != whycopy.ArtifactStorageFailedDetail || !strings.Contains(got.ErrorHint, "platform problem") {
		t.Fatalf("code %q error %q hint %q", got.ErrorCode, got.Error, got.ErrorHint)
	}
}
