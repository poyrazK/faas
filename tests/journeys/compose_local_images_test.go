package journeys

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// `gregale deploy --local-images` (ADR-20261130140000): a Compose project
// whose services build with the customer's own Docker deploys from those
// images, with no registry and no platform build, and a redeploy uploads
// only the layers each service's previous image lacks.

// localImagesDockerfile runs the shop services' Node servers, which have no
// dependencies.
const localImagesDockerfile = "FROM node:22-alpine\nWORKDIR /app\nCOPY . .\nENV PORT=8080\nCMD [\"node\", \"server.js\"]\n"

// localImagesCompose builds web and api locally; web is public and calls
// api by its injected URL.
func localImagesCompose(web, api string) string {
	return fmt.Sprintf(`services:
  %[1]s:
    build: ./web
    platform: linux/amd64
    ports: ["8080:8080"]
    depends_on: [%[2]s]
  %[2]s:
    build: ./api
    platform: linux/amd64
    expose: ["8080"]
    x-gregale-allow-callers: [%[1]s]
`, web, api)
}

// needsLocalDocker skips unless a Docker daemon answers on this machine.
func needsLocalDocker(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("--local-images needs local Docker; docker is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "docker", "info").Run(); err != nil {
		t.Skipf("--local-images needs local Docker; docker info: %v", err)
	}
}

func TestComposeLocalImages(t *testing.T) {
	tg := needs(t, tierFull, true)
	needsLocalDocker(t)
	t.Parallel()
	web, apiService := tg.app(t, "web"), tg.app(t, "api")
	project := tg.slug("localimg")
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		res := tg.run(t, 2*time.Minute, "project", "delete", project, "--yes")
		if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete project %s (%s)", project, res.problem())
		}
	})
	dir := shopServices(t)
	for _, service := range []string{"web", "api"} {
		if err := os.WriteFile(filepath.Join(dir, service, "Dockerfile"), []byte(localImagesDockerfile), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(localImagesCompose(web, apiService)), 0o644); err != nil {
		t.Fatal(err)
	}
	deploy := func(t *testing.T) cliResult {
		t.Helper()
		tg.deploySlots <- struct{}{}
		defer func() { <-tg.deploySlots }()
		res := tg.exec(t, tg.token, t.TempDir(), deployLimit+5*time.Minute, "deploy", "--local-images",
			"--project-slug", project, "--path", dir, "--wait", "--timeout", deployLimit.String(), "--yes")
		if res.exit != 0 {
			problem := res.problem() + string(res.stderr)
			if strings.Contains(problem, "Local image deploys unavailable") || strings.Contains(problem, "may not support --local-images") {
				t.Skipf("local image deploys are off on this target: %s", tg.redact(tail(problem, 300)))
			}
			t.Fatalf("deploy --local-images failed (exit %d): %s\nstderr: %s", res.exit, tg.redact(res.problem()),
				tg.redact(tail(string(res.stderr), 2000)))
		}
		return res
	}
	s := newStory(t)

	s.step("deploy_from_local_docker", func(t *testing.T) {
		res := deploy(t)
		t.Logf("metric local_images_deploy_s=%d", int(res.elapsed.Seconds()))
		tg.ok(t, time.Minute, "app", web, "--no-require-authn")
	})
	s.step("web_answers", func(t *testing.T) {
		eventually(t, "web answers on its public URL", 2*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(tg.appURL(web) + "/")
			return r.status == http.StatusOK && str(jsonBody(t, r), "service") == "web", r.String()
		})
	})
	s.check("web_calls_api", func(t *testing.T) {
		expectServiceCall(t, tg.appURL(web), "env")
	})
	s.check("redeploy_uploads_only_new_layers", func(t *testing.T) {
		res := deploy(t)
		if !strings.Contains(string(res.stderr), "reusing") {
			t.Fatalf("the redeploy reused no layer of the previous images:\n%s", tg.redact(tail(string(res.stderr), 2000)))
		}
		t.Logf("metric local_images_redeploy_s=%d", int(res.elapsed.Seconds()))
	})
}
