package journeys

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fullClonesCLI shows `gregale env create --full`, which the CLI hides while
// full environment clones are not admitted (cmd/gregale/fullclone.go).
var fullClonesCLI = []string{"FAAS_FULL_ENVIRONMENT_CLONES_ENABLED=1"}

// fullCloneUnavailable reports apid refusing full environment clones: their
// admission is off on the target (ADR-590), or the CLI does not know --full.
func fullCloneUnavailable(res cliResult) bool {
	if res.exit == 0 {
		return false
	}
	return res.problemCode() == "environment_full_clone_unavailable" ||
		strings.Contains(strings.ToLower(res.problem()), "flag provided but not defined")
}

// TestKeylessBucketClone is the keyless beta gate's clone step
// (ADR-20261210085843, ADR-20261208152756 amendment 1): a project's
// production workload holds a keyless bucket binding, a full environment
// clone copies the environment, and the clone's workload comes out keyless
// too. Its binding hands it no stored key, it reads and writes its own
// bucket with a workload credential issued in the clone's environment, and
// `audit` finds no stored-key binding on the workload in either environment.
//
// It skips while full environment clones are not admitted on the target or
// keyless bindings are not released to the account.
func TestKeylessBucketClone(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "object-storage")
	project := tg.slug("kclone")
	const clone = "kclone"
	web := tg.app(t, "kcweb")
	key := tg.scopedKey(t, "keyless-clone-store")
	bucket := &journeyBucket{app: web}
	// A full clone copies versions, so the bucket is versioned, and it goes
	// only once every version is gone.
	versions := &versionedJourney{tg: tg, key: key, bucket: bucket}
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		res := tg.run(t, 2*time.Minute, "project", "delete", project, "--yes")
		if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete project %s (%s)", project, res.problem())
		}
	})
	// Gregale refuses to delete an app that still has buckets, so the
	// production bucket goes before the project and app.
	t.Cleanup(func() {
		if bucket.id != "" && !(tg.keep && t.Failed()) {
			versions.client = s3Client(tg.mintS3Credential(t, key, bucket))
			versions.deleteVersions(t)
		}
		tg.removeBucket(t, key, bucket)
	})
	// The clone environment goes first: it owns the clone's bucket copy.
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		res := tg.run(t, 5*time.Minute, "environment", "delete", project, clone, "--yes")
		if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete environment %s/%s (%s)", project, clone, res.problem())
		}
	})
	src := fixtureSource(t, "keyless-bucket")
	production := tg.appURL(web)
	var cloneURL string
	s := newStory(t)

	deploy := func(t *testing.T) {
		dir := t.TempDir()
		if err := os.CopyFS(filepath.Join(dir, "web"), os.DirFS(src)); err != nil {
			t.Fatalf("copy keyless app: %v", err)
		}
		compose := "services:\n  " + web + ":\n    build: ./web\n    ports: [\"8080:8080\"]\n"
		if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644); err != nil {
			t.Fatalf("write compose.yaml: %v", err)
		}
		tg.deploySlots <- struct{}{}
		defer func() { <-tg.deploySlots }()
		res := tg.exec(t, tg.token, t.TempDir(), deployLimit+5*time.Minute, "deploy", "--project",
			"--project-slug", project, "--path", dir, "--wait", "--timeout", deployLimit.String(), "--yes")
		if res.exit != 0 {
			t.Fatalf("project deploy failed (exit %d): %s\noutput: %s", res.exit, tg.redact(res.problem()),
				tg.redact(tail(string(res.stdout), 2000)))
		}
	}

	s.step("deploy_project", func(t *testing.T) {
		deploy(t)
		// The journey calls the workload anonymously, in production and in
		// the clone.
		tg.ok(t, time.Minute, "app", web, "--no-require-authn")
		eventually(t, "production serves", 3*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(production + "/")
			return r.status == http.StatusOK, r.String()
		})
	})

	unavailable := ""
	s.step("bind_keyless_in_production", func(t *testing.T) {
		res := tg.run(t, 6*time.Minute, "add", "bucket", objectBucket, "--app", web, "--env", "production", "--keyless", "--versioning")
		if res.exit != 0 {
			if code := res.problemCode(); code == "object_storage_versioning_unavailable" {
				unavailable = res.problem()
				t.Skipf("the target's storage region has no versioned storage: %s", res.problem())
			} else if code == "object_storage_keyless_unavailable" || code == "capability_not_released" {
				unavailable = res.problem()
				t.Skipf("keyless bindings are not released to this account: %s", res.problem())
			}
			t.Fatalf("add bucket --keyless failed (exit %d): %s", res.exit, res.problem())
		}
		doc := object(t, res.stdout)
		bucket.id = str(doc, "bucket.id")
		if bucket.id == "" || str(doc, "binding.keyless") != "true" {
			t.Fatalf("add bucket --keyless returned an unexpected binding: %s", compact(doc))
		}
		// Redeploy so production starts with the binding's variables.
		deploy(t)
	})
	if unavailable != "" {
		t.Skipf("keyless bindings are not released to this account: %s", unavailable)
	}

	s.step("production_reads_and_writes_keyless", func(t *testing.T) {
		keylessRoundtrip(t, tg, production, "e2e/production.txt")
	})

	cloneOff := ""
	s.step("full_clone_production", func(t *testing.T) {
		res := tg.runWithEnv(t, fullClonesCLI, 45*time.Minute, "env", "create", clone, "--from", "production",
			"--project", project, "--full", "--wait", "--timeout", "40m")
		if fullCloneUnavailable(res) {
			cloneOff = res.problem()
			t.Skipf("full environment clones are not admitted on this target: %s", tg.redact(res.problem()))
		}
		if res.exit != 0 {
			t.Fatalf("full clone failed (exit %d): %s\noutput: %s", res.exit, tg.redact(res.problem()), tg.redact(tail(string(res.stdout), 2000)))
		}
		t.Logf("metric keyless_full_clone_s=%.1f", res.elapsed.Seconds())
		doc := object(t, res.stdout)
		if str(doc, "succeeded") != "true" || str(doc, "clone_operation.status") != "ready" {
			t.Fatalf("full clone did not finish ready: %s", compact(doc))
		}
	})
	if cloneOff != "" {
		t.Skipf("full environment clones are not admitted on this target: %s", cloneOff)
	}

	s.step("clone_names_its_workload_url", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "environment", "get", project, clone).stdout)
		for _, w := range asSlice(field(doc, "workloads")) {
			if str(w, "workload_slug") == web {
				cloneURL = strings.TrimSuffix(str(w, "url"), "/")
			}
		}
		if cloneURL == "" || cloneURL == production {
			t.Fatalf("clone workload url = %q in %s; want its own address", cloneURL, compact(doc))
		}
	})

	s.step("clone_gets_no_stored_key", func(t *testing.T) {
		eventually(t, "the clone serves its keyless binding", 5*time.Minute, 5*time.Second, func() (bool, string) {
			r := get(cloneURL + "/")
			if r.status != http.StatusOK {
				return false, r.String()
			}
			doc := jsonBody(t, r)
			return str(doc, "keyless") == "true" && str(doc, "bucket") != "", compact(doc)
		})
		if doc := jsonBody(t, get(cloneURL+"/")); str(doc, "stored_key") != "false" {
			t.Fatalf("the clone's binding delivered a stored key: %s", compact(doc))
		}
	})

	s.step("clone_reads_and_writes_keyless", func(t *testing.T) {
		keylessRoundtrip(t, tg, cloneURL, "e2e/clone.txt")
	})

	s.check("audit_finds_no_stored_key", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "app", "binding", "object-storage", "audit", web).stdout)
		if items := asSlice(field(doc, "items")); len(items) != 0 {
			t.Fatalf("audit lists stored-key bindings after the clone: %s", compact(doc))
		}
	})
}

// keylessRoundtrip writes and reads key through the keyless app at base and
// checks the SDK used a workload credential (GRGW…).
func keylessRoundtrip(t *testing.T, tg *target, base, key string) {
	t.Helper()
	body := "keyless " + tg.slug("object")
	r := get(base + "/roundtrip?" + url.Values{"key": {key}, "body": {body}}.Encode())
	if r.status != http.StatusOK {
		t.Fatalf("the app's S3 round trip at %s failed: %s", base, r.String())
	}
	doc := jsonBody(t, r)
	if str(doc, "body") != body || str(doc, "access_key_prefix") != "GRGW" {
		t.Fatalf("the app's S3 round trip at %s returned %s, want body %q from a GRGW workload credential", base, compact(doc), body)
	}
}
