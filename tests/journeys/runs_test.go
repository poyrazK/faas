package journeys

import (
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
// `gregale run --runtime`: a Python and a Node run with their output, the
// sandbox has no network, a failing program reports failure, and a detached
// run can be listed, read and cancelled.
func TestDisposableCodeRuns(t *testing.T) {
	tg := needs(t, tierFull, true)
	marker := "e2ej-run-" + tg.runID
	s := newStory(t)
	maxTimeoutMS := "5000" // the standard class's plan ceiling, from capabilities

	s.step("code_runs_enabled", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "runs", "capabilities").stdout)
		if str(doc, "plan_entitled") != "true" {
			t.Skipf("the account's %s plan does not include runs", str(doc, "plan"))
		}
		if str(doc, "admission_available") != "true" {
			t.Fatalf("code runs are not available on this target (control_plane_enabled=%s, reasons=%s)",
				str(doc, "control_plane_enabled"), compact(field(doc, "unavailable_reasons")))
		}
		for _, c := range asList(field(doc, "execution_classes")) {
			if str(c, "execution_class") == "standard" && str(c, "max_timeout_ms") != "" {
				maxTimeoutMS = str(c, "max_timeout_ms")
			}
		}
	})

	s.step("python_run", func(t *testing.T) {
		src := "import sys\nprint('" + marker + "-py', sys.version_info[0])\n"
		res := tg.ok(t, 3*time.Minute, "run", "--runtime", "python313", "--source", src, "--wait")
		doc := object(t, res.stdout)
		if str(doc, "status") != "succeeded" || !strings.Contains(str(doc, "stdout"), marker+"-py 3") {
			t.Fatalf("python run = %s", compact(doc))
		}
	})

	s.check("node_run", func(t *testing.T) {
		src := "console.log('" + marker + "-node', process.versions.node.split('.')[0])\n"
		res := tg.ok(t, 3*time.Minute, "run", "--runtime", "node22", "--source", src, "--wait")
		doc := object(t, res.stdout)
		if str(doc, "status") != "succeeded" || !strings.Contains(str(doc, "stdout"), marker+"-node 22") {
			t.Fatalf("node run = %s", compact(doc))
		}
	})

	s.check("no_network", func(t *testing.T) {
		// ADR-171: runs are networkless. Any outbound connection must fail.
		src := "import socket\n" +
			"try:\n" +
			"    socket.create_connection(('1.1.1.1', 443), timeout=3)\n" +
			"    print('NETWORK_REACHED')\n" +
			"except OSError as e:\n" +
			"    print('network-blocked', type(e).__name__)\n"
		doc := object(t, tg.ok(t, 3*time.Minute, "run", "--runtime", "python313", "--source", src, "--wait").stdout)
		out := str(doc, "stdout")
		if str(doc, "status") != "succeeded" || strings.Contains(out, "NETWORK_REACHED") || !strings.Contains(out, "network-blocked") {
			t.Fatalf("network probe = %s", compact(doc))
		}
	})

	s.check("failing_program", func(t *testing.T) {
		src := "import sys\nprint('" + marker + "-fail')\nsys.exit(3)\n"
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
		src := "print('" + marker + "-detached')\n"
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
		src := "import time\ntime.sleep(600)\n"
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
