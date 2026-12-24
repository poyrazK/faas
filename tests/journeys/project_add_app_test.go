package journeys

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// joinedApp is the state TestProjectAddApp's steps share: core is the
// project's first service, added the standalone app that joins it.
type joinedApp struct {
	tg                   *target
	project, core, added string
}

// TestProjectAddApp is ADR-20261219113705 as a customer sees it: a standalone
// app joins a project that has already published a release. Until a release
// names it the app is pending: it keeps its URL and serves its own
// deployments, a release of the rest leaves it alone, and a full clone of
// production copies it. An atomic deploy that names it takes it in, and the
// two then switch together.
//
// It skips while the target refuses additions to a released project
// (project_add_app_managed_enabled); the clone steps skip while full
// environment clones are not admitted.
func TestProjectAddApp(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &joinedApp{tg: tg, project: tg.slug("join"), core: tg.app(t, "jcore"), added: tg.app(t, "jadded")}
	const stage = "joined"
	t.Cleanup(func() { j.cleanup(t, "project", "delete", j.project, "--yes") })
	// The stage goes first: the project cannot be deleted around it.
	t.Cleanup(func() { j.cleanup(t, "environment", "delete", j.project, stage, "--yes") })
	s := newStory(t)

	s.step("deploy_project", func(t *testing.T) {
		j.deployProject(t, "one", []string{j.core})
		tg.ok(t, time.Minute, "app", j.core, "--no-require-authn", "--revision-pin-ttl", "1h")
		j.serves(t, tg.appURL(j.core), "one")
	})
	started := false
	s.step("publish_first_release", func(t *testing.T) { started = j.firstRelease(t) })
	s.step("deploy_standalone_app", func(t *testing.T) {
		tg.deployVersion(t, j.added, "own-one")
		j.serves(t, tg.appURL(j.added), "own-one")
	})

	refused := ""
	s.step("add_app_to_released_project", func(t *testing.T) {
		res := tg.run(t, 2*time.Minute, "project", "add-app", j.project, j.added, "--yes")
		if res.exit != 0 && res.problemCode() == "project_app_managed" {
			refused = res.problem()
			t.Skipf("the target does not add apps to released projects yet: %s", tg.redact(refused))
		}
		if res.exit != 0 {
			t.Fatalf("project add-app failed (exit %d): %s", res.exit, tg.redact(res.problem()))
		}
	})
	if refused != "" {
		t.Skipf("the target does not add apps to released projects yet: %s", tg.redact(refused))
	}

	s.step("added_app_keeps_serving", func(t *testing.T) {
		j.serves(t, tg.appURL(j.added), "own-one")
		// Pending apps are still wakeable: routing and placement both read
		// the app's own deployment.
		tg.ok(t, 2*time.Minute, "app", "park", j.added)
		waitParked(t, tg, j.added)
		j.serves(t, tg.appURL(j.added), "own-one")
	})
	s.step("added_app_deploys_by_itself", func(t *testing.T) {
		tg.deployVersion(t, j.added, "own-two")
		j.serves(t, tg.appURL(j.added), "own-two")
	})
	s.step("release_without_added_app", func(t *testing.T) {
		j.deployProject(t, "two", []string{j.core}, "--atomic")
		j.serves(t, tg.appURL(j.core), "two")
		j.serves(t, tg.appURL(j.added), "own-two")
		if started {
			j.hasVariable(t, "after")
		}
	})

	s.check("full_clone_copies_added_app", func(t *testing.T) { j.cloned(t, stage) })

	s.step("release_takes_added_app_in", func(t *testing.T) {
		j.deployProject(t, "three", []string{j.core, j.added}, "--atomic")
		j.serves(t, tg.appURL(j.core), "three")
		j.serves(t, tg.appURL(j.added), "three")
	})
}

// firstRelease starts the project's releases from its running deployment
// (ADR-20261223170000) and checks that core keeps its version and variable,
// and that a variable saved later reaches the release. Where the target does
// not offer that yet it deploys core for production by name and publishes
// through the API, and returns false.
func (j *joinedApp) firstRelease(t *testing.T) bool {
	t.Helper()
	tg := j.tg
	tg.ok(t, 5*time.Minute, "env", "set", "--app", j.core, joinVariable+"=before", "--restart")
	j.hasVariable(t, "before")
	res := tg.run(t, 5*time.Minute, "environment", "release-sets", "start", j.project, "--yes")
	if res.exit == 0 {
		j.serves(t, tg.appURL(j.core), "one")
		j.hasVariable(t, "before")
		tg.ok(t, 5*time.Minute, "env", "set", "--app", j.core, joinVariable+"=after", "--restart")
		j.hasVariable(t, "after")
		return true
	}
	if res.problemCode() != "project_release_start_not_enabled" {
		t.Fatalf("start the project's first release (exit %d): %s", res.exit, tg.redact(res.problem()))
	}
	t.Logf("the target does not start releases from running deployments yet: %s", tg.redact(res.problem()))
	tg.deployVersion(t, j.core, "first", "--env", "production")
	j.serves(t, tg.appURL(j.core), "first")
	r := tg.apiCall(http.MethodPost, "/v1/projects/"+j.project+"/environments/production/release-sets",
		map[string]any{"ttl_seconds": 3600, "deployments": map[string]string{j.core: j.liveDeployment(t, j.core)}},
		tg.scopedKey(t, "join-release"))
	if r.status != http.StatusCreated {
		t.Fatalf("publish the project's first release: %s", tg.redact(r.String()))
	}
	return false
}

const joinVariable = "E2E_JOIN"

// hasVariable waits until core sees value in joinVariable.
func (j *joinedApp) hasVariable(t *testing.T, value string) {
	t.Helper()
	sum := sha256.Sum256([]byte(value))
	want := hex.EncodeToString(sum[:])
	eventually(t, j.core+" sees "+joinVariable+"="+value, 3*time.Minute, 3*time.Second, func() (bool, string) {
		r := get(j.tg.appURL(j.core) + "/env?key=" + joinVariable)
		return r.status == http.StatusOK && strings.Contains(string(r.body), want), r.String()
	})
}

// deployProject deploys the named services as the project's whole Compose
// file, every one built from the probe app at version.
func (j *joinedApp) deployProject(t *testing.T, version string, services []string, extra ...string) {
	t.Helper()
	dir := t.TempDir()
	var compose strings.Builder
	compose.WriteString("services:\n")
	for _, service := range services {
		if err := os.CopyFS(filepath.Join(dir, service), os.DirFS(probeSource(t, version))); err != nil {
			t.Fatalf("copy probe app: %v", err)
		}
		compose.WriteString("  " + service + ":\n    build: ./" + service + "\n    ports: [\"8080:8080\"]\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose.String()), 0o644); err != nil {
		t.Fatalf("write compose.yaml: %v", err)
	}
	j.tg.deploySlots <- struct{}{}
	defer func() { <-j.tg.deploySlots }()
	args := append([]string{"deploy", "--project", "--project-slug", j.project, "--path", dir,
		"--wait", "--timeout", deployLimit.String(), "--yes"}, extra...)
	res := j.tg.exec(t, j.tg.token, t.TempDir(), deployLimit+5*time.Minute, args...)
	if res.exit != 0 {
		t.Fatalf("project deploy of version %s failed (exit %d): %s\noutput: %s", version, res.exit, j.tg.redact(res.problem()),
			j.tg.redact(tail(string(res.stdout), 2000)))
	}
}

func (j *joinedApp) liveDeployment(t *testing.T, app string) string {
	t.Helper()
	doc := object(t, j.tg.ok(t, time.Minute, "release", "list", "--app", app, "--limit", "5").stdout)
	for _, item := range asSlice(field(doc, "items")) {
		if str(item, "status") == "live" {
			return str(item, "id")
		}
	}
	t.Fatalf("%s has no live deployment: %s", app, compact(doc))
	return ""
}

// serves waits for base to answer with version.
func (j *joinedApp) serves(t *testing.T, base, version string) {
	t.Helper()
	eventually(t, base+" serves "+version, 3*time.Minute, 3*time.Second, func() (bool, string) {
		r := get(base + "/")
		return r.status == http.StatusOK && strings.Contains(string(r.body), version), r.String()
	})
}

// cloned makes a full clone of production and checks the stage has its own
// copy of both apps, each at the version production serves.
func (j *joinedApp) cloned(t *testing.T, stage string) {
	res := j.tg.runWithEnv(t, fullClonesCLI, 45*time.Minute, "env", "create", stage, "--from", "production",
		"--project", j.project, "--full", "--wait", "--timeout", "40m")
	if fullCloneUnavailable(res) {
		t.Skipf("full environment clones are not admitted on this target: %s", j.tg.redact(res.problem()))
	}
	if res.exit != 0 {
		t.Fatalf("full clone failed (exit %d): %s\noutput: %s", res.exit, j.tg.redact(res.problem()), j.tg.redact(tail(string(res.stdout), 2000)))
	}
	t.Logf("metric pending_app_full_clone_s=%.1f", res.elapsed.Seconds())
	doc := object(t, j.tg.ok(t, time.Minute, "environment", "get", j.project, stage).stdout)
	urls := map[string]string{}
	for _, w := range asSlice(field(doc, "workloads")) {
		urls[str(w, "workload_slug")] = strings.TrimSuffix(str(w, "url"), "/")
	}
	for app, version := range map[string]string{j.core: "two", j.added: "own-two"} {
		if urls[app] == "" || urls[app] == j.tg.appURL(app) {
			t.Fatalf("stage url of %s = %q in %s; want its own stage address", app, urls[app], compact(doc))
		}
		j.serves(t, urls[app], version)
	}
}

func (j *joinedApp) cleanup(t *testing.T, args ...string) {
	if j.tg.keep && t.Failed() {
		return
	}
	res := j.tg.run(t, 5*time.Minute, args...)
	if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
		t.Logf("warning: cleanup %s failed (%s)", strings.Join(args[:3], " "), res.problem())
	}
}
