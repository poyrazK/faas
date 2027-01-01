package journeys

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Disposable runs: `gregale run` (ADR-171 code runs, ADR-1161 image runs).
// Both are operator-gated (FAAS_EXECUTION_API_ENABLED, FAAS_IMAGE_RUNS). Each
// journey's first step fails while its gate is off on the target, so a run
// answers "is it ready here?"; while a gate is off on production that step
// is a known failure (known_failures.json) and the rest report blocked. A
// plan that does not include the feature skips instead: that is the account,
// not the product.

// runsImage is a small public image every registry mirror serves.
const runsImage = "alpine:3.20"

// TestDisposableCodeRuns is a customer running untrusted source with
// `gregale run --runtime`: a run in each of the four runtimes with its output, the
// sandbox has no network, a failing program reports failure, and a detached
// run can be listed, read and cancelled.
func TestDisposableCodeRuns(t *testing.T) {
	tg := needs(t, tierFull, true)
	marker := "e2ej-run-" + tg.runID
	s := newStory(t)
	maxTimeoutMS := "5000" // the standard class's plan ceiling, from capabilities
	// The month's run usage before this journey's runs (ADR-171 amendment 1:
	// runs are billed from the terminal usage ledger, like jobs).
	var runsBefore, succeededBefore, wallBefore float64
	runUsage := func(t *testing.T) (runs, succeeded, wallMS float64) {
		doc := objects(t, tg.ok(t, time.Minute, "billing", "usage", "summary").stdout)[0]
		if field(doc, "executions") == nil {
			t.Fatalf("usage summary has no executions section: %s", compact(doc))
		}
		return num(doc, "executions.runs"), num(doc, "executions.succeeded"), num(doc, "executions.wall_time_ms")
	}

	s.step("code_runs_enabled", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "runs", "capabilities").stdout)
		if str(doc, "plan_entitled") != "true" {
			t.Skipf("the account's %s plan does not include runs", str(doc, "plan"))
		}
		if str(doc, "admission_available") != "true" {
			t.Fatalf("code runs are not available on this target (control_plane_enabled=%s, reasons=%s)",
				str(doc, "control_plane_enabled"), compact(field(doc, "unavailable_reasons")))
		}
		runsBefore, succeededBefore, wallBefore = runUsage(t)
		for _, c := range asList(field(doc, "execution_classes")) {
			if str(c, "execution_class") == "standard" && str(c, "max_timeout_ms") != "" {
				maxTimeoutMS = str(c, "max_timeout_ms")
			}
		}
	})

	s.step("python_run", func(t *testing.T) {
		src := "import sys\ndef main(input, context):\n    print('" + marker + "-py', sys.version_info[0])\n"
		res := tg.ok(t, 3*time.Minute, "run", "--runtime", "python313", "--source", src, "--wait")
		doc := object(t, res.stdout)
		if str(doc, "status") != "succeeded" || !strings.Contains(str(doc, "stdout"), marker+"-py 3") {
			t.Fatalf("python run = %s", compact(doc))
		}
	})

	s.check("node_run", func(t *testing.T) {
		src := "export default () => { console.log('" + marker + "-node', process.versions.node.split('.')[0]) }\n"
		res := tg.ok(t, 3*time.Minute, "run", "--runtime", "node22", "--source", src, "--wait")
		doc := object(t, res.stdout)
		if str(doc, "status") != "succeeded" || !strings.Contains(str(doc, "stdout"), marker+"-node 22") {
			t.Fatalf("node run = %s", compact(doc))
		}
	})

	// ADR-171: all four runtimes are offered. node24 runs twice, so a second
	// run in one runtime is covered whichever way it starts.
	for _, rt := range []struct{ step, name, src, want string }{
		{"python312_run", "python312", "import sys\ndef main(input, context):\n    print('" + marker + "-py312', sys.version_info[0], sys.version_info[1])\n", marker + "-py312 3 12"},
		{"node24_run", "node24", "export default () => { console.log('" + marker + "-node24', process.versions.node.split('.')[0]) }\n", marker + "-node24 24"},
		{"node24_second_run", "node24", "export default () => { console.log('" + marker + "-node24', process.versions.node.split('.')[0]) }\n", marker + "-node24 24"},
	} {
		s.check(rt.step, func(t *testing.T) {
			doc := object(t, tg.ok(t, 3*time.Minute, "run", "--runtime", rt.name, "--source", rt.src, "--wait").stdout)
			if str(doc, "status") != "succeeded" || !strings.Contains(str(doc, "stdout"), rt.want) {
				t.Fatalf("%s run = %s", rt.name, compact(doc))
			}
		})
	}

	s.check("typescript_file", func(t *testing.T) {
		src := "export default (input: { n: number }): void => { console.log('" + marker + "-ts', input.n + 1) }\n"
		file := filepath.Join(t.TempDir(), "job.ts")
		if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, rt := range []string{"node22", "node24"} {
			doc := object(t, tg.ok(t, 3*time.Minute, "run", "--runtime", rt, "--file", file, "--input", `{"n":41}`, "--wait").stdout)
			if str(doc, "status") != "succeeded" || !strings.Contains(str(doc, "stdout"), marker+"-ts 42") {
				t.Fatalf("%s TypeScript run = %s", rt, compact(doc))
			}
		}
	})

	s.check("default_runs_start_from_templates", func(t *testing.T) {
		// ADR-171 amendments 5 and 6: nodes capture a template for the default
		// shape of every runtime, and a receipt's start_path says whether the
		// run restored from one. A run may still cold boot (a node captures
		// its template on a timer, and cold boot is always the fallback), so
		// each runtime gets a few tries; never restoring is the failure, as
		// when the only template shape matched no default run.
		sources := map[string]string{
			"node22":    "export default () => { console.log('" + marker + "-tpl') }\n",
			"node24":    "export default () => { console.log('" + marker + "-tpl') }\n",
			"python312": "def main(input, context):\n    print('" + marker + "-tpl')\n",
			"python313": "def main(input, context):\n    print('" + marker + "-tpl')\n",
		}
		for _, rt := range []string{"node22", "node24", "python312", "python313"} {
			var seen []string
			restored := false
			for try := 0; try < 6 && !restored; try++ {
				if try > 0 {
					time.Sleep(15 * time.Second)
				}
				doc := object(t, tg.ok(t, 3*time.Minute, "run", "--runtime", rt, "--source", sources[rt], "--wait").stdout)
				if str(doc, "status") != "succeeded" {
					t.Fatalf("%s run = %s", rt, compact(doc))
				}
				path := str(doc, "start_path")
				if path == "" {
					t.Skipf("the target's run receipts have no start_path (it predates ADR-171 amendment 6)")
				}
				seen = append(seen, path)
				restored = path == "template"
			}
			if !restored {
				t.Errorf("%s: no default run restored from a template in %d tries (start_path: %s)", rt, len(seen), strings.Join(seen, ", "))
			}
		}
	})

	s.check("no_network", func(t *testing.T) {
		// ADR-171: runs are networkless. Any outbound connection must fail.
		src := "import socket\n" +
			"def main(input, context):\n" +
			"    try:\n" +
			"        socket.create_connection(('1.1.1.1', 443), timeout=3)\n" +
			"        print('NETWORK_REACHED')\n" +
			"    except OSError as e:\n" +
			"        print('network-blocked', type(e).__name__)\n"
		doc := object(t, tg.ok(t, 3*time.Minute, "run", "--runtime", "python313", "--source", src, "--wait").stdout)
		out := str(doc, "stdout")
		if str(doc, "status") != "succeeded" || strings.Contains(out, "NETWORK_REACHED") || !strings.Contains(out, "network-blocked") {
			t.Fatalf("network probe = %s", compact(doc))
		}
	})

	s.check("failing_program", func(t *testing.T) {
		src := "import sys\ndef main(input, context):\n    print('" + marker + "-fail')\n    sys.exit(3)\n"
		res := tg.run(t, 3*time.Minute, "run", "--runtime", "python313", "--source", src, "--wait")
		if res.exit == 0 {
			t.Fatalf("a program exiting 3 left the CLI at exit 0: %s", tail(string(res.stdout), 1000))
		}
		doc := object(t, res.stdout)
		if str(doc, "status") == "succeeded" {
			t.Fatalf("a program exiting 3 is reported succeeded: %s", compact(doc))
		}
		if code := str(doc, "exit_code"); code != "" && code != "3" {
			t.Fatalf("exit_code = %s, want 3: %s", code, compact(doc))
		}
	})

	var detached string
	s.step("detached_run_listed_and_read", func(t *testing.T) {
		src := "def main(input, context):\n    print('" + marker + "-detached')\n"
		doc := object(t, tg.ok(t, time.Minute, "run", "--runtime", "python313", "--source", src).stdout)
		detached = str(doc, "id")
		if detached == "" {
			t.Fatalf("detached run has no id: %s", compact(doc))
		}
		eventually(t, "detached run finished", 3*time.Minute, 2*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "runs", "get", detached)
			if res.exit != 0 {
				return false, res.problem()
			}
			got := object(t, res.stdout)
			return str(got, "status") == "succeeded" && strings.Contains(str(got, "stdout"), marker+"-detached"), compact(got)
		})
		list := object(t, tg.ok(t, time.Minute, "runs", "list").stdout)
		found := false
		for _, e := range asList(field(list, "executions")) {
			found = found || str(e, "id") == detached
		}
		if !found {
			t.Fatalf("runs list does not show %s", detached)
		}
	})

	s.check("cancel", func(t *testing.T) {
		// Sleep past the plan's ceiling and cancel at once: the run must end
		// cancelled, not timed_out.
		src := "import time\ndef main(input, context):\n    time.sleep(600)\n"
		doc := object(t, tg.ok(t, time.Minute, "run", "--runtime", "python313", "--source", src, "--timeout-ms", maxTimeoutMS).stdout)
		id := str(doc, "id")
		if id == "" {
			t.Fatalf("run has no id: %s", compact(doc))
		}
		tg.ok(t, time.Minute, "runs", "cancel", id)
		eventually(t, "run cancelled", 2*time.Minute, 2*time.Second, func() (bool, string) {
			got := object(t, tg.ok(t, time.Minute, "runs", "get", id).stdout)
			return str(got, "status") == "cancelled", str(got, "status")
		})
	})

	s.check("runs_execute_concurrently", func(t *testing.T) {
		// ADR-171 amendment 8: each node once ran a single code run at a time,
		// so runs an account may have at once queued behind each other.
		const together = 4
		caps := object(t, tg.ok(t, time.Minute, "runs", "capabilities").stdout)
		if n, _ := strconv.Atoi(str(caps, "limits.max_concurrent_runs")); n < together {
			t.Skipf("the plan runs %d at once, this step needs %d", n, together)
		}
		src := "import time\ndef main(input, context):\n    time.sleep(6)\n"
		ids := make([]string, 0, together)
		for range together {
			doc := object(t, tg.ok(t, time.Minute, "run", "--runtime", "python313", "--source", src, "--timeout-ms", maxTimeoutMS).stdout)
			ids = append(ids, str(doc, "id"))
		}
		var lastStart, firstFinish time.Time
		for _, id := range ids {
			eventually(t, "run "+id+" finished", 2*time.Minute, 2*time.Second, func() (bool, string) {
				got := object(t, tg.ok(t, time.Minute, "runs", "get", id).stdout)
				if str(got, "status") != "succeeded" {
					return false, compact(got)
				}
				started, startErr := time.Parse(time.RFC3339Nano, str(got, "started_at"))
				finished, finishErr := time.Parse(time.RFC3339Nano, str(got, "finished_at"))
				if startErr != nil || finishErr != nil {
					return false, compact(got)
				}
				if started.After(lastStart) {
					lastStart = started
				}
				if firstFinish.IsZero() || finished.Before(firstFinish) {
					firstFinish = finished
				}
				return true, ""
			})
		}
		if !lastStart.Before(firstFinish) {
			t.Fatalf("%d runs did not overlap: the last started at %s, after the first finished at %s", together, lastStart, firstFinish)
		}
	})

	s.check("timed_out_run_is_billed", func(t *testing.T) {
		// ADR-171 amendment 8: a run its deadline ends records the time it ran.
		src := "import time\ndef main(input, context):\n    time.sleep(600)\n"
		res := tg.run(t, time.Minute, "run", "--runtime", "python313", "--source", src, "--timeout-ms", "3000", "--wait")
		doc := object(t, res.stdout)
		wall, _ := strconv.Atoi(str(doc, "usage.wall_time_ms"))
		if str(doc, "status") != "timed_out" || str(doc, "started_at") == "" || wall <= 0 {
			t.Fatalf("timed-out run = %s, want status timed_out with its running time in usage.wall_time_ms", compact(doc))
		}
	})

	s.check("usage_reports_cpu_and_memory", func(t *testing.T) {
		// ADR-171 amendment 9: a finished run records what its program used,
		// whether it succeeds or fails. The program holds 64 MiB and computes
		// for at least 200 ms of CPU time.
		work := "import time\ndef main(input, context):\n" +
			"    held = b'x' * (64 << 20)\n" +
			"    while time.process_time() < 0.2:\n        sum(range(1000))\n"
		for _, tc := range []struct{ name, src, status string }{
			{"succeeded", work + "    return len(held)\n", "succeeded"},
			{"failed", work + "    raise ValueError(len(held))\n", "failed"},
		} {
			res := tg.run(t, 3*time.Minute, "run", "--runtime", "python313", "--source", tc.src, "--wait")
			doc := object(t, res.stdout)
			cpu, _ := strconv.Atoi(str(doc, "usage.cpu_time_ms"))
			peak, _ := strconv.Atoi(str(doc, "usage.peak_memory_mb"))
			if str(doc, "status") != tc.status || cpu < 200 || peak < 64 {
				t.Errorf("%s run = %s, want usage.cpu_time_ms >= 200 and usage.peak_memory_mb >= 64", tc.name, compact(doc))
			}
		}
	})

	s.check("usage_recorded", func(t *testing.T) {
		// Each finished run settles one usage ledger row, which the month's
		// usage summary counts. At least the five synchronous successful runs
		// above (python313, node22, python312, node24 twice) must show.
		const ran = 5
		eventually(t, "runs counted in usage", 2*time.Minute, 5*time.Second, func() (bool, string) {
			runs, succeeded, wall := runUsage(t)
			ok := runs-runsBefore >= ran && succeeded-succeededBefore >= ran && wall > wallBefore
			return ok, fmt.Sprintf("runs %v→%v succeeded %v→%v wall_ms %v→%v", runsBefore, runs, succeededBefore, succeeded, wallBefore, wall)
		})
	})
}

// TestImageRuns is a customer running one command from a public image with
// `gregale run --image`: the image's own output, the command's exit code,
// docker-style -e/-u/-w, and a detached run cancelled with `job cancel`.
// Interactive `-it` needs a terminal and is not covered here.
func TestImageRuns(t *testing.T) {
	tg := needs(t, tierFull, true)
	marker := "e2ej-img-" + tg.runID
	s := newStory(t)

	s.step("image_runs_enabled", func(t *testing.T) {
		res := tg.run(t, 10*time.Minute, "run", "--image", runsImage, "echo", marker)
		switch res.problemCode() {
		case "jobs_not_allowed":
			t.Skip("the account's plan does not include jobs, which image runs need")
		case "not_implemented":
			t.Fatalf("image runs are not enabled on this target: %s", tg.redact(res.problem()))
		}
		if res.exit != 0 {
			t.Fatalf("gregale run --image %s echo failed (exit %d): %s", runsImage, res.exit, tg.redact(res.problem()))
		}
		doc := object(t, res.stdout)
		if str(doc, "task.status") != "succeeded" || !strings.Contains(str(doc, "log"), marker) {
			t.Fatalf("image run = %s", compact(doc))
		}
		if str(doc, "run.image_digest") == "" {
			t.Errorf("image run has no pinned digest: %s", compact(field(doc, "run")))
		}
	})

	s.check("exit_code_passes_through", func(t *testing.T) {
		res := tg.run(t, 5*time.Minute, "run", "--image", runsImage, "sh", "-c", "echo "+marker+"-exit; exit 7")
		if res.exit != 7 {
			t.Fatalf("CLI exit = %d, want the command's 7: %s %s", res.exit, tail(string(res.stdout), 1000), res.problem())
		}
		if doc := object(t, res.stdout); str(doc, "exit_code") != "7" {
			t.Fatalf("exit_code = %s, want 7: %s", str(doc, "exit_code"), compact(doc))
		}
	})

	s.check("env_user_workdir", func(t *testing.T) {
		res := tg.ok(t, 5*time.Minute, "run", "-e", "MODE=batch", "-u", "nobody", "-w", "/tmp",
			"--image", runsImage, "sh", "-c", `echo "$MODE uid=$(id -u) cwd=$(pwd)"`)
		doc := object(t, res.stdout)
		if want := "batch uid=65534 cwd=/tmp"; !strings.Contains(str(doc, "log"), want) {
			t.Fatalf("log = %q, want %q", str(doc, "log"), want)
		}
	})

	s.check("detached_cancel", func(t *testing.T) {
		doc := object(t, tg.ok(t, 5*time.Minute, "run", "-d", "--image", runsImage, "sleep", "600").stdout)
		job, run := str(doc, "job"), str(doc, "run_id")
		if job == "" || run == "" {
			t.Fatalf("detached image run = %s", compact(doc))
		}
		tg.ok(t, time.Minute, "job", "cancel", job, run)
		eventually(t, "image run cancelled", 3*time.Minute, 2*time.Second, func() (bool, string) {
			got := object(t, tg.ok(t, time.Minute, "job", "status", job, run).stdout)
			return str(got, "aggregate_status") == "cancelled", str(got, "aggregate_status")
		})
	})
}

// Private-registry fixture for TestImageRunsPrivateRegistry: an image only
// these credentials can pull, on a registry other than Docker Hub (for
// example ghcr.io/<org>/<private-repo>:tag), and a read-only token for it.
const (
	privateImageEnv         = "GREGALE_E2E_PRIVATE_IMAGE"
	privateImageUserEnv     = "GREGALE_E2E_PRIVATE_IMAGE_USER"
	privateImagePasswordEnv = "GREGALE_E2E_PRIVATE_IMAGE_PASSWORD"
)

// TestImageRunsPrivateRegistry runs a private image the two ways a customer
// hands over a pull credential: --registry-username with the password on
// stdin, and --docker-config pointing at what `docker login` wrote. First,
// the same image does not run without a credential; the password never shows
// up in the CLI's output. Image runs keep one runner job per image (ir-<hash>)
// holding the stored credential and the pulled image, so the journey deletes
// it at the end and the next run starts anonymous again. It skips without the
// fixture or on Free, which has no jobs.
func TestImageRunsPrivateRegistry(t *testing.T) {
	tg := needs(t, tierFull, true)
	image, user, password := os.Getenv(privateImageEnv), os.Getenv(privateImageUserEnv), os.Getenv(privateImagePasswordEnv)
	if image == "" || user == "" || password == "" {
		t.Skipf("needs %s, %s and %s: a private image and a read-only token for it (see tests/journeys/README.md)",
			privateImageEnv, privateImageUserEnv, privateImagePasswordEnv)
	}
	if plan := str(object(t, tg.ok(t, time.Minute, "whoami").stdout), "plan"); plan == "free" {
		t.Skip("the Free plan does not include jobs, which image runs need")
	}
	marker := "e2ej-priv-" + tg.runID
	s := newStory(t)
	runners := map[string]bool{}
	dropRunners := func(t *testing.T) {
		for job := range runners {
			tg.run(t, time.Minute, "job", "delete", job)
			delete(runners, job)
		}
	}
	t.Cleanup(func() { dropRunners(t) })
	// result checks the password stayed out of the output and notes the
	// run's runner job.
	result := func(t *testing.T, res cliResult) map[string]any {
		t.Helper()
		if strings.Contains(string(res.stdout), password) || strings.Contains(string(res.stderr), password) {
			t.Fatalf("the CLI printed the registry password")
		}
		var doc map[string]any
		if json.Unmarshal(bytes.TrimSpace(res.stdout), &doc) != nil {
			return nil
		}
		for _, job := range []string{str(doc, "run.job"), str(doc, "job")} {
			if strings.HasPrefix(job, "ir-") {
				runners[job] = true
			}
		}
		return doc
	}
	anonymous := func(t *testing.T) cliResult {
		t.Helper()
		res := tg.run(t, 10*time.Minute, "run", "--image", image, "echo", marker+"-anon")
		result(t, res)
		return res
	}

	s.check("no_credential_refused", func(t *testing.T) {
		res := anonymous(t)
		if res.exit == 0 && len(runners) > 0 {
			// A runner job left by an earlier run still holds the credential:
			// drop it and ask again.
			dropRunners(t)
			res = anonymous(t)
		}
		if res.exit == 0 || strings.Contains(string(res.stdout), marker+"-anon") {
			t.Fatalf("a private image ran without a credential: %s", tail(string(res.stdout), 500))
		}
	})

	s.step("username_and_password_stdin", func(t *testing.T) {
		res := tg.execStdin(t, password+"\n", 10*time.Minute, "run",
			"--registry-username", user, "--registry-password-stdin", "--image", image, "echo", marker+"-stdin")
		doc := result(t, res)
		if res.exit != 0 {
			t.Fatalf("private image run with --registry-username failed (exit %d): %s", res.exit, tg.redact(res.problem()))
		}
		if !strings.Contains(str(doc, "log"), marker+"-stdin") {
			t.Fatalf("private image run = %s", compact(doc))
		}
	})

	s.check("docker_config", func(t *testing.T) {
		dir := t.TempDir()
		host, _, _ := strings.Cut(image, "/")
		auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
		config := `{"auths":{"` + host + `":{"auth":"` + auth + `"}}}`
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		res := tg.run(t, 10*time.Minute, "run", "--docker-config", dir, "--image", image, "echo", marker+"-config")
		doc := result(t, res)
		if res.exit != 0 {
			t.Fatalf("private image run with --docker-config failed (exit %d): %s", res.exit, tg.redact(res.problem()))
		}
		if !strings.Contains(str(doc, "log"), marker+"-config") {
			t.Fatalf("private image run = %s", compact(doc))
		}
	})
}

// TestRunsFreePlan is a Free customer trying `gregale run`: an image run is
// refused with 402 jobs_not_allowed and an upgrade link before anything is
// created, a plain code run works, and a run that names hosts is refused
// (ADR-20261224120000). It runs only on a Free account (the free-plan-journeys
// workflow's fixture) and skips on any other plan.
func TestRunsFreePlan(t *testing.T) {
	tg := needs(t, tierFull, true)
	if plan := str(object(t, tg.ok(t, time.Minute, "whoami").stdout), "plan"); plan != "free" {
		t.Skipf("the account is on %s; this journey needs a Free account", plan)
	}
	s := newStory(t)

	s.check("image_run_refused", func(t *testing.T) {
		res := tg.run(t, 5*time.Minute, "run", "--image", runsImage, "echo", "e2ej-free-"+tg.runID)
		if res.exit == 0 {
			t.Fatalf("an image run started on Free: %s", tail(string(res.stdout), 500))
		}
		if res.problemCode() != "jobs_not_allowed" {
			t.Fatalf("image run on Free = %s, want jobs_not_allowed", tg.redact(res.problem()))
		}
		if !strings.Contains(string(res.stderr), "/plans") {
			t.Errorf("the refusal has no link to the plans page: %s", tg.redact(res.problem()))
		}
	})

	source := "export default () => 6 * 7"
	s.step("plain_code_run", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "runs", "capabilities").stdout)
		if str(doc, "plan_entitled") != "true" {
			t.Skip("code runs are not open to Free on this target yet (faas_code_runs_free)")
		}
		if str(doc, "extended_admissions") == "true" {
			t.Errorf("Free is offered run extensions: %s", compact(doc))
		}
		run := object(t, tg.ok(t, 3*time.Minute, "run", "--runtime", "node24", "--source", source, "--wait").stdout)
		if str(run, "status") != "succeeded" || str(run, "result") != "42" {
			t.Fatalf("a plain run on Free = %s", compact(run))
		}
	})

	s.check("named_hosts_refused", func(t *testing.T) {
		if str(object(t, tg.ok(t, time.Minute, "runs", "capabilities").stdout), "plan_entitled") != "true" {
			t.Skip("code runs are not open to Free on this target yet (faas_code_runs_free)")
		}
		res := tg.run(t, 3*time.Minute, "run", "--runtime", "node24", "--source", source, "--allow-host", "example.com", "--wait")
		// 501 while the network switch is off, 403 for the plan once it is on.
		if code := res.problemCode(); res.exit == 0 || code != "executions_not_allowed" && code != "not_implemented" {
			t.Fatalf("a Free run that names a host = exit %d %s, want a refusal", res.exit, tg.redact(res.problem()))
		}
	})
}
