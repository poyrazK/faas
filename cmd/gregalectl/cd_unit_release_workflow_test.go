package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Per-unit control-plane releases (docs/adr/1650-per-unit-control-plane-releases.md).

// jobBlock returns a top-level job's text, up to the next top-level job.
func jobBlock(t *testing.T, workflow, job string) string {
	t.Helper()
	start := strings.Index(workflow, "\n  "+job+":\n")
	if start < 0 {
		t.Fatalf("job %q not found", job)
	}
	rest := workflow[start+1:]
	lines := strings.Split(rest, "\n")
	end := len(rest)
	offset := len(lines[0]) + 1
	for _, line := range lines[1:] {
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && strings.HasSuffix(line, ":") {
			end = offset
			break
		}
		offset += len(line) + 1
	}
	return rest[:end]
}

// orderedIn fails unless the needles occur in text in order, each after the
// previous one.
func orderedIn(t *testing.T, where, text string, needles ...string) {
	t.Helper()
	from := 0
	for _, needle := range needles {
		at := strings.Index(text[from:], needle)
		if at < 0 {
			if strings.Contains(text, needle) {
				t.Fatalf("%s runs %q out of order", where, needle)
			}
			t.Fatalf("%s is missing %q", where, needle)
		}
		from += at + len(needle)
	}
}

// TestUnitReleaseIsSignedOnlyByMainAndVerifiedBeforeUse: the unit lanes
// install binaries as root on the control plane and compute nodes. They must
// come from release-units.yml on main, match the signed manifest file by
// file, and be verified, by the workflow's own copy of the verifier, before
// the release commit is checked out or anything reaches a host.
func TestUnitReleaseIsSignedOnlyByMainAndVerifiedBeforeUse(t *testing.T) {
	release := readWorkflow(t, "release-units.yml")
	for _, required := range []string{
		"cosign sign-blob --yes",
		`--certificate-identity "https://github.com/${GITHUB_REPOSITORY}/.github/workflows/release-units.yml@refs/heads/main"`,
		// Head's selection rules, copied before a prefix release moves the
		// checkout (docs/adr/20261122170000-continuous-unit-lane.md).
		`cp -R scripts/ci "$tools"`,
		`python3 "$tools/affected_units.py" --base "$BASE" --head HEAD --output`,
		`python3 "$tools/affected_units.py" --base "$BASE" --head "$target" --code`,
		"scripts/build-unit-release.sh",
		"if: steps.detect.outputs.eligible == 'true'",
	} {
		if !strings.Contains(release, required) {
			t.Errorf("release-units.yml is missing %q", required)
		}
	}
	if strings.Contains(release, "cancel-in-progress: true") && !strings.Contains(jobBlock(t, release, "build"), "cancel-in-progress: true") {
		t.Error("only the build job may cancel in progress; a started deploy must finish")
	}

	verifier := readRepoFile(t, "scripts", "ci", "verify_unit_release.sh")
	if !strings.Contains(verifier, `identity="${UNIT_RELEASE_IDENTITY:-https://github.com/poyrazK/faas/.github/workflows/release-units.yml@refs/heads/main}"`) {
		t.Error("verify_unit_release.sh must accept only release-units.yml on main")
	}
	orderedIn(t, "verify_unit_release.sh", verifier,
		"sha256sum -c --quiet SHA256SUMS",
		`--certificate-identity "$identity"`,
		`cmp "$manifest" "$dir/units-manifest.json"`,
		`(cd "$dir/unpacked" && sha256sum -c --quiet -)`,
		`-ne "$(jq '.units | length' "$manifest")"`,
	)

	for _, job := range []struct{ file, name string }{
		{"cd-controlplane.yml", "deploy-units"},
		{"cd-edge-units.yml", "plan"},
		{"cd-edge-node.yml", "deploy"},
	} {
		block := jobBlock(t, readWorkflow(t, job.file), job.name)
		orderedIn(t, job.file+" "+job.name, block,
			"sparse-checkout: scripts/ci/verify_unit_release.sh",
			"workflow-src/scripts/ci/verify_unit_release.sh",
			"ref: ${{ steps.verify.outputs.git_sha }}",
			"scripts/ci/unit_deploy.sh state",
		)
	}
}

// TestUnitLaneRestartsOnlyPlannedServicesOverTheExpectedRelease: the host
// step must compare-and-swap against the release the plan was made over,
// restart only planned services, gate each one, and roll back on a failed
// gate.
func TestUnitLaneRestartsOnlyPlannedServicesOverTheExpectedRelease(t *testing.T) {
	helper := readRepoFile(t, "scripts", "ci", "unit_deploy.sh")
	orderedIn(t, "unit_deploy.sh activation script", helper,
		"deployctl unit-overlay --release-id ${release_id} --expect-current ${expect}",
		"deployctl deploy --only '${only}' --expect-current ${expect} ${release_id}",
		"ROLLOUT_ACTIVATION_MARKER",
		"unit-release-verify.sh ${release_dir}${specs}",
		`deployctl rollback --only '${only}' $(rollback_flags "$plan")`,
	)
	ordinaryActivation := renderUnitActivationForContract(t, false)
	for _, forbidden := range []string{"migrate", "converge-control-plane", "kgv rotate", "fleet-seal"} {
		checked := helper
		if forbidden == "migrate" {
			// ADR-20261018084150 permits a signed expand-only data step.
			// An ordinary unit plan must still generate no migration step.
			checked = ordinaryActivation
		}
		if strings.Contains(checked, forbidden) {
			t.Errorf("ordinary unit activation must leave %q to the full lane", forbidden)
		}
	}
	// ADR-20261018084150 permits only verified, lane-eligible migrations
	// before activation.
	verifier := readRepoFile(t, "scripts", "ci", "verify_unit_release.sh")
	orderedIn(t, "signed migration eligibility", verifier,
		"cosign verify-blob",
		`cmp "$manifest" "$dir/units-manifest.json"`,
		`if jq -e '(.data.migrations // []) | length > 0' "$manifest"`,
		`.data.eligible == true`,
		`all(.data.migrations[]; .eligible == true)`,
		`(.tools.migrate.sha256 | type == "string")`,
		"exit 1",
		`(cd "$dir/unpacked" && sha256sum -c --quiet -)`,
	)
	orderedIn(t, "planned migration staging", helper,
		`if jq -e '.replace["bin/migrate"]' "$plan" >/dev/null; then`,
		`install -m 0755 "$units/tools/migrate" "$local_stage/bin/migrate"`,
		"fi",
	)
	dataActivation := renderUnitActivationForContract(t, true)
	orderedIn(t, "planned data step before activation", dataActivation,
		"deployctl unit-overlay --release-id",
		"bin/migrate=/var/tmp/gregale-units.Contract1/bin/migrate",
		"deployctl deploy --only 'apid' --expect-current",
		"unit-release-verify.sh",
		"deployctl rollback --only 'apid'",
	)
}

// Render the actual host script without executing it or contacting a host.
func renderUnitActivationForContract(t *testing.T, dataStep bool) string {
	t.Helper()
	replacements := map[string]string{"bin/apid": "bin/apid", "bin/deployctl": "bin/deployctl"}
	if dataStep {
		replacements["bin/migrate"] = "bin/migrate"
	}
	plan := map[string]any{
		"action": "deploy", "release_id": strings.Repeat("a", 40),
		"expect_current": strings.Repeat("b", 40), "commit": strings.Repeat("c", 40),
		"only": []string{"apid"}, "replace": replacements,
		"verify": []string{"apid=http://127.0.0.1:9101/readyz"},
	}
	dir := t.TempDir()
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	planPath, scriptPath := filepath.Join(dir, "plan.json"), filepath.Join(dir, "activate.sh")
	if err := os.WriteFile(planPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join("..", "..", "scripts", "ci", "unit_deploy.sh"), "script", planPath, "/var/tmp/gregale-units.Contract1", scriptPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("render unit activation: %v: %s", err, output)
	}
	result, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(result)
}

// TestUnitLaneMigratesOnlyThroughDeployctl: the data step
// (docs/adr/20261018084150-unit-lane-expand-migrations.md) stages the signed
// release's tools/migrate as the overlay's bin/migrate, only when the plan
// replaces it, and leaves running it to `deployctl deploy`, which migrates
// before it activates or restarts anything (pkg/deploycontroller:
// TestDeployActivatesVerifiedRelease, TestDeployStopsBeforeActivationWhenMigrationFails).
// The helper itself never runs a migration or reaches the database: there is
// no second migration runner.
func TestUnitLaneMigratesOnlyThroughDeployctl(t *testing.T) {
	helper := readRepoFile(t, "scripts", "ci", "unit_deploy.sh")
	var migrateLines []string
	for _, line := range strings.Split(helper, "\n") {
		code := strings.TrimSpace(line)
		if strings.HasPrefix(code, "#") {
			continue
		}
		for _, forbidden := range []string{"DATABASE_URL", "goose", "psql", "MigrateUp", "migrate -", "/bin/migrate\" ", "bin/migrate;"} {
			if strings.Contains(code, forbidden) {
				t.Errorf("unit_deploy.sh runs a migration itself (%q): %s", forbidden, code)
			}
		}
		if strings.Contains(code, "migrate") {
			migrateLines = append(migrateLines, code)
		}
	}
	want := []string{
		`if jq -e '.replace["bin/migrate"]' "$plan" >/dev/null; then`,
		`install -m 0755 "$units/tools/migrate" "$local_stage/bin/migrate"`,
	}
	if strings.Join(migrateLines, "\n") != strings.Join(want, "\n") {
		t.Errorf("unit_deploy.sh may only stage tools/migrate as bin/migrate when the plan replaces it; migrate lines:\n%s",
			strings.Join(migrateLines, "\n"))
	}
	// The staged bin/migrate reaches the release only through the overlay,
	// which deployctl deploy activates (migrating first) before any unit
	// is verified or rolled back.
	orderedIn(t, "unit_deploy.sh stage and activation", helper,
		`install -m 0755 "$units/tools/migrate" "$local_stage/bin/migrate"`,
		"deployctl unit-overlay --release-id ${release_id}",
		"deployctl deploy --only '${only}' --expect-current ${expect} ${release_id}",
		"unit-release-verify.sh ${release_dir}${specs}",
	)
	for _, job := range []struct{ file, name string }{
		{"cd-controlplane.yml", "deploy-units"},
		{"cd-edge-node.yml", "deploy"},
	} {
		block := jobBlock(t, readWorkflow(t, job.file), job.name)
		for _, forbidden := range []string{"bin/migrate", "DATABASE_URL", "goose", "migrate -"} {
			if strings.Contains(block, forbidden) {
				t.Errorf("%s %s must leave migrations to deployctl deploy: found %q", job.file, job.name, forbidden)
			}
		}
	}
}

// TestUnitLanesGateEveryHostAndRollBack: a unit deploy is not promoted until
// the SLO gate passes; a breach or an inconclusive gate (exit 1 or 3) puts
// the plan's services back on the previous release and fails the run.
func TestUnitLanesGateEveryHostAndRollBack(t *testing.T) {
	for _, job := range []struct{ file, name, activate string }{
		{"cd-controlplane.yml", "deploy-units", "scripts/ci/observe_remote_rollout.sh"},
		{"cd-edge-node.yml", "deploy", `scripts/ci/unit_deploy.sh run "$activation_script"`},
	} {
		block := jobBlock(t, readWorkflow(t, job.file), job.name)
		// Deploy jobs run the signed deployctl from the unit release and
		// build nothing.
		for _, forbidden := range []string{"actions/setup-go", "go build"} {
			if strings.Contains(block, forbidden) {
				t.Errorf("%s %s must not build: found %q", job.file, job.name, forbidden)
			}
		}
		orderedIn(t, job.file+" "+job.name, block,
			`[[ "$SLO_GATE" == canary || "$SLO_GATE" == follower ]]`,
			"scripts/ci/plan_unit_deploy.py",
			`--previous-release "$`,
			`scripts/ci/unit_deploy.sh stage "$UNIT_PLAN" "$UNITS_DIR" "$UNITS_DIR/tools/deployctl"`,
			"scripts/ci/unit_deploy.sh script",
			`echo "DEPLOYED_AT=$(scripts/ci/unit_deploy.sh now)"`,
			job.activate,
			`scripts/ci/unit_deploy.sh gate "$UNIT_PLAN" "$DEPLOYED_AT" "$SLO_GATE" || status=$?`,
			`scripts/ci/unit_deploy.sh rollback "$UNIT_PLAN" "$REMOTE_STAGE"`,
			"back after the SLO gate (exit $status)",
		)
	}
	helper := readRepoFile(t, "scripts", "ci", "unit_deploy.sh")
	for _, required := range []string{
		`PROMETHEUS_URL:-http://127.0.0.1:9095`,
		`python3 "$dir/slo_gate.py" "$@" --deployed-at "$deployed_at" --duration "$duration"`,
		`--max-hold "$max_hold"`,
		`'.gates[$k].duration'`,
		"1) worst=1 ;;",
		`*) [[ "$worst" == 1 ]] || worst=3 ;;`,
	} {
		if !strings.Contains(helper, required) {
			t.Errorf("unit_deploy.sh gate is missing %q", required)
		}
	}
}

// TestEdgeLaneFollowsTheControlPlaneOneHostAtATime: the edge lane deploys
// only after the control-plane lane of the same unit release is on the
// control plane (deploy order), canary first, one host at a time, stopping
// at the first failure, never alongside a full compute rollout of the node.
// A release that carries nothing for the control plane skips that lane (its
// plan could only be "none"), and the edge lane still needs the preflight's
// go and a lane that did not fail.
func TestEdgeLaneFollowsTheControlPlaneOneHostAtATime(t *testing.T) {
	release := readWorkflow(t, "release-units.yml")
	edgeCall := jobBlock(t, release, "deploy-edge")
	for _, required := range []string{
		"needs: [build, preflight, deploy]",
		"!cancelled() && needs.build.outputs.edge == 'true' && needs.preflight.outputs.go == 'true'",
		"(needs.deploy.result == 'success' || needs.deploy.result == 'skipped')",
		"uses: ./.github/workflows/cd-edge-units.yml",
	} {
		if !strings.Contains(edgeCall, required) {
			t.Errorf("release-units deploy-edge is missing %q", required)
		}
	}
	cp := jobBlock(t, release, "deploy")
	for _, required := range []string{"units_lane: control-plane", "needs.build.outputs.control_plane == 'true'"} {
		if !strings.Contains(cp, required) {
			t.Errorf("release-units deploy is missing %q", required)
		}
	}

	edge := readWorkflow(t, "cd-edge-units.yml")
	orderedIn(t, "cd-edge-units plan", jobBlock(t, edge, "plan"),
		"--lane control-plane --host-role control-plane",
		`if [[ "$action" == deploy ]]; then`,
		"deploy order: the control-plane lane of this unit release",
		"scripts/ci/plan_edge_rollout.py",
		`--canary "${EDGE_CANARY:-}"`,
	)
	if !strings.Contains(edge, "EDGE_CANARY: ${{ inputs.edge_canary || vars.UNIT_RELEASE_EDGE_CANARY }}") {
		t.Error("the edge canary must be configurable by input or environment variable")
	}
	node := readWorkflow(t, "cd-edge-node.yml")
	for _, required := range []string{
		"group: cd-compute-${{ inputs.deploy_environment }}-${{ fromJSON(inputs.target).node }}",
		"--lane edge --host-role compute-only",
		`[[ "$fingerprint" != "$SSH_HOST_KEY_SHA256" ]]`,
		"the edge lane stops",
	} {
		if !strings.Contains(node, required) {
			t.Errorf("cd-edge-node is missing %q", required)
		}
	}
	for _, file := range []string{"cd-edge-units.yml", "cd-edge-node.yml"} {
		if strings.Contains(readWorkflow(t, file), "StrictHostKeyChecking=no") {
			t.Errorf("%s must never disable host-key checking", file)
		}
	}
}

// TestEdgeLaneRunsCanaryFirstWithTheFullGate: the canary node deploys first
// with the full gate; the control plane's gateway and every later node
// follow with the short gate, the control plane only after the canary
// succeeded, the followers one at a time after both, stopping at the first
// failure. A failed follower rolls itself back (cd-edge-node.yml's gate).
func TestEdgeLaneRunsCanaryFirstWithTheFullGate(t *testing.T) {
	edge := readWorkflow(t, "cd-edge-units.yml")
	canary := jobBlock(t, edge, "canary-node")
	for _, required := range []string{
		"needs: [plan]",
		"uses: ./.github/workflows/cd-edge-node.yml",
		"target: ${{ needs.plan.outputs.canary }}",
		"slo_gate: canary",
	} {
		if !strings.Contains(canary, required) {
			t.Errorf("canary-node is missing %q", required)
		}
	}
	cp := jobBlock(t, edge, "control-plane")
	for _, required := range []string{
		"needs: [plan, canary-node]",
		"needs.canary-node.result == 'success' || needs.canary-node.result == 'skipped'",
		"uses: ./.github/workflows/cd-controlplane.yml",
		"units_lane: edge",
		"slo_gate: ${{ needs.plan.outputs.control_plane_gate }}",
	} {
		if !strings.Contains(cp, required) {
			t.Errorf("control-plane is missing %q", required)
		}
	}
	followers := jobBlock(t, edge, "nodes")
	for _, required := range []string{
		"needs: [plan, canary-node, control-plane]",
		"needs.canary-node.result == 'success' || needs.canary-node.result == 'skipped'",
		"needs.control-plane.result == 'success' || needs.control-plane.result == 'skipped'",
		"max-parallel: 1",
		"fail-fast: true",
		"target: ${{ fromJSON(needs.plan.outputs.followers || '[]') }}",
		"uses: ./.github/workflows/cd-edge-node.yml",
		"slo_gate: follower",
	} {
		if !strings.Contains(followers, required) {
			t.Errorf("nodes is missing %q", required)
		}
	}
	// A follower failing its gate rolls itself back and fails the job, which
	// fail-fast turns into the end of the lane.
	orderedIn(t, "cd-edge-node deploy", jobBlock(t, readWorkflow(t, "cd-edge-node.yml"), "deploy"),
		`scripts/ci/unit_deploy.sh gate "$UNIT_PLAN" "$DEPLOYED_AT" "$SLO_GATE" || status=$?`,
		`scripts/ci/unit_deploy.sh rollback "$UNIT_PLAN" "$REMOTE_STAGE"`,
		"the edge lane stops",
		"exit 1",
	)
	// The control-plane lane's single host is its canary.
	if !strings.Contains(readWorkflow(t, "cd-controlplane.yml"), "        default: canary\n") {
		t.Error("cd-controlplane.yml must default to the canary gate")
	}
}

// TestFullAndUnitLanesAreExclusive: exactly one lane runs for a dispatch,
// and each refuses the other's input instead of silently doing nothing.
func TestFullAndUnitLanesAreExclusive(t *testing.T) {
	workflow := readWorkflow(t, "cd-controlplane.yml")
	full := jobBlock(t, workflow, "deploy")
	units := jobBlock(t, workflow, "deploy-units")
	if !strings.Contains(full, "if: github.repository == 'poyrazK/faas' && inputs.units_run_id == ''") {
		t.Error("the full lane must not run for a unit release")
	}
	if !strings.Contains(units, "!cancelled() && github.repository == 'poyrazK/faas' && inputs.units_run_id != ''") {
		t.Error("the unit lane must run only for a unit release")
	}
	if !strings.Contains(full, "set release_tag (a full release) or units_run_id (a unit release)") {
		t.Error("the full lane must reject a dispatch without a release tag")
	}
	if !strings.Contains(units, "set either release_tag or units_run_id, not both") {
		t.Error("the unit lane must reject a dispatch that also names a release tag")
	}
	if got := strings.Count(workflow, "      units_run_id:\n"); got != 2 {
		t.Errorf("units_run_id is declared %d times, want workflow_call and workflow_dispatch", got)
	}
}

// TestUnitLanesFetchOnlyMainAndReleaseTags: the planners read main's history
// and the v* tags. `fetch-depth: 0` downloads every branch instead (about
// 4,000, 1.66 GB): on 2026-10-20 the first production unit deploy spent more
// than 13 minutes in that checkout on the control-plane runner, against 15 s
// for main and the tags without file contents.
func TestUnitLanesFetchOnlyMainAndReleaseTags(t *testing.T) {
	for _, wf := range []string{"release-units.yml", "cd-controlplane.yml", "cd-edge-units.yml", "cd-edge-node.yml"} {
		workflow := readWorkflow(t, wf)
		if strings.Contains(workflow, "fetch-depth: 0") {
			t.Errorf("%s checks out every branch (fetch-depth: 0); use filter: blob:none and scripts/ci/fetch_release_history.sh", wf)
		}
		if !strings.Contains(workflow, "scripts/ci/fetch_release_history.sh") {
			t.Errorf("%s does not fetch main's history and the release tags", wf)
		}
	}
	hostConfig := jobBlock(t, readWorkflow(t, "cd-controlplane.yml"), "converge-host-config")
	orderedIn(t, "converge-host-config", hostConfig,
		"filter: blob:none",
		"scripts/ci/fetch_release_history.sh --prefetch-deploy",
		"plan_host_config.py")
	units := jobBlock(t, readWorkflow(t, "cd-controlplane.yml"), "deploy-units")
	orderedIn(t, "deploy-units", units,
		"filter: blob:none",
		"scripts/ci/fetch_release_history.sh",
		"git describe --tags")
}

// TestUnitReleaseBuildReadsTheReleaseBuildCache: unit releases compile with
// the release recipe (linux/amd64, CGO off, -trimpath, the daemon tags),
// which none of the light tier's caches hold: on 2026-10-21 a one-daemon unit
// release spent 194 s comparing code and 72 s building, from scratch. The
// build job reads a release build cache of its own, per base release, and
// never writes one, since saving would sit on the deploy path; the
// warm-build-cache job writes it, with the same paths and key, and nothing
// that deploys waits for it.
func TestUnitReleaseBuildReadsTheReleaseBuildCache(t *testing.T) {
	release := readWorkflow(t, "release-units.yml")
	const key = "key: go-unit-build-${{ runner.os }}-${{ hashFiles('go.mod', 'go.sum') }}-"
	const paths = "~/.cache/go-build\n            ~/go/pkg/mod\n          " + key
	build := jobBlock(t, release, "build")
	orderedIn(t, "release-units build", build,
		"Find the base release",
		"Restore the release build cache",
		paths+"${{ steps.base.outputs.sha }}",
		"Select changed units",
		"Build unit binaries")
	if strings.Count(build, key) != 1 {
		t.Error("release-units build must only restore the release build cache: writing it belongs to warm-build-cache")
	}
	warm := jobBlock(t, release, "warm-build-cache")
	for _, required := range []string{
		"needs: [build]",
		"needs.build.outputs.build_cache_hit != 'true'",
		"continue-on-error: true",
		"python3 scripts/ci/warm_unit_build_cache.py",
		"actions/cache/save",
	} {
		if !strings.Contains(warm, required) {
			t.Errorf("release-units warm-build-cache is missing %q", required)
		}
	}
	if strings.Count(warm, paths+"${{ needs.build.outputs.base_sha }}") != 2 {
		t.Error("warm-build-cache must restore and save the build job's paths under its key")
	}
	for _, job := range []string{"preflight", "deploy", "deploy-edge", "watch"} {
		if strings.Contains(jobBlock(t, release, job), "warm-build-cache") {
			t.Errorf("release-units %s must not wait for the build cache", job)
		}
	}
}

// TestUnitDeployWaitsForAdmission: an automatic unit deploy starts only after
// the preflight found production unfrozen, idle and healthy, and this the
// newest deployable unit release
// (docs/adr/20261020214632-automatic-unit-deploy-safety-rails.md). The
// preflight reads issues (the deploy-freeze switch) and runs, and nothing
// else; the deploy lanes run only on its go.
func TestUnitDeployWaitsForAdmission(t *testing.T) {
	release := readWorkflow(t, "release-units.yml")
	preflight := jobBlock(t, release, "preflight")
	for _, required := range []string{
		"inputs.deploy_environment != '' || ((github.event_name == 'push' || github.event_name == 'schedule') && vars.UNIT_RELEASE_AUTODEPLOY_ENVIRONMENT != '')",
		"issues: read",
		"actions: read",
		"go: ${{ steps.preflight.outputs.go }}",
		// Beside the build (ADR-20261122170000): it waits for this run's
		// build and reads the released commit, which a stalled lane keeps
		// behind main's head, from the build's marker.
		"python3 preflight-src/scripts/ci/deploy_preflight.py --follow-build",
		"--wait 40m --interval 60s --poll 10s",
	} {
		if !strings.Contains(preflight, required) {
			t.Errorf("release-units preflight is missing %q", required)
		}
	}
	for _, forbidden := range []string{
		"issues: write", "contents: write", "actions: write", "id-token: write", "StrictHostKeyChecking=no",
		// A preflight after the build puts its runner pickup, checkout and
		// first round on the deploy's critical path.
		"needs:",
	} {
		if strings.Contains(preflight, forbidden) {
			t.Errorf("release-units preflight must not have %q", forbidden)
		}
	}
	orderedIn(t, "release-units preflight", preflight, "Set up SSH", "COMPUTE_KNOWN_HOSTS",
		// No automatic deploy without the critical smoke checks (ADR-20261122170000 §3a).
		"- name: Require the critical smoke checks for an automatic deploy",
		"if: github.event_name != 'workflow_dispatch'",
		`if [[ -z "$UNIT_SMOKE_API_KEY" || -z "$UNIT_SMOKE_APP" ]]; then`,
		"exit 1",
		"deploy_preflight.py")
	deploy := jobBlock(t, release, "deploy")
	for _, required := range []string{"needs: [build, preflight]", "needs.preflight.outputs.go == 'true'"} {
		if !strings.Contains(deploy, required) {
			t.Errorf("release-units deploy is missing %q", required)
		}
	}
}

// TestUnitDeploysAreWatchedAndPauseAfterARollback: every unit deploy takes
// the post-deploy watch over before it activates a host and returns the host
// to the record when it fails; release-units watches after its lanes, failed
// or not, and only the watch may open a deploy-freeze issue
// (docs/adr/20261020214632-automatic-unit-deploy-safety-rails.md). The deploy
// workflows keep their read-only token: cd-platform calls cd-controlplane and
// grants no issues scope.
func TestUnitDeploysAreWatchedAndPauseAfterARollback(t *testing.T) {
	cp := jobBlock(t, readWorkflow(t, "cd-controlplane.yml"), "deploy-units")
	orderedIn(t, "cd-controlplane deploy-units", cp,
		"Stage the unit release on the control plane",
		`unit_deploy.sh watch-open "$UNIT_PLAN" control-plane`,
		"Activate the unit release",
		// A failed activation gate with the release live rolls it back
		// (2026-11-23: it left apid on the new release).
		`"$activation_script" || status=$?`,
		`if [[ "$(scripts/ci/unit_deploy.sh state | jq -r .current)" == "$release_id" ]]; then`,
		`scripts/ci/unit_deploy.sh rollback "$UNIT_PLAN" "$REMOTE_STAGE"`,
		`exit "$status"`,
		"Hold the units on the SLO gate",
		"if: failure() && steps.watch_open.outcome == 'success'",
		"unit_deploy.sh watch-revert control-plane",
	)
	node := jobBlock(t, readWorkflow(t, "cd-edge-node.yml"), "deploy")
	orderedIn(t, "cd-edge-node deploy", node,
		"Stage the unit release on the node",
		`unit_deploy.sh watch-open "$UNIT_PLAN" "$NODE" "$RUNNER_TEMP/edge-target.json"`,
		"Activate the unit release on the node",
		"Hold the node on the SLO gate",
		"if: failure() && steps.watch_open.outcome == 'success'",
		`unit_deploy.sh watch-revert "$NODE"`,
	)
	for name, block := range map[string]string{"cd-controlplane deploy-units": cp, "cd-edge-node deploy": node} {
		if strings.Contains(block, "issues: write") {
			t.Errorf("%s must not ask for issues: write", name)
		}
	}

	release := readWorkflow(t, "release-units.yml")
	watch := jobBlock(t, release, "watch")
	for _, required := range []string{
		"needs: [preflight, deploy, deploy-edge]",
		"!cancelled() && needs.preflight.outputs.go == 'true'",
		"uses: ./.github/workflows/cd-unit-watch.yml",
		"deploy_results: deploy=${{ needs.deploy.result }},deploy-edge=${{ needs.deploy-edge.result }}",
		"issues: write",
	} {
		if !strings.Contains(watch, required) {
			t.Errorf("release-units watch is missing %q", required)
		}
	}
	for _, job := range []string{"build", "preflight", "deploy", "deploy-edge"} {
		if strings.Contains(jobBlock(t, release, job), "issues: write") {
			t.Errorf("release-units %s must not ask for issues: write", job)
		}
	}

	unitWatch := readWorkflow(t, "cd-unit-watch.yml")
	orderedIn(t, "cd-unit-watch", unitWatch,
		"name: gregale-unit-release",
		"watch-src/scripts/ci/verify_unit_release.sh",
		"COMPUTE_KNOWN_HOSTS",
		`python3 watch-src/scripts/ci/unit_watch.py "${args[@]}"`,
	)
	for _, required := range []string{`--deployctl "$UNITS_DIR/tools/deployctl"`, "--deploy-results", "args+=(--adopt)"} {
		if !strings.Contains(unitWatch, required) {
			t.Errorf("cd-unit-watch is missing %q", required)
		}
	}
	if strings.Contains(unitWatch, "StrictHostKeyChecking=no") {
		t.Error("cd-unit-watch must never disable host-key checking")
	}
}

// TestUnitReleaseBuildIsSupersededOnlyByARunDeployingToTheSamePlace: a
// newer build supersedes an older one, but a push that deploys nothing must
// not cancel a dispatched deploy's build (2026-11-07: #6769's push build
// cancelled the first dispatch, and with autodeploy off nothing deployed).
// The build's concurrency group is keyed by the deploy target exactly as the
// preflight's `if:` decides it.
func TestUnitReleaseBuildIsSupersededOnlyByARunDeployingToTheSamePlace(t *testing.T) {
	release := readWorkflow(t, "release-units.yml")
	build := jobBlock(t, release, "build")
	const group = "group: release-units-build-${{ inputs.deploy_environment || ((github.event_name == 'push' || github.event_name == 'schedule') && vars.UNIT_RELEASE_AUTODEPLOY_ENVIRONMENT) || 'build-only' }}"
	if !strings.Contains(build, group) {
		t.Fatalf("the build job's concurrency group must be keyed by the deploy target; want %q", group)
	}
	if strings.Contains(build, "group: release-units-build\n") {
		t.Error("a single build group lets a build-only push cancel a dispatched deploy")
	}
	if !strings.Contains(release, "inputs.deploy_environment != '' || ((github.event_name == 'push' || github.event_name == 'schedule') && vars.UNIT_RELEASE_AUTODEPLOY_ENVIRONMENT != '')") {
		t.Error("the preflight's deploy condition changed; key the build group the same way")
	}
}

// TestUnitReleaseIsTestedAsShippedAndCapped (ADR-20261122170000 §3a): the
// build tests the exact tree it releases before it builds, with no
// database URL, and a release carries at most BLAST_CAP commits beyond what
// production last took.
func TestUnitReleaseIsTestedAsShippedAndCapped(t *testing.T) {
	build := jobBlock(t, readWorkflow(t, "release-units.yml"), "build")
	orderedIn(t, "release-units build", build,
		`python3 "$tools/last_deployed.py"`,
		"Test the shipped tree",
		`python3 "$RUNNER_TEMP/unit-tools/tested_tree.py" --commit "$RELEASE_SHA"`,
		"Build unit binaries",
		"Sign unit release with GitHub OIDC",
		"name: unit-release-sha-${{ steps.detect.outputs.release_sha }}",
		// The preflight's base check reads the full release it is built over.
		"name: unit-release-base-${{ steps.base.outputs.sha }}")
	for _, required := range []string{
		`BLAST_CAP: "5"`,
		"unset DATABASE_URL SPLIT_DATABASE_URL",
		"export FAAS_SKIP_PG_TESTS=1",
		// Bounded compiler memory on the control plane's build runner: the
		// heavy test packages compile as ci-light compiles them, one at a
		// time, and the step ends before the job does.
		`"-gcflags=github.com/onebox-faas/faas/pkg/apid/apidserver=-dwarf=false -c=1"`,
		`"-gcflags=github.com/onebox-faas/faas/pkg/apid/apidserver_test=-dwarf=false -c=1"`,
		"GOMEMLIMIT: 3GiB",
		"GOMEMLIMIT: 5GiB",
		`timeout -k 30s "$left" go test -p 1 -ldflags=-w -count=1 "$@"`,
		`bounded_test -timeout=10m "${pkgs[@]}"`,
		`bounded_test -timeout=8m -run "$run" "$pkg"`,
	} {
		if !strings.Contains(build, required) {
			t.Errorf("release-units build is missing %q", required)
		}
	}
}

// TestWatchBreachConvergesHostConfigBack (ADR-20261122170000, "Config
// rollback"): a breach that rolled back a release which converged host roles
// converges them back through cd-controlplane, which then deploys nothing
// else and never converges back over its own rollback.
func TestWatchBreachConvergesHostConfigBack(t *testing.T) {
	watch := readWorkflow(t, "cd-unit-watch.yml")
	restore := jobBlock(t, watch, "restore-host-config")
	for _, required := range []string{
		"needs: [watch]",
		"needs.watch.outputs.host_config_rollback_to != ''",
		"uses: ./.github/workflows/cd-controlplane.yml",
		"units_lane: control-plane",
		"host_config_rollback_to: ${{ needs.watch.outputs.host_config_rollback_to }}",
	} {
		if !strings.Contains(restore, required) {
			t.Errorf("cd-unit-watch restore-host-config is missing %q", required)
		}
	}
	if !strings.Contains(jobBlock(t, watch, "watch"), "host_config_rollback_to: ${{ steps.watch.outputs.host_config_rollback_to }}") {
		t.Error("cd-unit-watch watch must expose host_config_rollback_to")
	}
	cp := readWorkflow(t, "cd-controlplane.yml")
	converge := jobBlock(t, cp, "converge-host-config")
	orderedIn(t, "cd-controlplane converge-host-config", converge,
		`--rollback-to "$HOST_CONFIG_ROLLBACK_TO"`,
		`scripts/ci/unit_deploy.sh watch-host-config "$PREVIOUS" "$UNITS_SHA"`,
		`git worktree add --detach "$work/known-good" "$HOST_CONFIG_ROLLBACK_TO"`,
		"if: failure() && env.HOST_CONFIG_STARTED == 'true' && env.HOST_CONFIG_ROLLBACK_TO == ''")
	if !strings.Contains(jobBlock(t, cp, "deploy-units"), "&& inputs.host_config_rollback_to == ''") {
		t.Error("cd-controlplane deploy-units must not run when converging host roles back")
	}
}
