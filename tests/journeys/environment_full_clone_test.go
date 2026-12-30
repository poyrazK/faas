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

// TestFullEnvironmentClone is the full environment clone beta gate
// (ADR-590, slices 1 to 3). Production has two services: notes, with a
// managed database and a secret, and files, with a versioned bucket. One
// `env create --full --wait` copies all of it. The journey checks that
//   - the clone serves both services at their own addresses, with the secret;
//   - it holds production's rows and objects as copies: a write on either
//     side never shows on the other;
//   - its receipt names every kind of resource it copied;
//   - deleting it leaves production and its data alone.
//
// It needs room for two databases, so it skips on Hobby.
func TestFullEnvironmentClone(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	for _, id := range []string{"environments", "environment-clones", "managed-postgres", "object-storage", "release-commands"} {
		skipHidden(t, hidden, id)
	}
	const clone = "fullcopy"
	project := tg.slug("envclone")
	j := &postgresJourney{tg: tg, bindings: map[string]string{}}
	j.app, j.db = tg.app(t, "clnotes"), tg.slug("envclone-pg")
	files := tg.app(t, "clfiles")
	key := tg.scopedKey(t, "envclone-store")
	store := &versionedJourney{tg: tg, key: key, bucket: &journeyBucket{app: files}}
	kept := func(t *testing.T) bool { return tg.keep && t.Failed() }

	// Cleanups run last-registered first: the clone (which owns copies of
	// the database and bucket), production's data, then the project.
	t.Cleanup(func() {
		if kept(t) {
			return
		}
		res := tg.run(t, 2*time.Minute, "project", "delete", project, "--yes")
		if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete project %s (%s)", project, res.problem())
		}
	})
	t.Cleanup(func() { j.purge(t, j.db) })
	t.Cleanup(func() {
		if kept(t) || store.bucket.id == "" {
			return
		}
		store.client = s3Client(tg.mintS3Credential(t, key, store.bucket))
		store.deleteVersions(t)
		tg.removeBucket(t, key, store.bucket)
	})
	deleteClone := func(t *testing.T) cliResult {
		return tg.run(t, 5*time.Minute, "environment", "delete", project, clone, "--yes")
	}
	t.Cleanup(func() {
		if kept(t) {
			return
		}
		if res := deleteClone(t); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete environment %s/%s (%s)", project, clone, res.problem())
		}
	})

	j.base = tg.appURL(j.app)
	filesURL := tg.appURL(files)
	copied, copiedFilesURL := *j, ""

	deploy := func(t *testing.T, release string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.Rename(postgresProbeSource(t, release), filepath.Join(dir, "notes")); err != nil {
			t.Fatalf("stage the notes service: %v", err)
		}
		if err := os.CopyFS(filepath.Join(dir, "files"), os.DirFS(fixtureSource(t, "keyless-bucket"))); err != nil {
			t.Fatalf("stage the files service: %v", err)
		}
		compose := "services:\n" +
			"  " + j.app + ":\n    build: ./notes\n    ports: [\"8080:8080\"]\n" +
			"  " + files + ":\n    build: ./files\n    ports: [\"8080:8080\"]\n"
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
	serves := func(t *testing.T, base string) {
		t.Helper()
		eventually(t, base+" serves with its secret", 5*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(base + "/")
			return r.status == http.StatusOK && str(jsonBody(t, r), "setting") == "sealed", r.String()
		})
	}
	// readObject reads one object through the files service; "" means absent.
	readObject := func(t *testing.T, base, name string) string {
		t.Helper()
		var last httpResult
		eventually(t, "GET /object at "+base, 5*time.Minute, 5*time.Second, func() (bool, string) {
			last = get(base + "/object?" + url.Values{"key": {name}}.Encode())
			return last.status == http.StatusOK, last.String()
		})
		return str(jsonBody(t, last), "body")
	}
	s := newStory(t)

	s.step("postgres_available", func(t *testing.T) {
		j.available(t)
		if j.databaseLimit < 2 {
			t.Skipf("the plan holds %d database; a clone needs a second", j.databaseLimit)
		}
	})
	if j.databaseLimit < 2 {
		return
	}

	s.step("deploy_production", func(t *testing.T) {
		deploy(t, "")
		for _, app := range []string{j.app, files} {
			tg.ok(t, time.Minute, "app", app, "--no-require-authn")
		}
		tg.ok(t, time.Minute, "environment", "env", "set", project, "production", "JOURNEY_SETTING=sealed")
	})

	s.step("add_database", func(t *testing.T) {
		tg.ok(t, time.Minute, "postgres", "create", j.db, "--region", j.region)
		j.waitReady(t, j.db)
		j.attach(t, j.db, "DATABASE_URL")
		migration := j.bind(t, j.db, "MIGRATION_DATABASE_URL", "--access", "migration")
		deploy(t, "create")
		j.unbind(t, j.db, migration)
	})

	s.step("add_versioned_bucket", func(t *testing.T) {
		res := tg.run(t, 6*time.Minute, "add", "bucket", objectBucket, "--app", files, "--env", "production", "--keyless", "--versioning")
		if res.exit != 0 {
			t.Fatalf("add bucket --keyless --versioning failed (exit %d): %s", res.exit, res.problem())
		}
		if store.bucket.id = str(object(t, res.stdout), "bucket.id"); store.bucket.id == "" {
			t.Fatalf("add bucket returned no bucket: %s", tail(string(res.stdout), 1000))
		}
		tg.ok(t, 12*time.Minute, "app", files, "restart", "--fresh", "--wait", "--timeout", "10m")
	})

	s.step("write_production_data", func(t *testing.T) {
		serves(t, j.base)
		j.write(t, "DATABASE_URL", "production-row")
		keylessRoundtrip(t, tg, filesURL, "e2e/production.txt")
		// The clone copies one point in time; let these writes be behind it.
		time.Sleep(environmentBranchPointLag + time.Second)
	})

	s.step("full_clone", func(t *testing.T) {
		res := tg.runWithEnv(t, fullClonesCLI, 45*time.Minute, "env", "create", clone, "--from", "production",
			"--project", project, "--full", "--wait", "--timeout", "40m")
		if res.exit != 0 {
			t.Fatalf("full clone failed (exit %d): %s\noutput: %s", res.exit, tg.redact(res.problem()), tg.redact(tail(string(res.stdout), 3000)))
		}
		t.Logf("metric full_clone_with_data_s=%.1f", res.elapsed.Seconds())
		doc := object(t, res.stdout)
		if str(doc, "clone_operation.status") != "ready" {
			t.Fatalf("the clone did not end ready: %s", compact(doc))
		}
		kinds := map[string]bool{}
		for _, r := range asSlice(field(doc, "clone_operation.resources")) {
			kinds[str(r, "kind")] = true
		}
		for _, kind := range []string{"workload", "secret", "managed_postgres", "object_storage"} {
			if !kinds[kind] {
				t.Fatalf("the receipt names no %s: %s", kind, compact(doc))
			}
		}
	})

	s.step("clone_has_its_own_services", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "environment", "get", project, clone).stdout)
		urls := map[string]string{}
		for _, w := range asSlice(field(doc, "workloads")) {
			urls[str(w, "workload_slug")] = strings.TrimSuffix(str(w, "url"), "/")
		}
		copied.base, copiedFilesURL = urls[j.app], urls[files]
		if copied.base == "" || copiedFilesURL == "" || copied.base == j.base || copiedFilesURL == filesURL {
			t.Fatalf("the clone's services have no address of their own: %s", compact(doc))
		}
		serves(t, copied.base)
	})

	s.step("rows_are_a_copy", func(t *testing.T) {
		copied.expectRows(t, "DATABASE_URL", "production-row")
		copied.write(t, "DATABASE_URL", "clone-row")
		j.write(t, "DATABASE_URL", "later-row")
		copied.expectRows(t, "DATABASE_URL", "production-row", "clone-row")
		j.expectRows(t, "DATABASE_URL", "production-row", "later-row")
	})

	s.step("objects_are_a_copy", func(t *testing.T) {
		want := readObject(t, filesURL, "e2e/production.txt")
		if got := readObject(t, copiedFilesURL, "e2e/production.txt"); want == "" || got != want {
			t.Fatalf("the clone's object holds %q, production's %q", got, want)
		}
		keylessRoundtrip(t, tg, copiedFilesURL, "e2e/clone.txt")
		if got := readObject(t, filesURL, "e2e/clone.txt"); got != "" {
			t.Fatalf("a write in the clone reached production's bucket: %q", got)
		}
	})

	s.step("delete_clone_keeps_production", func(t *testing.T) {
		if res := deleteClone(t); res.exit != 0 {
			t.Fatalf("delete the clone (exit %d): %s", res.exit, res.problem())
		}
		eventually(t, "the clone stops serving", 2*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(copied.base + "/")
			return r.status != http.StatusOK, r.String()
		})
		j.expectRows(t, "DATABASE_URL", "production-row", "later-row")
		if readObject(t, filesURL, "e2e/production.txt") == "" {
			t.Fatal("production lost its object with the clone")
		}
	})
}
