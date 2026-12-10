package builderd

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDockerfileRunnerBaseReachesTheBuilderAndClaimsTheRuntime(t *testing.T) {
	ref := "registry.example/runner-node22@sha256:" + strings.Repeat("d", 64)
	t.Setenv(SharedRuntimeEnv, "1")
	t.Setenv("FAAS_DEPLOY_BASE_REF_NODE22", ref)
	inline := "ARG GREGALE_RUNNER_NODE22\nFROM ${GREGALE_RUNNER_NODE22}\nCOPY server.js /app/\n"
	store := state.NewMemStore()
	acct, _ := store.CreateAccount(t.Context(), "runner-base@example.com", api.PlanFree)
	app, err := store.CreateApp(t.Context(), state.App{AccountID: acct.ID, Slug: "runner-base", RAMMB: 256, IdleTimeoutS: 60, MaxConcurrency: 1,
		Manifest: state.AppManifest{DockerfileBuild: &api.DockerfileBuildOptions{Inline: inline, Args: map[string]string{"NODE_ENV": "production"}}}})
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "src.tar.gz")
	makeTarballWithName(t, src, []string{"server.js"})
	dep, err := store.CreateDeployment(t.Context(), state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, SourcePath: src, LogPath: filepath.Join(t.TempDir(), "build.log")})
	if err != nil {
		t.Fatal(err)
	}
	build, err := store.CreateBuild(t.Context(), dep.ID, state.DeploymentKindTarball, 100, dep.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(t.TempDir(), "image.tar")
	if err := os.WriteFile(artifact, []byte("runner base image"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := &api.DockerfileBuildOptions{Inline: inline, Args: map[string]string{"NODE_ENV": "production", "GREGALE_RUNNER_NODE22": ref}}
	vm := &fakeVM{out: BuildOutcome{OCIImage: artifact, DockerfileBuildSHA256: want.SHA256()}}
	b := New(store, &fakeNotifier{}, vm, NewCache(t.TempDir()), NewDetector(), nil, Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := b.ProcessOne(t.Context(), build.ID); err != nil {
		t.Fatalf("ProcessOne: %v", err)
	}
	req := vm.lastRequest
	if !reflect.DeepEqual(req.DockerfileBuild, want) {
		t.Fatalf("builder received %+v; want %+v", req.DockerfileBuild, want)
	}
	if req.Runtime != "node22" || req.RuntimeBaseRef != ref || !req.SharedRuntime {
		t.Fatalf("builder request runtime=%q base=%q shared=%v; want node22 on %s", req.Runtime, req.RuntimeBaseRef, req.SharedRuntime, ref)
	}
	if got := app.Manifest.DockerfileBuild.Args; len(got) != 1 {
		t.Fatalf("the app's stored build args changed: %v", got)
	}
}
