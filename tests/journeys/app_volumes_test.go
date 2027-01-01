package journeys

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestAppVolumes drives volumes for functions and jobs (ADR-20261228093500):
// a job fills a volume, a function reads the version it was deployed with
// until a refresh, and a job that fails publishes nothing.
func TestAppVolumes(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "app-volumes")
	skipHidden(t, hidden, "sandbox-named-volumes")

	project, volume, job := tg.slug("vol"), tg.slug("voldata"), tg.slug("voljob")
	slug := project + "-reader"
	// Cleanups run last first: the app and the job let go of the volume.
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		if res := tg.run(t, time.Minute, "sandbox", "volume", "delete", volume); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete volume %s (%s)", volume, res.problem())
		}
	})
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		if res := tg.run(t, time.Minute, "job", "delete", job); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete job %s (%s)", job, res.problem())
		}
		// A deleted app keeps its versions while it can be restored.
		if res := tg.run(t, 2*time.Minute, "app", "purge", slug, "--yes"); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not purge %s (%s)", slug, res.problem())
		}
	})
	tg.ownApp(t, slug)

	src := fixtureSource(t, "function-volume")
	manifest := filepath.Join(src, "gregale.yaml")
	body, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte(strings.ReplaceAll(string(body), "VOLUME_NAME", volume)), 0o644); err != nil {
		t.Fatal(err)
	}
	deploy := func() cliResult {
		tg.deploySlots <- struct{}{}
		defer func() { <-tg.deploySlots }()
		return tg.exec(t, tg.token, t.TempDir(), deployLimit+5*time.Minute, "deploy", "--path", src, "--name", project,
			"--wait", "--timeout", deployLimit.String(), "--yes", "--no-require-authn", "--reason", "e2e-journeys run "+tg.runID)
	}
	// runJob runs script with the volume mounted at /data, read-write.
	runJob := func(t *testing.T, script string) cliResult {
		t.Helper()
		tg.ok(t, time.Minute, "job", "update", job, "--", "/bin/sh", "-c", script)
		return tg.run(t, 15*time.Minute, "job", "run", job, "--tasks", "1", "--wait", "--wait-timeout", "14m")
	}
	attached := func(t *testing.T) map[string]any {
		t.Helper()
		list := objects(t, tg.ok(t, time.Minute, "app", "volume", "list", slug).stdout)
		if len(list) != 1 {
			t.Fatalf("the app's volumes: %v, want one", list)
		}
		return list[0]
	}
	reads := func(t *testing.T, want string) {
		t.Helper()
		eventually(t, "the function reads "+want, 2*time.Minute, 2*time.Second, func() (bool, string) {
			r := get(tg.appURL(slug) + "/")
			return r.status == http.StatusOK && str(jsonBody(t, r), "value") == want, r.String()
		})
	}
	s := newStory(t)

	if !s.step("create_volume_and_job", func(t *testing.T) {
		tg.ok(t, time.Minute, "sandbox", "volume", "create", volume, "--size-gb", "1")
		tg.ok(t, 2*time.Minute, "job", "create", job, "--image", "alpine:3.20", "--retries", "0", "--", "/bin/sh", "-c", "true")
		tg.ok(t, time.Minute, "job", "volume", "set", job, volume+":/data:rw")
	}) {
		return
	}
	s.check("empty_volume_is_refused_at_deploy", func(t *testing.T) {
		if res := deploy(); res.exit == 0 {
			t.Error("a function was deployed on a volume with no stored version")
		}
	})
	if !s.step("job_fills_the_volume", func(t *testing.T) {
		if res := runJob(t, "echo one > /data/value.txt"); res.exit != 0 {
			t.Fatalf("the run failed: %s", tg.redact(res.problem()))
		}
	}) {
		return
	}
	if !s.step("function_reads_it", func(t *testing.T) {
		if res := deploy(); res.exit != 0 {
			t.Fatalf("deploy failed (exit %d): %s\n%s", res.exit, tg.redact(res.problem()), tg.redact(tail(string(res.stdout)+string(res.stderr), 2000)))
		}
		reads(t, "one")
	}) {
		return
	}
	s.check("function_cannot_write_it", func(t *testing.T) {
		if got := str(jsonBody(t, get(tg.appURL(slug)+"/")), "write"); got != "EROFS" {
			t.Errorf("writing from the function answered %q, want EROFS", got)
		}
	})
	s.check("attached_volume_is_not_deletable", func(t *testing.T) {
		if res := tg.run(t, time.Minute, "sandbox", "volume", "delete", volume); res.exit == 0 || res.problemCode() != "sandbox_volume_in_use" {
			t.Fatalf("deleting it: exit %d %s, want sandbox_volume_in_use", res.exit, res.problem())
		}
	})
	if !s.step("new_data_waits_for_a_refresh", func(t *testing.T) {
		if res := runJob(t, `test "$(cat /data/value.txt)" = one && echo two > /data/value.txt`); res.exit != 0 {
			t.Fatalf("the second run failed: %s", tg.redact(res.problem()))
		}
		v := attached(t)
		if deployed, latest := str(v, "deployed_version"), str(v, "latest_version"); deployed == "" || latest == "" || deployed == latest {
			t.Errorf("deployed %q, latest %q: want two versions", deployed, latest)
		}
		reads(t, "one")
	}) {
		return
	}
	s.check("failed_job_publishes_nothing", func(t *testing.T) {
		before := str(attached(t), "latest_version")
		if res := runJob(t, "echo broken > /data/value.txt; exit 3"); res.exit == 0 {
			t.Fatal("a run that exits 3 was reported as a success")
		}
		if after := str(attached(t), "latest_version"); after != before {
			t.Errorf("the failed run stored version %s after %s", after, before)
		}
	})
	s.check("refresh_reads_the_new_data", func(t *testing.T) {
		tg.ok(t, deployLimit, "app", "volume", "refresh", slug)
		reads(t, "two")
		if v := attached(t); str(v, "deployed_version") != str(v, "latest_version") {
			t.Errorf("after the refresh: %s", compact(v))
		}
	})
}
