// apidsource_test.go — unit tests for the shared deploy+build flow.
//
// These tests pin the helper's behaviour against the MemStore. The
// full Postgres path is exercised by the e2e suite
// (cmd/e2e/apply_project_builds_e2e_test.go). MemStore is sufficient
// here because the helper's contract is about (a) the call
// ordering against Store, (b) the notification payloads, and (c)
// the success / error mapping — all of which are state-engine
// neutral.
//
// The Notifier is a hand-rolled stub that records Notify calls so
// the tests can assert on the payload shape and ordering. A real
// pg_notify is unnecessary at this layer; pkg/db's notify_test.go
// covers the channel/payload round-trip.
package apidsource

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/state"
)

func writeHandlerOnlyTarball(t *testing.T) (string, int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	body := []byte("def handler(event, context):\n    return {'ok': True}\n")
	if err := tw.WriteHeader(&tar.Header{Name: "handler.py", Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, info.Size()
}

// recordingNotifier records every Notify call so tests can assert
// on payload + channel. The slice is mutex-guarded because the
// production helper is single-goroutine, but tests for partial-
// failure paths (Phase 5 PR-A) will fan-out.
type recordingNotifier struct {
	mu    sync.Mutex
	calls []notifyCall
}

type notifyCall struct {
	channel string
	payload string
}

func (r *recordingNotifier) Notify(_ context.Context, channel, payload string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, notifyCall{channel: channel, payload: payload})
	return nil
}

func (r *recordingNotifier) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *recordingNotifier) lastPayload() (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) == 0 {
		return "", errors.New("no notify calls recorded")
	}
	return r.calls[len(r.calls)-1].payload, nil
}

// errNotifier always returns an error so the helper's best-effort
// path is exercised without leaking a real pg_notify failure.
type errNotifier struct{ err error }

func (e errNotifier) Notify(_ context.Context, _, _ string) error { return e.err }

type recordingHostingObserver struct {
	flow, phase, outcome string
	dur                  time.Duration
}

func (r *recordingHostingObserver) ObserveAPIHostingPhase(flow, phase, outcome string, dur time.Duration) {
	r.flow, r.phase, r.outcome, r.dur = flow, phase, outcome, dur
}

// quietLogger returns a slog.Logger that swallows everything; the
// helper's logs are not asserted in unit tests.
func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// mustSeedApp creates an account + active app so MemStore.CreateDeployment
// has something to attach to. Returns (app, cleanup).
func mustSeedApp(t *testing.T, st *state.MemStore) state.App {
	t.Helper()
	acct, err := st.CreateAccount(context.Background(), "u@example.com", api.PlanHobby)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	app, err := st.CreateApp(context.Background(), state.App{
		AccountID:     acct.ID,
		Slug:          "test-app",
		RootDir:       ".",
		WorkloadClass: state.WorkloadClassHTTP,
		Type:          state.AppTypeApp,
		Status:        state.AppActive,
	})
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	return app
}

// stageSource writes a dummy tarball-sized file under dir and returns
// the (path, bytes) pair so the helper can record it as the source.
func stageSource(t *testing.T, dir string) (string, int64) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	p := filepath.Join(dir, "source.tar.gz")
	if err := os.WriteFile(p, []byte("fake-tarball-bytes"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	return p, fi.Size()
}

func TestEnqueueRequiresSourceConfigurationBeforeBuild(t *testing.T) {
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())
	store := state.NewMemStore()
	app := mustSeedApp(t, store)
	source, size := writeHandlerOnlyTarball(t)
	notifier := &recordingNotifier{}
	failure := api.ErrValidation("customer table missing")
	result, err := Enqueue(t.Context(), store, notifier, EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: source, SourceBytes: size,
		LogSpool: t.TempDir(), Log: quietLogger(),
		PrepareBuild: func(ctx context.Context, prepared state.Deployment) error {
			dep, err := store.LatestDeployment(ctx, app.ID)
			if err != nil || dep.Status != state.DeployPending || dep.BuildID != "" || dep.ID != prepared.ID {
				t.Fatalf("configuration must run before queueing: %+v %v", dep, err)
			}
			return failure
		},
	})
	dep, depErr := store.LatestDeployment(t.Context(), app.ID)
	if !errors.Is(err, failure) || result.BuildID != "" || notifier.callCount() != 0 ||
		depErr != nil || dep.Status != state.DeployFailed || dep.BuildID != "" {
		t.Fatalf("failed configuration published work: result=%+v err=%v deployment=%+v read=%v", result, err, dep, depErr)
	}
}

func TestEnqueue_HappyPath_FirstDeploy(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	notif := &recordingNotifier{}
	spoolDir := t.TempDir()

	// Stage a fake source tarball.
	srcDir := t.TempDir()
	srcPath, srcBytes := stageSource(t, srcDir)

	res, err := Enqueue(context.Background(), st, notif, EnqueueParams{
		AppID:               app.ID,
		Kind:                state.DeploymentKindTarball,
		SourcePath:          srcPath,
		SourceBytes:         srcBytes,
		Source:              "tarball",
		LogSpool:            spoolDir,
		Log:                 quietLogger(),
		ReleaseCommand:      []string{"bundle exec rails db:migrate"},
		ReleaseCommandShell: true,
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if res.DeploymentID == "" || res.BuildID == "" {
		t.Fatalf("expected non-empty ids, got %+v", res)
	}
	dep, err := st.DeploymentByID(context.Background(), res.DeploymentID)
	if err != nil {
		t.Fatalf("DeploymentByID: %v", err)
	}
	if dep.SourceSHA256 == "" {
		t.Fatal("source digest was not persisted")
	}
	if dep.BuildID != res.BuildID {
		t.Fatalf("deployment build id = %q, want %q", dep.BuildID, res.BuildID)
	}
	if got, err := hashSourceFile(srcPath); err != nil || dep.SourceSHA256 != got {
		t.Fatalf("source digest = %q err %v, want %q", dep.SourceSHA256, err, got)
	}
	if len(dep.ReleaseCommand) != 1 || dep.ReleaseCommand[0] != "bundle exec rails db:migrate" || !dep.ReleaseCommandShell {
		t.Fatalf("release command = %v shell=%v", dep.ReleaseCommand, dep.ReleaseCommandShell)
	}

	// First deploy: only the build_queued notify fires, no
	// supersede (no prev).
	if got := notif.callCount(); got != 1 {
		t.Fatalf("notify calls: got %d want 1 (no prev → no supersede)", got)
	}
	payload, _ := notif.lastPayload()
	if !strings.Contains(payload, `"build":"`+res.BuildID+`"`) {
		t.Fatalf("payload missing build id: %s", payload)
	}
	if !strings.Contains(payload, `"source":"tarball"`) {
		t.Fatalf("payload missing source=tarball: %s", payload)
	}
	// Build.log file landed under <LogSpool>/<deployment_id>/.
	logPath := filepath.Join(spoolDir, res.DeploymentID, "build.log")
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("build.log not staged: %v", err)
	}
}

func TestEnqueue_UsesExplicitFunctionRuntimeForMarkerlessSource(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	srcPath, srcBytes := writeHandlerOnlyTarball(t)

	result, err := Enqueue(context.Background(), st, &recordingNotifier{}, EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindTarball,
		SourcePath: srcPath, SourceBytes: srcBytes, FunctionRuntime: "python313",
		LogSpool: t.TempDir(), Log: quietLogger(),
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	dep, err := st.DeploymentByID(context.Background(), result.DeploymentID)
	if err != nil {
		t.Fatalf("DeploymentByID: %v", err)
	}
	var profile frameworkprofile.Profile
	if err := json.Unmarshal(dep.InferredProfile, &profile); err != nil {
		t.Fatalf("decode inferred profile: %v", err)
	}
	if profile.Framework != "python" || profile.Inferred || profile.StartCommand != "" {
		t.Fatalf("inferred profile = %+v, want explicit python framework-only profile", profile)
	}
}

func TestEnqueue_ExplicitDockerfileOverridesLanguageProfile(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	path := filepath.Join(t.TempDir(), "source.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for name, body := range map[string]string{
		"Dockerfile":   "FROM node:22\nCOPY . /app\n",
		"package.json": `{"scripts":{"start":"node index.js"}}`,
		"index.js":     "console.log('ok')\n",
	} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	result, err := Enqueue(context.Background(), st, &recordingNotifier{}, EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindDockerfile,
		SourcePath: path, SourceBytes: info.Size(),
		LogSpool: t.TempDir(), Log: quietLogger(),
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	dep, err := st.DeploymentByID(context.Background(), result.DeploymentID)
	if err != nil {
		t.Fatalf("DeploymentByID: %v", err)
	}
	var profile frameworkprofile.Profile
	if err := json.Unmarshal(dep.InferredProfile, &profile); err != nil {
		t.Fatalf("decode inferred profile: %v", err)
	}
	if profile.Framework != "docker" || profile.Inferred || profile.StartCommand != "" {
		t.Fatalf("profile = %+v, want explicit docker pipeline", profile)
	}
}

// A gregale.yaml build: section reaches Enqueue as a Dockerfile path; it
// selects the Docker pipeline whatever the deployment's provenance kind
// (ADR-20261026152731).
func TestEnqueue_DockerfilePathSelectsDockerForGitHubDeploys(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	srcPath, srcBytes := stageSource(t, t.TempDir())
	result, err := Enqueue(context.Background(), st, &recordingNotifier{}, EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindGitHub, DockerfilePath: "docker/Dockerfile.prod",
		SourcePath: srcPath, SourceBytes: srcBytes, LogSpool: t.TempDir(), Log: quietLogger(),
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	dep, err := st.DeploymentByID(context.Background(), result.DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	var profile frameworkprofile.Profile
	if err := json.Unmarshal(dep.InferredProfile, &profile); err != nil {
		t.Fatalf("decode inferred profile: %v", err)
	}
	if profile.Framework != "docker" || profile.DockerfilePath != "docker/Dockerfile.prod" {
		t.Fatalf("profile = %+v, want docker with the selected Dockerfile", profile)
	}
}

// ADR-20261207190000: a Compose inline Dockerfile builds with Docker even
// though the source names no Dockerfile.
func TestEnqueue_InlineDockerfileSelectsDocker(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	srcPath, srcBytes := stageSource(t, t.TempDir())
	inline := &api.DockerfileBuildOptions{Inline: "FROM alpine\n"}
	result, err := Enqueue(context.Background(), st, &recordingNotifier{}, EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindGitHub, DockerfileBuild: inline,
		SourcePath: srcPath, SourceBytes: srcBytes, LogSpool: t.TempDir(), Log: quietLogger(),
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	dep, err := st.DeploymentByID(context.Background(), result.DeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	var profile frameworkprofile.Profile
	if err := json.Unmarshal(dep.InferredProfile, &profile); err != nil {
		t.Fatalf("decode inferred profile: %v", err)
	}
	if profile.Framework != "docker" || profile.DockerfileBuild.InlineDockerfile() != inline.Inline {
		t.Fatalf("profile = %+v, want docker carrying the inline Dockerfile", profile)
	}
}

func TestEnqueue_ReportsPrivacySafeSourceDetectionTiming(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	srcPath, srcBytes := stageSource(t, t.TempDir())
	observer := &recordingHostingObserver{}

	_, err := Enqueue(context.Background(), st, &recordingNotifier{}, EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: srcPath,
		SourceBytes: srcBytes, LogSpool: t.TempDir(), Log: quietLogger(),
		HostingObserver: observer, HostingFlow: "first_deploy",
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if observer.flow != "first_deploy" || observer.phase != "source_detected" || observer.outcome != "failed" {
		t.Fatalf("observer = %+v, want first_deploy/source_detected/failed for the intentionally non-tar source", observer)
	}
	if observer.dur < 0 {
		t.Fatalf("observer duration = %s, want non-negative", observer.dur)
	}
}

func TestEnqueue_GithubDeliveryRetryReturnsExistingWork(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	notif := &recordingNotifier{}
	srcPath, srcBytes := stageSource(t, t.TempDir())
	params := EnqueueParams{
		AppID:       app.ID,
		DeliveryID:  "f7fd51ee-e5e7-4a2e-a30c-c111fa02dc6f",
		Kind:        state.DeploymentKindGitHub,
		SourcePath:  srcPath,
		SourceBytes: srcBytes,
		LogSpool:    t.TempDir(),
		Log:         quietLogger(),
	}

	first, err := Enqueue(context.Background(), st, notif, params)
	if err != nil {
		t.Fatalf("first Enqueue: %v", err)
	}
	second, err := Enqueue(context.Background(), st, notif, params)
	if err != nil {
		t.Fatalf("retry Enqueue: %v", err)
	}
	if second != first {
		t.Fatalf("retry created different work: first=%+v second=%+v", first, second)
	}
	build, err := st.BuildByID(context.Background(), first.BuildID)
	if err != nil || build.DeploymentID != first.DeploymentID {
		t.Fatalf("durable build mismatch: build=%+v err=%v", build, err)
	}
}

func TestEnqueue_SecondDeploy_KeepsLivePredecessor(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	notif := &recordingNotifier{}
	spoolDir := t.TempDir()
	srcDir := t.TempDir()
	srcPath, srcBytes := stageSource(t, srcDir)

	// First deploy — produces a prev for the second.
	first, err := Enqueue(context.Background(), st, notif, EnqueueParams{
		AppID:       app.ID,
		Kind:        state.DeploymentKindTarball,
		SourcePath:  srcPath,
		SourceBytes: srcBytes,
		Source:      "tarball",
		LogSpool:    spoolDir,
		Log:         quietLogger(),
	})
	if err != nil {
		t.Fatalf("first Enqueue: %v", err)
	}
	if err := st.MarkDeploymentLive(context.Background(), first.DeploymentID); err != nil {
		t.Fatalf("MarkDeploymentLive: %v", err)
	}

	// Second deploy against the same app.
	notif.mu.Lock()
	notif.calls = nil
	notif.mu.Unlock()
	second, err := Enqueue(context.Background(), st, notif, EnqueueParams{
		AppID:       app.ID,
		Kind:        state.DeploymentKindTarball,
		SourcePath:  srcPath,
		SourceBytes: srcBytes,
		Source:      "tarball",
		LogSpool:    spoolDir,
		Log:         quietLogger(),
	})
	if err != nil {
		t.Fatalf("second Enqueue: %v", err)
	}

	// The replacement is only building. The live predecessor remains serving,
	// so enqueue must not synthesize a superseded event that makes schedd park
	// it before the candidate is ready.
	if got := notif.callCount(); got != 1 {
		t.Fatalf("notify calls: got %d want 1 (build_queued only)", got)
	}
	old, err := st.DeploymentByID(context.Background(), first.DeploymentID)
	if err != nil {
		t.Fatalf("load predecessor: %v", err)
	}
	if old.Status != state.DeployLive {
		t.Fatalf("predecessor status = %q, want live", old.Status)
	}
	if second.DeploymentID == first.DeploymentID {
		t.Fatalf("expected new deployment id, got duplicate %q", second.DeploymentID)
	}
}

func TestEnqueue_NotifiesActuallySupersededPendingPredecessor(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	pending, err := st.CreateDeployment(context.Background(), state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending,
	})
	if err != nil {
		t.Fatalf("seed pending deployment: %v", err)
	}
	notif := &recordingNotifier{}
	srcPath, srcBytes := stageSource(t, t.TempDir())

	if _, err := Enqueue(context.Background(), st, notif, EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindTarball,
		SourcePath: srcPath, SourceBytes: srcBytes,
		LogSpool: t.TempDir(), Log: quietLogger(),
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if got := notif.callCount(); got != 2 {
		t.Fatalf("notify calls: got %d want 2 (build_queued + real supersede)", got)
	}
	notif.mu.Lock()
	sup := notif.calls[1]
	notif.mu.Unlock()
	if sup.channel != db.NotifyDeploymentChanged ||
		!strings.Contains(sup.payload, `"status":"superseded"`) ||
		!strings.Contains(sup.payload, `"deployment_id":"`+pending.ID+`"`) {
		t.Fatalf("supersede notification = channel:%q payload:%s", sup.channel, sup.payload)
	}
}

func TestEnqueue_ServiceRolloutKeepsPreviousGenerationLive(t *testing.T) {
	st := state.NewMemStore()
	acct, err := st.CreateAccount(context.Background(), "service@example.com", api.PlanHobby)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	app, err := st.CreateApp(context.Background(), state.App{
		AccountID:     acct.ID,
		Slug:          "service-app",
		RootDir:       ".",
		WorkloadClass: state.WorkloadClassHTTP,
		Type:          state.AppTypeApp,
		Status:        state.AppActive,
		Manifest:      state.AppManifest{ExecutionMode: api.ExecutionModeService},
	})
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	notif := &recordingNotifier{}
	srcPath, srcBytes := stageSource(t, t.TempDir())

	first, err := Enqueue(context.Background(), st, notif, EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: srcPath,
		SourceBytes: srcBytes, LogSpool: t.TempDir(), Log: quietLogger(),
	})
	if err != nil {
		t.Fatalf("first Enqueue: %v", err)
	}
	if err := st.MarkDeploymentLive(context.Background(), first.DeploymentID); err != nil {
		t.Fatalf("MarkDeploymentLive: %v", err)
	}

	notif.mu.Lock()
	notif.calls = nil
	notif.mu.Unlock()
	second, err := Enqueue(context.Background(), st, notif, EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: srcPath,
		SourceBytes: srcBytes, LogSpool: t.TempDir(), Log: quietLogger(),
		ServiceRollout: true,
	})
	if err != nil {
		t.Fatalf("service rollout Enqueue: %v", err)
	}
	old, err := st.DeploymentByID(context.Background(), first.DeploymentID)
	if err != nil {
		t.Fatalf("load previous deployment: %v", err)
	}
	newDep, err := st.DeploymentByID(context.Background(), second.DeploymentID)
	if err != nil {
		t.Fatalf("load rollout deployment: %v", err)
	}
	if old.Status != state.DeployLive || old.TrafficPercent != 100 {
		t.Fatalf("previous deployment = status:%q traffic:%d; want live/100", old.Status, old.TrafficPercent)
	}
	if !state.IsServiceRollout(newDep) || newDep.TrafficPercent != 0 || newDep.Status != state.DeployBuilding {
		t.Fatalf("service rollout = status:%q traffic:%d state:%q; want building/0/rolling_out", newDep.Status, newDep.TrafficPercent, newDep.RolloutState)
	}
	if got := notif.callCount(); got != 1 {
		t.Fatalf("notify calls = %d, want 1 (build_queued only)", got)
	}
}

func TestEnqueue_NotifyFailureIsBestEffort(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	spoolDir := t.TempDir()
	srcDir := t.TempDir()
	srcPath, srcBytes := stageSource(t, srcDir)

	res, err := Enqueue(context.Background(), st, errNotifier{err: errors.New("pg_notify unavailable")}, EnqueueParams{
		AppID:       app.ID,
		Kind:        state.DeploymentKindTarball,
		SourcePath:  srcPath,
		SourceBytes: srcBytes,
		Source:      "tarball",
		LogSpool:    spoolDir,
		Log:         quietLogger(),
	})
	if err != nil {
		t.Fatalf("Enqueue must not bubble up notify failure: %v", err)
	}
	if res.DeploymentID == "" {
		t.Fatalf("deployment row must still be created on notify failure")
	}
}

func TestEnqueue_BuildIDIsDurable(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	notif := &recordingNotifier{}
	spoolDir := t.TempDir()
	srcDir := t.TempDir()
	srcPath, srcBytes := stageSource(t, srcDir)

	res, err := Enqueue(context.Background(), st, notif, EnqueueParams{
		AppID:       app.ID,
		Kind:        state.DeploymentKindTarball,
		SourcePath:  srcPath,
		SourceBytes: srcBytes,
		Source:      "tarball",
		LogSpool:    spoolDir,
		Log:         quietLogger(),
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	// MemStore build rows are not directly readable, but the
	// build.log file the helper stages IS the durable handle
	// builderd uses — and its on-disk path mirrors what the
	// build row's log_path column holds. Verifying that file
	// exists + the returned BuildID is non-empty is enough to
	// pin "the build row was created and its log_path was
	// stamped".
	if res.BuildID == "" {
		t.Fatalf("BuildID empty — MemStore.CreateBuild must have failed")
	}
	logPath := filepath.Join(spoolDir, res.DeploymentID, "build.log")
	fi, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("build.log not staged at %s: %v", logPath, err)
	}
	if fi.Size() != 0 {
		t.Fatalf("build.log seeded non-empty (size=%d) — builderd appends", fi.Size())
	}
}

func TestEnqueue_RequiredFields(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	spoolDir := t.TempDir()
	srcDir := t.TempDir()
	srcPath, srcBytes := stageSource(t, srcDir)

	cases := []struct {
		name    string
		mutate  func(p *EnqueueParams)
		wantErr string
	}{
		{
			name:    "missing log",
			mutate:  func(p *EnqueueParams) { p.Log = nil },
			wantErr: "log is required",
		},
		{
			name:    "missing log spool",
			mutate:  func(p *EnqueueParams) { p.LogSpool = "" },
			wantErr: "LogSpool is required",
		},
		{
			name:    "missing app id",
			mutate:  func(p *EnqueueParams) { p.AppID = "" },
			wantErr: "AppID is required",
		},
		{
			name:    "missing kind",
			mutate:  func(p *EnqueueParams) { p.Kind = "" },
			wantErr: "Kind is required",
		},
		{
			name:    "missing source path",
			mutate:  func(p *EnqueueParams) { p.SourcePath = "" },
			wantErr: "SourcePath is required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := EnqueueParams{
				AppID:       app.ID,
				Kind:        state.DeploymentKindTarball,
				SourcePath:  srcPath,
				SourceBytes: srcBytes,
				Source:      "tarball",
				LogSpool:    spoolDir,
				Log:         quietLogger(),
			}
			tc.mutate(&p)
			_, err := Enqueue(context.Background(), st, &recordingNotifier{}, p)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error: got %q want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestEnqueue_PayloadShape(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	notif := &recordingNotifier{}
	spoolDir := t.TempDir()
	srcDir := t.TempDir()
	srcPath, srcBytes := stageSource(t, srcDir)

	res, err := Enqueue(context.Background(), st, notif, EnqueueParams{
		AppID:       app.ID,
		Kind:        state.DeploymentKindGitHub,
		SourcePath:  srcPath,
		SourceBytes: srcBytes,
		SourceURL:   "https://github.com/o/r/archive/sha.tar.gz",
		CommitSHA:   "deadbeef",
		Source:      "github",
		LogSpool:    spoolDir,
		Log:         quietLogger(),
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	notif.mu.Lock()
	payload := notif.calls[0].payload
	notif.mu.Unlock()
	var parsed map[string]any
	if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
		t.Fatalf("payload not JSON: %v (%s)", err, payload)
	}
	for _, key := range []string{"build", "deployment", "app", "kind", "source"} {
		if _, ok := parsed[key]; !ok {
			t.Fatalf("payload missing %q: %v", key, parsed)
		}
	}
	if parsed["source"] != "github" {
		t.Fatalf("source: got %v want github", parsed["source"])
	}
	if parsed["build"] != res.BuildID {
		t.Fatalf("build in payload: got %v want %s", parsed["build"], res.BuildID)
	}
}

func TestEnqueue_BuildLogSpoolExists(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	notif := &recordingNotifier{}
	spoolDir := t.TempDir()
	srcDir := t.TempDir()
	srcPath, srcBytes := stageSource(t, srcDir)

	res, err := Enqueue(context.Background(), st, notif, EnqueueParams{
		AppID:       app.ID,
		Kind:        state.DeploymentKindTarball,
		SourcePath:  srcPath,
		SourceBytes: srcBytes,
		Source:      "tarball",
		LogSpool:    spoolDir,
		Log:         quietLogger(),
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	// Log spool path matches the apid-side convention.
	expected := filepath.Join(spoolDir, res.DeploymentID, "build.log")
	if _, err := os.Stat(expected); err != nil {
		t.Fatalf("build.log not at %s: %v", expected, err)
	}
}

func TestEnqueue_CommitsDeploymentActivityWithBuildQueue(t *testing.T) {
	st := state.NewMemStore()
	app := mustSeedApp(t, st)
	appID := uuid.MustParse(app.ID)
	orgID := uuid.New()
	srcPath, srcBytes := stageSource(t, t.TempDir())
	activity := &state.OrgActivity{
		OrgID: orgID, Kind: "deploy.requested", ActorType: state.OrgActivityActorUser,
		ActorLabel: "person@example.com", ResourceType: "app", ResourceID: app.ID,
		ResourceLabel: app.Slug, AppID: &appID, SourceType: "deployment.requested",
		Data: []byte(`{"source":"tarball","phase":"requested"}`),
	}

	result, err := Enqueue(context.Background(), st, &recordingNotifier{}, EnqueueParams{
		AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: srcPath,
		SourceBytes: srcBytes, LogSpool: t.TempDir(), Log: quietLogger(), Activity: activity,
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	deploymentID, err := uuid.Parse(result.DeploymentID)
	if err != nil {
		t.Fatalf("parse deployment ID: %v", err)
	}
	rows, err := st.ListOrgActivity(context.Background(), state.OrgActivityFilter{OrgID: orgID, Limit: 10})
	if err != nil || len(rows) != 1 || rows[0].Kind != "deploy.requested" || rows[0].SourceType != "deployment.requested" || rows[0].SourceID != result.DeploymentID ||
		rows[0].DeploymentID == nil || *rows[0].DeploymentID != deploymentID {
		t.Fatalf("deployment activity = (%#v, %v), want one event for %s", rows, err, result.DeploymentID)
	}
}

// Compose build arguments and target are captured beside the Dockerfile path,
// so a queued build keeps its plan's options (ADR-20261019142544).
func TestEnqueue_CapturesDockerfileBuildOptions(t *testing.T) {
	options := &api.DockerfileBuildOptions{Target: "runtime", Args: map[string]string{"NODE_ENV": "production"}}
	for _, tc := range []struct {
		name    string
		options *api.DockerfileBuildOptions
		want    *api.DockerfileBuildOptions
	}{
		{"declared options", options, options},
		{"empty options", &api.DockerfileBuildOptions{}, nil},
		{"no options", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := state.NewMemStore()
			app := mustSeedApp(t, st)
			srcPath, srcBytes := stageSource(t, t.TempDir())
			result, err := Enqueue(context.Background(), st, &recordingNotifier{}, EnqueueParams{
				AppID: app.ID, Kind: state.DeploymentKindDockerfile, SourcePath: srcPath, SourceBytes: srcBytes,
				DockerfilePath: "Dockerfile.prod", DockerfileBuild: tc.options, LogSpool: t.TempDir(), Log: quietLogger(),
			})
			if err != nil {
				t.Fatalf("Enqueue: %v", err)
			}
			dep, err := st.DeploymentByID(context.Background(), result.DeploymentID)
			if err != nil {
				t.Fatal(err)
			}
			var profile frameworkprofile.Profile
			if err := json.Unmarshal(dep.InferredProfile, &profile); err != nil {
				t.Fatalf("decode inferred profile: %v", err)
			}
			if profile.DockerfilePath != "Dockerfile.prod" || !reflect.DeepEqual(profile.DockerfileBuild, tc.want) {
				t.Fatalf("profile = %+v, want Dockerfile.prod with %+v", profile, tc.want)
			}
			if tc.want == nil && strings.Contains(string(dep.InferredProfile), "dockerfile_build") {
				t.Fatalf("profile without options encodes the key: %s", dep.InferredProfile)
			}
		})
	}
}

// A built service's Compose user, working_dir and stop contract are frozen in
// the profile for imaged (ADR-20261022160000).
func TestEnqueue_CapturesBuildProcess(t *testing.T) {
	grace := 20
	process := &api.ComposeProcess{User: "node", WorkingDir: "/srv/app", StopSignal: "SIGINT", StopGracePeriodS: &grace}
	for _, tc := range []struct {
		name    string
		process *api.ComposeProcess
		want    *api.ComposeProcess
	}{
		{"declared", process, process},
		{"none", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := state.NewMemStore()
			app := mustSeedApp(t, st)
			srcPath, srcBytes := stageSource(t, t.TempDir())
			result, err := Enqueue(context.Background(), st, &recordingNotifier{}, EnqueueParams{
				AppID: app.ID, Kind: state.DeploymentKindDockerfile, SourcePath: srcPath, SourceBytes: srcBytes,
				DockerfilePath: "Dockerfile", ImageProcess: tc.process, LogSpool: t.TempDir(), Log: quietLogger(),
			})
			if err != nil {
				t.Fatalf("Enqueue: %v", err)
			}
			dep, err := st.DeploymentByID(context.Background(), result.DeploymentID)
			if err != nil {
				t.Fatal(err)
			}
			var profile frameworkprofile.Profile
			if err := json.Unmarshal(dep.InferredProfile, &profile); err != nil || !reflect.DeepEqual(profile.BuildProcess, tc.want) {
				t.Fatalf("profile %s (%v); want build process %+v", dep.InferredProfile, err, tc.want)
			}
		})
	}
}
