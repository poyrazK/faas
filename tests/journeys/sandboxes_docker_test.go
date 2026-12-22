package journeys

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Docker in sandbox sessions (ADR-20261207161113 §11). Both checks skip
// where Docker is off on the installation (sandbox_unsupported) or the
// plan's RAM cannot fit the daemon.

// dockerHelloImage and dockerWebImage are small public Docker Hub images:
// they pull in registries mode and through the node cache.
const (
	dockerHelloImage = "hello-world"
	dockerWebImage   = "nginx:alpine"
)

// docker: a docker session pulls and runs an image, and a container's
// published port answers through the session's preview URL.
func (j *sandboxJourney) docker(t *testing.T) {
	id := j.createDocker(t)
	token := j.waitReady(t, id)
	if got := j.dockerView(t, id); !got {
		t.Errorf("the session's view does not say docker: true")
	}
	if v := j.mustRunIn(t, id, token, "docker info --format '{{.Driver}}'"); v != "overlay2" {
		t.Errorf("docker storage driver = %q, want overlay2", v)
	}
	start := time.Now()
	if out := j.mustRunIn(t, id, token, "docker run --rm "+dockerHelloImage); !strings.Contains(out, "Hello from Docker!") {
		t.Errorf("docker run %s printed %q", dockerHelloImage, tail(out, 300))
	}
	t.Logf("pulled and ran %s in %s", dockerHelloImage, time.Since(start).Round(time.Millisecond))

	j.mustRunIn(t, id, token, "docker run -d --name web -p 8080:80 "+dockerWebImage)
	j.mustRunIn(t, id, token, `for i in $(seq 100); do node -e 'require("net").connect(8080).on("connect",()=>process.exit(0)).on("error",()=>process.exit(1))' && exit 0; sleep 0.2; done; exit 1`)
	get := j.exposePreview(t, id, 8080)
	if status, body := get(true); status != http.StatusOK || !strings.Contains(body, "nginx") {
		t.Errorf("the container's port through its preview = %d %q, want 200 from nginx", status, tail(body, 200))
	}
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
}

// dockerPersistent: a persistent docker session keeps its pulled images on
// its volume across a pause and resume, and runs them without a pull.
func (j *sandboxJourney) dockerPersistent(t *testing.T) {
	j.waitOwnPersistentEnded(t)
	j.skipDockerOff(t)
	id := j.createPersistentWith(t, map[string]any{"docker": true})
	token := j.waitReady(t, id)
	j.mustRunIn(t, id, token, "docker pull -q "+dockerHelloImage)
	if res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+id+"/pause", map[string]any{}, j.key); res.err != nil || res.status/100 != 2 {
		t.Fatalf("pause: %s", j.tg.redact(res.String()))
	}
	j.waitState(t, id, "paused", sandboxPauseWait, "pausing", "ready", "frozen")
	if res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+id+"/resume", map[string]any{}, j.key); res.err != nil || res.status/100 != 2 {
		t.Fatalf("resume: %s", j.tg.redact(res.String()))
	}
	j.waitState(t, id, "ready", sandboxReadyWait, "paused", "resuming", "queued", "starting")
	token = j.waitReady(t, id)
	if out := j.mustRunIn(t, id, token, "docker run --rm --pull never "+dockerHelloImage); !strings.Contains(out, "Hello from Docker!") {
		t.Errorf("after the resume docker run --pull never printed %q", tail(out, 300))
	}
	if out := j.run(t, id, token, "", "ls -A /workspace/.gregale-docker"); out.ExitCode != 0 || strings.TrimSpace(out.Stdout) != "" {
		t.Errorf("the files under /workspace show Docker's data: %q (exit %d)", tail(out.Stdout, 200), out.ExitCode)
	}
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
}

// createDocker opens an ephemeral docker session that is closed when t
// ends, skipping where Docker is not offered.
func (j *sandboxJourney) createDocker(t *testing.T) string {
	t.Helper()
	j.skipDockerOff(t)
	return j.createSession(t, map[string]any{"docker": true})
}

// skipDockerOff skips when the installation refuses docker: true or the
// plan cannot give a session the RAM it needs. It asks with a create that
// docker's check sees and that a later check refuses, a label under
// Gregale's reserved prefix, so nothing starts.
func (j *sandboxJourney) skipDockerOff(t *testing.T) {
	t.Helper()
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{
		"preset": "codex", "docker": true, "labels": map[string]string{"gregale.dev/e2ej-probe": "x"},
	}, j.key)
	if res.err != nil {
		t.Fatalf("probe docker: %v", res.err)
	}
	switch body := string(res.body); {
	case problemCode(res.body) == "sandbox_unsupported" && strings.Contains(body, "docker"):
		t.Skipf("Docker in sandboxes is off on this installation: %s", tail(body, 300))
	case problemCode(res.body) == "agent_limit" && strings.Contains(body, "RAM"):
		t.Skipf("this account's plan cannot fit a docker session: %s", tail(body, 300))
	}
}

// dockerView reports the view's docker field.
func (j *sandboxJourney) dockerView(t *testing.T, id string) bool {
	t.Helper()
	res := j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+id, nil, j.key)
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("read sandbox %s: %s", id, j.tg.redact(res.String()))
	}
	var v struct {
		Docker bool `json:"docker"`
	}
	_ = json.Unmarshal(res.body, &v)
	return v.Docker
}

// dockerJob: a sandbox job with docker: true (§8) runs a container as its
// command and records docker on its receipt. It skips where Docker or
// sandbox jobs are not offered.
func (j *sandboxJourney) dockerJob(t *testing.T) {
	j.skipDockerOff(t)
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte("docker job\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := j.tg.run(t, 12*time.Minute, "sandbox", "job", "run", "--json", "--source", src, "--docker",
		"--", "docker", "run", "--rm", dockerHelloImage)
	if code := res.problemCode(); code == "sandbox_unsupported" || code == "capacity" && strings.Contains(res.problem(), "jobs") {
		t.Skipf("sandbox jobs with Docker are not offered here: %s", res.problem())
	}
	if res.exit != 0 {
		t.Fatalf("docker job exited %d: %s\n%s", res.exit, res.problem(), tail(string(res.stdout), 500))
	}
	var job struct {
		State  string `json:"state"`
		Docker bool   `json:"docker"`
	}
	if err := json.Unmarshal(res.stdout, &job); err != nil || job.State != "succeeded" || !job.Docker {
		t.Errorf("docker job receipt %q (%v)", tail(string(res.stdout), 500), err)
	}
}

// dockerPrivateImage: a docker session created with a project's stored
// registry credentials (ADR-20261207161113 §12) pulls a private image,
// while its Docker config holds only a placeholder and the same pull
// without that config is refused. It needs a private image and a project
// that stores its registry login (GREGALE_E2E_DOCKER_PRIVATE_IMAGE as
// HOST/REPO[:TAG], GREGALE_E2E_DOCKER_PRIVATE_PROJECT), and skips without
// them or where the feature is off.
func (j *sandboxJourney) dockerPrivateImage(t *testing.T) {
	image, project := os.Getenv("GREGALE_E2E_DOCKER_PRIVATE_IMAGE"), os.Getenv("GREGALE_E2E_DOCKER_PRIVATE_PROJECT")
	registry, _, ok := strings.Cut(image, "/")
	if project == "" || !ok || !strings.Contains(registry, ".") {
		t.Skip("set GREGALE_E2E_DOCKER_PRIVATE_IMAGE (HOST/REPO[:TAG]) and GREGALE_E2E_DOCKER_PRIVATE_PROJECT to run this check")
	}
	j.skipDockerOff(t)
	key, _ := j.tg.scopedKeyWithID(t, t, "sandbox-registry", "sandboxes:write", "registry_credentials:read")
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{
		"preset": "codex", "docker": true, "labels": map[string]string{"e2ej": j.label},
		"registry_credentials": map[string]any{"project": project, "registries": []string{registry}},
	}, key)
	if res.err != nil {
		t.Fatalf("create sandbox: %v", res.err)
	}
	if problemCode(res.body) == "sandbox_unsupported" {
		t.Skipf("registry credentials for Docker sessions are off on this installation: %s", tail(string(res.body), 300))
	}
	var v struct {
		ID          string `json:"id"`
		Credentials []struct {
			Registry    string `json:"registry"`
			Placeholder string `json:"placeholder"`
			Source      string `json:"source"`
		} `json:"credentials"`
	}
	if res.status != http.StatusCreated || json.Unmarshal(res.body, &v) != nil || v.ID == "" {
		t.Fatalf("create sandbox: %s", j.tg.redact(res.String()))
	}
	id := v.ID
	t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, key) })
	if len(v.Credentials) != 1 || v.Credentials[0].Registry != registry || v.Credentials[0].Source != "project:"+project ||
		!strings.HasPrefix(v.Credentials[0].Placeholder, "gregale_ph_") {
		t.Fatalf("the session's credentials = %+v, want one for %s from project:%s", v.Credentials, registry, project)
	}
	placeholder := v.Credentials[0].Placeholder
	token := j.waitReady(t, id)
	// The config's auth is base64(username:placeholder): nothing else.
	auth := j.mustRunIn(t, id, token, `node -e 'const c=require(process.env.HOME+"/.docker/config.json").auths;`+
		`const a=Object.values(c)[0].auth;console.log(Buffer.from(a,"base64").toString().split(":").slice(1).join(":"))'`)
	if auth != placeholder {
		t.Errorf("the Docker config's password = %q, want the session's placeholder", tail(auth, 80))
	}
	start := time.Now()
	j.mustRunIn(t, id, token, "docker pull -q "+image)
	t.Logf("pulled private %s in %s", image, time.Since(start).Round(time.Millisecond))
	if out := j.run(t, id, token, "", "docker rmi -f "+image+" >/dev/null; DOCKER_CONFIG=$(mktemp -d) docker pull -q "+image); out.ExitCode == 0 {
		t.Errorf("%s pulled without credentials: it is not private, so the check above proved nothing", image)
	}
}
