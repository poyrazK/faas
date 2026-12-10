package builderd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/state"
)

// gregale auth create deploys the template as a Dockerfile-kind deployment
// next to a package.json; the build must still claim the node24 runner base.
func TestAuthTemplateDockerfileDeploymentClaimsTheRunnerBase(t *testing.T) {
	dockerfile, err := os.ReadFile("../../cmd/gregale/templates/auth/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	ref := "registry.example/runner-node24@sha256:" + strings.Repeat("e", 64)
	t.Setenv(SharedRuntimeEnv, "1")
	t.Setenv("FAAS_DEPLOY_BASE_REF_NODE24", ref)
	dockerProfile, _ := json.Marshal(frameworkprofile.Profile{Version: frameworkprofile.Version, Framework: "docker"})
	for name, profile := range map[string][]byte{"apid docker profile": dockerProfile, "no profile": nil} {
		t.Run(name, func(t *testing.T) {
			store := state.NewMemStore()
			acct, _ := store.CreateAccount(t.Context(), "auth-runner@example.com", api.PlanFree)
			app, err := store.CreateApp(t.Context(), state.App{AccountID: acct.ID, Slug: "auth", RAMMB: 256, IdleTimeoutS: 60, MaxConcurrency: 1})
			if err != nil {
				t.Fatal(err)
			}
			src := filepath.Join(t.TempDir(), "src.tar.gz")
			writeTarGzFiles(t, src, map[string]string{"Dockerfile": string(dockerfile), "package.json": `{"name":"auth","type":"module"}`, "server.mjs": ""})
			dep, err := store.CreateDeployment(t.Context(), state.Deployment{AppID: app.ID, Kind: state.DeploymentKindDockerfile, SourcePath: src, InferredProfile: profile, LogPath: filepath.Join(t.TempDir(), "build.log")})
			if err != nil {
				t.Fatal(err)
			}
			build, err := store.CreateBuild(t.Context(), dep.ID, state.DeploymentKindDockerfile, 100, dep.LogPath)
			if err != nil {
				t.Fatal(err)
			}
			artifact := filepath.Join(t.TempDir(), "image.tar")
			if err := os.WriteFile(artifact, []byte("image"), 0o600); err != nil {
				t.Fatal(err)
			}
			want := &api.DockerfileBuildOptions{Args: map[string]string{"GREGALE_RUNNER_NODE24": ref}}
			vm := &fakeVM{out: BuildOutcome{OCIImage: artifact, DockerfileBuildSHA256: want.SHA256()}}
			b := New(store, &fakeNotifier{}, vm, NewCache(t.TempDir()), NewDetector(), nil, Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if _, err := b.ProcessOne(t.Context(), build.ID); err != nil {
				t.Fatalf("ProcessOne: %v", err)
			}
			req := vm.lastRequest
			if req.Framework != FrameworkDocker || req.Runtime != "node24" || req.RuntimeBaseRef != ref || !req.SharedRuntime {
				t.Fatalf("builder request fw=%q runtime=%q base=%q shared=%v args=%+v", req.Framework, req.Runtime, req.RuntimeBaseRef, req.SharedRuntime, req.DockerfileBuild)
			}
		})
	}
}

func writeTarGzFiles(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
