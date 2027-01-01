package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCDPlatformOrchestratesControlComputeAndFleetGate(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "cd-platform.yml"))
	if err != nil {
		t.Fatalf("read cd-platform workflow: %v", err)
	}
	workflow := string(body)
	control := strings.Index(workflow, "uses: ./.github/workflows/cd-controlplane.yml")
	prepare := strings.Index(workflow, "rollout_phase: prepare")
	activate := strings.Index(workflow, "rollout_phase: ${{ inputs.compute_rollout_mode == 'full' && 'full' || 'activate' }}")
	computeNeedsControl := strings.Index(workflow, "needs: [control, plan]")
	verify := strings.Index(workflow, "name: Report fleet release convergence")
	gate := strings.Index(workflow, "compute-nodes release-status --desired-release")
	if control < 0 || prepare < 0 || activate < 0 || computeNeedsControl < 0 || verify < 0 || gate < 0 {
		t.Fatalf("platform workflow is incomplete: control=%d prepare=%d activate=%d needs=%d verify=%d gate=%d", control, prepare, activate, computeNeedsControl, verify, gate)
	}
	if !(control < computeNeedsControl && computeNeedsControl < prepare && prepare < activate && activate < verify && verify < gate) {
		t.Fatalf("platform rollout stages are out of order: control=%d needs=%d prepare=%d activate=%d verify=%d gate=%d", control, computeNeedsControl, prepare, activate, verify, gate)
	}
	if !strings.Contains(workflow, "--timeout '${gate_timeout}'") || !strings.Contains(workflow, "--break-glass-db -json") {
		t.Fatal("platform workflow must execute the bounded, machine-readable active-node release gate")
	}
	if strings.Contains(workflow, "--property=EnvironmentFile=/etc/faas/compute-db.env") {
		t.Fatal("control-plane release gate must let gregalectl fall back to sealed.env when compute-db.env is absent")
	}
}

func TestCDPlatformRollsEveryDeclaredComputeTarget(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "cd-platform.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(body)
	for _, required := range []string{
		"compute_targets:",
		"name: Validate compute rollout targets",
		"batch_prepare:",
		"name: Prepare compute fleet in parallel",
		"compute_targets: ${{ needs.plan.outputs.targets }}",
		"name: Prepare compute (${{ matrix.target.node || matrix.target.claim_file }})",
		"target: ${{ fromJSON(needs.plan.outputs.targets) }}",
		"fail-fast: true",
		"max-parallel: 1",
		"rollout_phase: prepare",
		"rollout_phase: ${{ inputs.compute_rollout_mode == 'full' && 'full' || 'activate' }}",
		"needs: [control, compute-prepare, compute-prepare-compat, plan]",
		"node: ${{ matrix.target.node }}",
		"ssh_host: ${{ matrix.target.ssh_host }}",
		"needs: [control, compute-prepare, compute-prepare-compat, compute, database, plan]",
	} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("platform workflow is missing fleet-matrix contract %q", required)
		}
	}
	// Two nodes that stage the same new runtime base at once supersede each
	// other's publication, and one of the two prepares fails (rc.314, rc.373).
	if got := strings.Count(workflow, "fail-fast: true\n      max-parallel: 1\n"); got != 2 {
		t.Fatalf("serialized compute matrices = %d, want prepare and activation", got)
	}
	if strings.Contains(workflow, "fail-fast: false\n      max-parallel: 1") {
		t.Fatal("serialized production matrix must stop before mutating the next node after a failure")
	}
	if strings.Contains(workflow, "node: ${{ inputs.node }}\n      ssh_host: ${{ inputs.ssh_host }}") {
		t.Fatal("compute stage still rolls only the legacy single-node inputs")
	}
}

func TestCDPlatformSupportsSerializedFullRolloutAfterContractChange(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "cd-platform.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(body)
	for _, required := range []string{
		"compute_rollout_mode:",
		"default: phased",
		"inputs.compute_rollout_mode == 'phased' && needs.plan.outputs.batch_prepare == 'true'",
		"inputs.compute_rollout_mode == 'full' || (needs.plan.outputs.batch_prepare == 'true'",
		"inputs.compute_rollout_mode == 'full' && 'full' || 'activate'",
		`"$selected_prepare_result" == "success" || "$COMPUTE_ROLLOUT_MODE" == "full"`,
	} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("platform workflow is missing full-rollout fallback contract %q", required)
		}
	}
}

func TestCDPlatformAllowsSerializedFullRolloutWithNodeScopedPKI(t *testing.T) {
	platformBody, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "cd-platform.yml"))
	if err != nil {
		t.Fatal(err)
	}
	platform := string(platformBody)
	if strings.Contains(platform, `"$COMPUTE_PKI_SOURCE" == "live-node" && "$COMPUTE_ROLLOUT_MODE" != "phased"`) {
		t.Fatal("stale bootstrap contracts require full convergence with each existing node's PKI")
	}
	for _, required := range []string{
		`if [[ "$COMPUTE_PKI_SOURCE" == "live-node" ]]; then`,
		"live-node PKI requires existing legacy targets with explicit node and SSH host",
		"max-parallel: 1",
		"inputs.compute_rollout_mode == 'full' && 'full' || 'activate'",
	} {
		if !strings.Contains(platform, required) {
			t.Errorf("full rollout lost a node-scoped PKI or serialization guard: %q", required)
		}
	}
	computeBody, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "cd-compute.yml"))
	if err != nil {
		t.Fatal(err)
	}
	compute := string(computeBody)
	for _, required := range []string{
		`[[ "$ROLLOUT_PHASE" == "full" || "$ROLLOUT_PHASE" == "prepare" || "$ROLLOUT_PHASE" == "activate" ]]`,
		`[[ -z "$COMPUTE_TARGETS" && -z "$CLAIM_FILE" && -z "$FLEET_BUNDLE_URL" ]]`,
		`[[ "$SSH_HOST_KEY_SHA256" =~ ^SHA256:[A-Za-z0-9+/]{43}$ ]]`,
	} {
		if !strings.Contains(compute, required) {
			t.Errorf("full rollout lost an existing-host PKI guard: %q", required)
		}
	}
}

func TestCDPlatformSerializesProductionAcrossReleaseTags(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "cd-platform.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(body)
	// One lock per fleet: deploy_environment=production keeps the historical
	// production-platform-rollout key, and no release tag appears in it.
	if !strings.Contains(workflow, "group: ${{ inputs.deploy_environment }}-platform-rollout") || !strings.Contains(workflow, "cancel-in-progress: false") {
		t.Fatal("platform workflow must serialize every rollout of a fleet without cancelling an active deployment")
	}
	if strings.Contains(workflow, "group: cd-platform-${{ inputs.release_tag }}") {
		t.Fatal("platform rollout lock must not allow different release tags to overlap")
	}
}

// This pins the incident from #2348: a successful control-plane stage followed
// by a failed compute stage still runs the observer, records desired/observed
// node releases, and leaves the top-level workflow failed.
func TestCDPlatformControlSuccessThenComputeFailureIsVisible(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "cd-platform.yml"))
	if err != nil {
		t.Fatalf("read cd-platform workflow: %v", err)
	}
	workflow := string(body)
	for _, required := range []string{
		"if: always()",
		"needs: [control, compute-prepare, compute-prepare-compat, compute, database, plan]",
		"PLAN_RESULT: ${{ needs.plan.result }}",
		"CONTROL_RESULT: ${{ needs.control.result }}",
		"COMPUTE_PREPARE_RESULT: ${{ needs.compute-prepare.result }}",
		"COMPUTE_PREPARE_COMPAT_RESULT: ${{ needs.compute-prepare-compat.result }}",
		"COMPUTE_RESULT: ${{ needs.compute.result }}",
		"COMPUTE_ROLLOUT_MODE: ${{ inputs.compute_rollout_mode }}",
		`if [[ "$CONTROL_RESULT" == "success" || ( "$SKIP_CONTROL_STAGE" == "true" && "$CONTROL_RESULT" == "skipped" ) ]]; then control_ok=true; fi`,
		`if [[ "$PLAN_RESULT" != "success" || "$control_ok" != "true" || "$prepare_ok" != "true" || "$COMPUTE_RESULT" != "success" ]]; then`,
		`if [[ "$PLAN_RESULT" != "success" || "$control_ok" != "true" || "$prepare_ok" != "true" || "$COMPUTE_RESULT" != "success" || "$DATABASE_RESULT" != "success" || "$gate_exit" -ne 0 ]]; then`,
		"active-node-gate=${gate_exit}",
	} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("platform workflow does not preserve compute-stage failure visibility; missing %q", required)
		}
	}
	if got := strings.Count(workflow, "gate_timeout=0"); got != 1 {
		t.Fatalf("failed stage must select exactly one immediate observation path; got %d", got)
	}
}

func TestCDPlatformRequiresPublicReadinessAndProductionDeployments(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "cd-platform.yml"))
	if err != nil {
		t.Fatal(err)
	}
	workflow := string(body)
	releaseGate := strings.Index(workflow, "compute-nodes release-status --desired-release")
	originReadiness := strings.Index(workflow, "http://127.0.0.1:9092/${endpoint}")
	publicReadiness := strings.Index(workflow, "https://api.gregale.dev/v1/status?rollout_probe=")
	metricsGate := strings.Index(workflow, "Verify full-fleet metrics and metering convergence")
	deployGate := strings.Index(workflow, "production-release-acceptance.sh")
	if releaseGate < 0 || originReadiness < 0 || publicReadiness < 0 || metricsGate < 0 || deployGate < 0 {
		t.Fatalf("production gates missing: release=%d origin=%d public=%d metrics=%d deploy=%d", releaseGate, originReadiness, publicReadiness, metricsGate, deployGate)
	}
	if !(releaseGate < originReadiness && originReadiness < publicReadiness && publicReadiness < metricsGate && metricsGate < deployGate) {
		t.Fatalf("production gates out of order: release=%d origin=%d public=%d metrics=%d deploy=%d", releaseGate, originReadiness, publicReadiness, metricsGate, deployGate)
	}
	for _, required := range []string{"ACTIVE_NODE_COUNT", "healthz readyz", `.data_status == "fresh"`, "RELEASE_SHA='${DESIRED_RELEASE}'"} {
		if !strings.Contains(workflow, required) {
			t.Fatalf("production deployment gate missing %q", required)
		}
	}
	publicGateStart := publicReadiness - 500
	if publicGateStart < 0 {
		publicGateStart = 0
	}
	publicGate := workflow[publicGateStart:metricsGate]
	if !strings.Contains(publicGate, `ssh -i ~/.ssh/deploy_key -o StrictHostKeyChecking=yes "root@${CP_HOST}"`) {
		t.Fatal("public rollout gate must run from the GCP control-plane vantage point")
	}
}

func TestNormalAnsibleConvergenceRemovesLegacyOCIOverrides(t *testing.T) {
	for _, role := range []string{"control_plane_service", "compute_only_service"} {
		body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", role, "tasks", "main.yml"))
		if err != nil {
			t.Fatal(err)
		}
		tasks := string(body)
		for _, required := range []string{"remove legacy OCI E2E storage overrides", "/etc/faas/oci-e2e.env", "/etc/systemd/system/faas-schedd.service.d/99-oci-e2e.conf", "notify: restart faas-schedd"} {
			if !strings.Contains(tasks, required) {
				t.Fatalf("%s role does not remove legacy storage override %q", role, required)
			}
		}
	}
	controlBody, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", "control_plane_service", "tasks", "main.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{
		"/etc/systemd/system/faas-apid.service.d/99-codex-oci-source.conf",
		"/etc/systemd/system/faas-apid.service.d/99-oci-e2e.conf",
		"restart faas-apid",
	} {
		if !strings.Contains(string(controlBody), required) {
			t.Fatalf("control_plane_service role does not remove legacy apid storage override %q", required)
		}
	}
}

func TestCDStageWorkflowsAreReusableByPlatformRollout(t *testing.T) {
	for _, name := range []string{"cd-controlplane.yml", "cd-compute.yml"} {
		body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		workflow := string(body)
		if !strings.Contains(workflow, "  workflow_call:\n") || !strings.Contains(workflow, "      release_tag:\n") {
			t.Fatalf("%s cannot be called by cd-platform", name)
		}
	}
}

func TestDeployVersionSkewDegradesDuringMixedRelease(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", "prometheus", "files", "faas.rules.yml"))
	if err != nil {
		t.Fatalf("read faas rules: %v", err)
	}
	workflow := string(body)
	start := strings.Index(workflow, "- alert: FaasDeployVersionSkew")
	if start < 0 {
		t.Fatal("FaasDeployVersionSkew alert is missing")
	}
	end := strings.Index(workflow[start:], "\n      - alert:")
	if end < 0 {
		t.Fatal("cannot isolate FaasDeployVersionSkew rule")
	}
	rule := workflow[start : start+end]
	if strings.Contains(rule, "\n        for:") {
		t.Fatal("version skew remains hidden behind a hold duration")
	}
	// Full releases must converge to one version; per-unit releases
	// (unit-<commit>) are excluded by design.
	if !strings.Contains(rule, `count(count by (version) ({__name__=~".*_faas_deploy_version", version!~"unit-.+"})) > 1`) {
		t.Fatal("version skew alert no longer detects multiple observed full releases")
	}
}
