package journeys

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSecretScopedRestart checks that `env set --restart` in one project
// environment restarts only that environment (ADR-20261128195037, PR #8586):
//   - with nothing running in the environment (one no deployment serves),
//     the receipt says so and no restart is requested;
//   - with the environment serving, its instance is replaced and
//     production's instances keep running.
//
// The second environment is a branch of production, so it skips while the
// target has environment branches off.
func TestSecretScopedRestart(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "environment-branches")
	project := tg.slug("scoperst")
	const branch = "journey"
	// idleScope is a project environment name no deployment serves.
	const idleScope = "e2e-idle"
	switch res := tg.runWithEnv(t, branchesCLI, time.Minute, "environment", "branch", project, "--list"); {
	case res.problemCode() == "environment_branch_unavailable" || branchesHidden(res):
		t.Skip("environment branches are off on this target")
	case res.exit != 0 && res.problemCode() == "":
		t.Skipf("this CLI cannot branch environments: %s", tg.redact(tail(res.problem(), 300)))
	}
	web := tg.app(t, "srweb")
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		tg.runWithEnv(t, branchesCLI, 2*time.Minute, "environment", "delete", project, branch, "--yes")
		res := tg.run(t, 2*time.Minute, "project", "delete", project, "--yes")
		if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete project %s (%s)", project, res.problem())
		}
	})
	production := tg.appURL(web)
	var branchURL string
	var prodIDs map[string]bool
	s := newStory(t)

	s.step("deploy_project", func(t *testing.T) {
		dir := shopServices(t)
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
		tg.ok(t, time.Minute, "app", web, "--no-require-authn")
		eventually(t, "production serves", 3*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(production + "/")
			return r.status == 200 && strings.Contains(string(r.body), `"service":"web"`), r.String()
		})
		eventually(t, "production has a live instance", time.Minute, 2*time.Second, func() (bool, string) {
			prodIDs = liveInstanceIDs(t, tg, web)
			return len(prodIDs) > 0, fmt.Sprintf("%d live instance(s)", len(prodIDs))
		})
	})

	s.check("not_running_reports_no_restart", func(t *testing.T) {
		// No deployment serves this environment, so nothing of it runs:
		// the value is saved and its first wake boots with it. (A branch
		// is no good here: Gregale starts one instance of each workload
		// once the branch's data is ready, docs/environment-branches.md.)
		doc := object(t, tg.ok(t, 5*time.Minute, "env", "set", "--app", web, "--scope", idleScope,
			"E2E_SCOPED="+randomHex(t, 16), "--restart").stdout)
		if b, _ := field(doc, "restart_requested").(bool); b || str(doc, "wake_id") != "" {
			t.Fatalf("env set --restart with nothing running in %s = %s; want no restart requested", idleScope, compact(doc))
		}
		if !strings.Contains(compact(doc), "Nothing is running") {
			t.Errorf("receipt = %s; want the nothing-running note", compact(doc))
		}
		if gone := missing(prodIDs, liveInstanceIDs(t, tg, web)); len(gone) > 0 {
			t.Errorf("production instances %v stopped after a %s-only change", gone, idleScope)
		}
	})

	s.step("branch_production", func(t *testing.T) {
		res := tg.runWithEnv(t, branchesCLI, 2*time.Minute, "environment", "branch", project, branch, "--from", "production", "--ttl", "1h")
		if branchesHidden(res) {
			t.Skip("environment branches are hidden for this account")
		}
		if res.exit != 0 {
			t.Fatalf("branch failed (exit %d): %s", res.exit, tg.redact(res.problem()))
		}
		workloads := asSlice(field(object(t, res.stdout), "branch.workloads"))
		if len(workloads) != 1 {
			t.Fatalf("branch workloads = %s; want one", tg.redact(tail(string(res.stdout), 600)))
		}
		branchURL = strings.TrimSuffix(str(workloads[0], "url"), "/")
	})

	s.step("branch_serves", func(t *testing.T) {
		eventually(t, "the branch serves", 3*time.Minute, 2*time.Second, func() (bool, string) {
			r := get(branchURL + "/")
			return r.status == 200 && strings.Contains(string(r.body), `"service":"web"`), r.String()
		})
	})

	s.check("restart_replaces_only_the_branch", func(t *testing.T) {
		// Keep production warm so an idle park cannot pass for a restart.
		if r := get(production + "/"); r.status != 200 {
			t.Fatalf("production before the restart = %s", r.String())
		}
		before := liveInstanceIDs(t, tg, web)
		var branchIDs []string
		for id := range before {
			if !prodIDs[id] {
				branchIDs = append(branchIDs, id)
			}
		}
		if len(branchIDs) == 0 {
			t.Fatalf("no branch instance among %v (production %v)", keys(before), keys(prodIDs))
		}
		doc := object(t, tg.ok(t, 5*time.Minute, "env", "set", "--app", web, "--scope", branch,
			"E2E_SCOPED="+randomHex(t, 16), "--restart").stdout)
		wake := str(doc, "wake_id")
		if b, _ := field(doc, "restart_requested").(bool); !b || wake == "" {
			t.Fatalf("env set --restart with %s serving = %s; want a restart with a wake id", branch, compact(doc))
		}
		eventually(t, "the branch instance is replaced", 3*time.Minute, 3*time.Second, func() (bool, string) {
			now := liveInstanceIDs(t, tg, web)
			replaced := len(missing(map[string]bool{branchIDs[0]: true}, now)) == 1
			return replaced && liveWake(t, tg, web, wake), fmt.Sprintf("live %v, old branch %v, wake %s", keys(now), branchIDs, wake)
		})
		if gone := missing(prodIDs, liveInstanceIDs(t, tg, web)); len(gone) > 0 {
			t.Errorf("production instances %v were replaced by a %s-only restart", gone, branch)
		}
		if r := get(production + "/"); r.status != 200 {
			t.Errorf("production after the branch restart = %s", r.String())
		}
	})
}

// liveInstanceIDs lists the ids of an app's live instances.
func liveInstanceIDs(t *testing.T, tg *target, slug string) map[string]bool {
	t.Helper()
	ids := map[string]bool{}
	for _, row := range objects(t, tg.ok(t, time.Minute, "app", "instances", slug).stdout) {
		if instanceLive(row) {
			ids[str(row, "id")] = true
		}
	}
	return ids
}

// liveWake reports whether a live instance carries wake.
func liveWake(t *testing.T, tg *target, slug, wake string) bool {
	t.Helper()
	for _, row := range objects(t, tg.ok(t, time.Minute, "app", "instances", slug).stdout) {
		if instanceLive(row) && str(row, "wake_id") == wake {
			return true
		}
	}
	return false
}

func instanceLive(row map[string]any) bool {
	state := strings.ToLower(str(row, "state") + str(row, "status"))
	return state == "" || strings.Contains(state, "running") || strings.Contains(state, "waking") ||
		strings.Contains(state, "cold_booting") || strings.Contains(state, "ready")
}

// missing lists the ids of want that are not in have.
func missing(want, have map[string]bool) []string {
	var out []string
	for id := range want {
		if !have[id] {
			out = append(out, id)
		}
	}
	return out
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
