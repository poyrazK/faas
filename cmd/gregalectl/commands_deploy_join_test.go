package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/manifest"
	"github.com/onebox-faas/faas/pkg/pki"
	"github.com/onebox-faas/faas/pkg/releaseinstall"
	"github.com/onebox-faas/faas/pkg/state"
	"gopkg.in/yaml.v3"
)

func TestResolveJoinPrivateAddressesSeedsSkippedPreflightFacts(t *testing.T) {
	m, err := manifest.Load(splitboxJoinManifest(t))
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(_ context.Context, network, host string) ([]net.IP, error) {
		if network != "ip4" {
			t.Fatalf("lookup network = %q, want ip4", network)
		}
		switch host {
		case "fsn-1.gregale.dev":
			return []net.IP{net.ParseIP("10.42.0.1")}, nil
		case "fsn-2.gregale.dev":
			return []net.IP{net.ParseIP("10.42.0.2"), net.ParseIP("10.42.0.2")}, nil
		default:
			return nil, fmt.Errorf("unexpected host %s", host)
		}
	}

	addresses, err := resolveJoinPrivateAddresses(t.Context(), m, lookup)
	if err != nil {
		t.Fatalf("resolveJoinPrivateAddresses: %v", err)
	}
	if got := addresses["fsn-1"]; got != "10.42.0.1" {
		t.Fatalf("fsn-1 address = %q, want 10.42.0.1", got)
	}
	if got := addresses["fsn-2"]; got != "10.42.0.2" {
		t.Fatalf("fsn-2 address = %q, want 10.42.0.2", got)
	}

	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedJoinPrivateAddressFacts(files, addresses)
	for _, file := range files {
		host := strings.TrimSuffix(filepath.Base(file.Path), ".yml")
		address := addresses[host]
		if address == "" {
			continue
		}
		if !strings.Contains(string(file.Body), `faas_private_address: "`+address+`"`) {
			t.Fatalf("%s host vars do not contain resolved private address %s:\n%s", host, address, file.Body)
		}
	}
}

func TestResolveJoinPrivateAddressesRejectsPublicAnswer(t *testing.T) {
	m, err := manifest.Load(splitboxJoinManifest(t))
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(_ context.Context, _, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("203.0.113.10")}, nil
	}
	_, err = resolveJoinPrivateAddresses(t.Context(), m, lookup)
	if err == nil || !strings.Contains(err.Error(), "outside overlay") {
		t.Fatalf("resolveJoinPrivateAddresses error = %v, want outside-overlay rejection", err)
	}
}

func TestNodeJoinLeaseRefreshInterval(t *testing.T) {
	tests := []struct {
		name string
		ttl  time.Duration
		want time.Duration
	}{
		{name: "workflow lease", ttl: 5 * time.Minute, want: 100 * time.Second},
		{name: "minimum", ttl: time.Second, want: time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := nodeJoinLeaseRefreshInterval(tt.ttl); got != tt.want {
				t.Fatalf("nodeJoinLeaseRefreshInterval(%s) = %s, want %s", tt.ttl, got, tt.want)
			}
		})
	}
}

func TestJoinBootstrapContractHashTracksBootstrapSources(t *testing.T) {
	ansibleDir := t.TempDir()
	for _, dir := range []string{"roles/_shared", "roles/compute/tasks", "roles/control/tasks"} {
		if err := os.MkdirAll(filepath.Join(ansibleDir, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		"bootstrap.yml":                "---\n- hosts: control_plane\n  roles:\n    - role: control\n- hosts: control_plane:compute_nodes\n  tasks:\n    - debug: {msg: shared}\n- hosts: compute_nodes\n  roles:\n    - role: compute\n",
		"node_join.yml":                "---\n",
		"requirements.yml":             "collections: []\n",
		"roles/_shared/common.yml":     "---\n",
		"roles/compute/tasks/main.yml": "---\n",
		"roles/control/tasks/main.yml": "---\n",
	} {
		if err := os.WriteFile(filepath.Join(ansibleDir, path), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	before, err := joinBootstrapContractHash(ansibleDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len("sha256:")+sha256.Size*2 || !strings.HasPrefix(before, "sha256:") {
		t.Fatalf("bootstrap contract hash = %q", before)
	}
	if err := os.WriteFile(filepath.Join(ansibleDir, "roles/compute/tasks/main.yml"), []byte("---\n- debug: msg=changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	after, err := joinBootstrapContractHash(ansibleDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if after == before {
		t.Fatalf("bootstrap contract hash did not change after a compute role change: %s", after)
	}
	if err := os.WriteFile(filepath.Join(ansibleDir, "roles/control/tasks/main.yml"), []byte("---\n- debug: msg=control-only\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	controlOnly, err := joinBootstrapContractHash(ansibleDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if controlOnly != after {
		t.Fatalf("control-only role invalidated compute contract: before=%s after=%s", after, controlOnly)
	}

	// Roles include tasks/ by role_path and read their group's committed
	// group_vars; both used to fall outside the contract, so editing them
	// never reconverged a compute node.
	for _, tt := range []struct {
		path    string
		changes bool
	}{
		{path: "tasks/validate_udp_policy.yml", changes: true},
		{path: "group_vars/compute_nodes/log_archive.yml", changes: true},
		{path: "group_vars/control_plane/off_host_backup.yml", changes: false},
	} {
		prior, err := joinBootstrapContractHash(ansibleDir, "")
		if err != nil {
			t.Fatal(err)
		}
		writeContractTree(t, ansibleDir, map[string]string{tt.path: "# " + tt.path + "\n"})
		next, err := joinBootstrapContractHash(ansibleDir, "")
		if err != nil {
			t.Fatal(err)
		}
		if changed := next != prior; changed != tt.changes {
			t.Fatalf("adding %s changed the compute contract=%v, want %v", tt.path, changed, tt.changes)
		}
	}
	// The operator vars are an input: a variable-only change must reconverge
	// compute nodes, and running without a vars file must match the
	// vars-free hash so existing nodes are not forced through a reconvergence.
	withoutVars, err := joinBootstrapContractHash(ansibleDir, "")
	if err != nil {
		t.Fatal(err)
	}
	varsPath := filepath.Join(t.TempDir(), "ansible-vars.yml")
	writeVars := func(body string) string {
		t.Helper()
		if err := os.WriteFile(varsPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := joinBootstrapContractHash(ansibleDir, varsPath)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first := writeVars("faas_builder_slots: 1\n")
	if first == withoutVars {
		t.Fatal("operator vars did not contribute to the compute contract")
	}
	if again := writeVars("faas_builder_slots: 1\n"); again != first {
		t.Fatalf("identical operator vars changed the compute contract: %s != %s", again, first)
	}
	if changed := writeVars("faas_builder_slots: 2\n"); changed == first {
		t.Fatal("a variable-only change did not change the compute contract")
	}
	if _, err := joinBootstrapContractHash(ansibleDir, filepath.Join(t.TempDir(), "missing.yml")); err == nil {
		t.Fatal("an unreadable vars file must fail rather than silently skip")
	}
}

func TestNodeJoinFullBootstrapPreservesPlayLevelRoleSemantics(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	converge := strings.Index(playbook, "Converge the adopted node with the production bootstrap")
	record := strings.Index(playbook, "Record successful compute bootstrap convergence")
	if converge < 0 || record < 0 || converge >= record {
		t.Fatalf("node_join.yml is missing the full bootstrap convergence block")
	}
	block := playbook[converge:record]
	if !strings.Contains(block, "import_playbook: bootstrap.yml") {
		t.Fatalf("full node convergence must retain bootstrap.yml play-level role semantics")
	}
	bootstrapBody, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "bootstrap.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bootstrapBody), "ansible.builtin.meta: end_host") ||
		!strings.Contains(string(bootstrapBody), "faas_join_bootstrap_contract_current | default(false) | bool") {
		t.Fatalf("bootstrap.yml must end each managed host before evaluating full-bootstrap roles")
	}
}

func TestNodeJoinStagesAndVerifiesFleetSealBeforeServicesStart(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	stage := strings.Index(playbook, "Stage the dedicated fleet unseal identity before bootstrap")
	bootstrap := strings.Index(playbook, "import_playbook: bootstrap.yml")
	verify := strings.Index(playbook, "Prove fleet customer-secret and shared-kid access before service activation")
	restart := strings.Index(playbook, "Enable and restart the compute-only daemon set")
	if stage < 0 || bootstrap < 0 || verify < 0 || restart < 0 {
		t.Fatal("node_join is missing a fleet-seal staging, bootstrap, verification, or service-start gate")
	}
	if stage >= bootstrap {
		t.Fatal("fleet.age must be staged before bootstrap renders units that require it")
	}
	if verify >= restart {
		t.Fatal("fleet secret and shared-kid verification must pass before compute services start")
	}
	block := playbook[verify:restart]
	for _, token := range []string{"fleet-seal", "verify", "/etc/faas/secrets/fleet.age", "/etc/faas/secrets/host.age", "faas_fleet_seal.prom"} {
		if !strings.Contains(block, token) {
			t.Errorf("fleet verification gate missing %q", token)
		}
	}
}

func TestFleetVerifyUsesPrivateTransportAddressForComputeReadiness(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", "fleet_verify", "tasks", "main.yml"))
	if err != nil {
		t.Fatal(err)
	}
	tasks := string(body)
	if !strings.Contains(tasks, "faas_private_dns_address") || !strings.Contains(tasks, "faas_private_address") {
		t.Fatal("fleet_verify must probe compute readiness through the provider-neutral private transport address")
	}
	if strings.Contains(tasks, "regex_replace('127\\.0\\.0\\.1', ansible_host)") {
		t.Fatal("fleet_verify must not use the provider SSH address for private readiness probes")
	}
	defaultsBody, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", "fleet_verify", "defaults", "main.yml"))
	if err != nil {
		t.Fatal(err)
	}
	defaults := string(defaultsBody)
	for _, unit := range []string{
		"faas-vmmd.service",
		"faas-schedd.service",
		"faas-imaged.service",
		"faas-builderd.service",
	} {
		if !strings.Contains(defaults, "  - "+unit) {
			t.Errorf("fleet_verify must probe %s on the compute private address", unit)
		}
	}
}

func TestNodeJoinPublishesHardwareCapacityBeforeVMMDStarts(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	capacity := strings.Index(playbook, "Install the hardware-derived vmmd capacity contract")
	restart := strings.Index(playbook, "Enable and restart the compute-only daemon set")
	if capacity < 0 || restart < 0 || capacity >= restart {
		t.Fatal("node_join must install the vmmd capacity drop-in before restarting vmmd")
	}
	block := playbook[capacity:restart]
	for _, token := range []string{
		// The probed CPUs less the app edge's hold-back (ADR-1343 §4).
		"FAAS_COMPUTE_VCPUS={{ faas_join_tenant_vcpus }}",
		"FAAS_COMPUTE_MEM_MB={{ ansible_memtotal_mb }}",
		"FAAS_COMPUTE_MAX_CONCURRENCY=",
		"FAAS_COMPUTE_ADMISSION_CEILING_MB=",
		"FAAS_VCPU_BUDGET=",
	} {
		if !strings.Contains(block, token) {
			t.Errorf("capacity contract missing %q", token)
		}
	}
}

func TestNodeJoinRemovesEmergencyGatewayReleaseOverrideBeforeRestart(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	remove := strings.Index(playbook, "Remove emergency gateway release override before service activation")
	restart := strings.Index(playbook, "Enable and restart the compute-only daemon set")
	if remove < 0 || restart < 0 || remove >= restart {
		t.Fatal("node_join must remove the emergency gateway release override before restarting the compute services")
	}
	block := playbook[remove:restart]
	if !strings.Contains(block, "/etc/systemd/system/faas-gatewayd-internal.service.d/zz-emergency-release.conf") {
		t.Fatal("node_join emergency override cleanup targets the wrong path")
	}
}

// An audit hotfix pins a compute daemon to a binary outside the release with
// a 98-audit-*-hotfix.conf ExecStart override. A rollout must retire it before
// the restart, or the daemon keeps running the hotfix build.
func TestNodeJoinRetiresAuditHotfixOverridesBeforeRestart(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	find := strings.Index(playbook, "Find audit hotfix ExecStart overrides before service activation")
	retire := strings.Index(playbook, "Retire audit hotfix ExecStart overrides before service activation")
	restart := strings.Index(playbook, "Enable and restart the compute-only daemon set")
	if find < 0 || retire < 0 || restart < 0 || find >= retire || retire >= restart {
		t.Fatal("node_join must find and retire audit hotfix overrides before restarting the compute services")
	}
	block := playbook[find:restart]
	for _, token := range []string{
		`patterns: "*-audit-*-hotfix.conf"`,
		"/etc/systemd/system/faas-gatewayd-internal.service.d",
		"faas_join_audit_hotfix_overrides.files",
		"state: absent",
	} {
		if !strings.Contains(block, token) {
			t.Errorf("audit hotfix retirement missing %q", token)
		}
	}
	// The pattern must match the drop-in the hotfix tool writes.
	hotfix, err := os.ReadFile(filepath.Join("..", "..", "scripts", "ops", "request_evidence_hotfix_host.py"))
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := filepath.Match("*-audit-*-hotfix.conf", "98-audit-request-evidence-hotfix.conf"); !ok ||
		!strings.Contains(string(hotfix), "98-audit-request-evidence-hotfix.conf") {
		t.Fatal("the retirement pattern no longer matches the drop-in written by request_evidence_hotfix_host.py")
	}
}

func TestNodeJoinPrestagesRuntimeBasesBeforeDrain(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	prestage := strings.Index(playbook, "Pre-stage release-bound runtime bases before draining the node")
	drain := strings.Index(playbook, "Begin graceful drain of the existing node before release installation")
	if prestage < 0 || drain < 0 || prestage >= drain {
		t.Fatal("runtime bases must be staged with the candidate release before an existing node is drained")
	}
	block := playbook[strings.Index(playbook, "Install the runtime-base pre-stage one-shot"):drain]
	for _, token := range []string{
		"FAAS_IMAGED_PRESTAGE_ONLY=1",
		"FAAS_GUEST_INIT=/opt/faas/prestage/",
		"FAAS_FUNCTION_RUNNER_NODE24=/opt/faas/prestage/",
		"FAAS_EXECUTION_PYTHON_DATA_V1_BASE_REF={{ faas_code_runs_python_data_image }}",
		"LoadCredential=faas_fleet_age_identity",
	} {
		if !strings.Contains(block, token) {
			t.Errorf("pre-stage unit missing %q", token)
		}
	}
	canonicalUnit, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", "compute_only_service", "files", "faas-imaged.service"))
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"CapabilityBoundingSet=", "AmbientCapabilities="} {
		var directive string
		for _, line := range strings.Split(string(canonicalUnit), "\n") {
			if strings.HasPrefix(line, prefix) {
				directive = line
				break
			}
		}
		if directive == "" {
			t.Fatalf("canonical imaged unit is missing %s", prefix)
		}
		if !strings.Contains(block, directive) {
			t.Errorf("pre-stage unit capability contract drifted from canonical imaged unit; missing %q", directive)
		}
	}
}

func TestNodeJoinFreshHostBootstrapsVMMDWithoutEarlyActivation(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	preregister := strings.Index(playbook, "Pre-register the newly adopted node as unavailable before runtime pre-stage")
	inspect := strings.Index(playbook, "Inspect the active vmmd binary before runtime pre-stage")
	render := strings.Index(playbook, "Render fresh-host runtime configuration before pre-stage")
	override := strings.Index(playbook, "Bootstrap fresh-host vmmd from the verified release candidate")
	prestage := strings.Index(playbook, "Pre-stage release-bound runtime bases before draining the node")
	drain := strings.Index(playbook, "Begin graceful drain of the existing node before release installation")
	if preregister < 0 || inspect < 0 || render < 0 || override < 0 || prestage < 0 || drain < 0 ||
		!(preregister < inspect && inspect < render && render < override && override < prestage && prestage < drain) {
		t.Fatalf("fresh-host bootstrap order invalid: preregister=%d inspect=%d render=%d override=%d prestage=%d drain=%d", preregister, inspect, render, override, prestage, drain)
	}

	bootstrapBlock := playbook[preregister:drain]
	for _, token := range []string{
		"--defer-activation",
		"(faas_join_existing_compute_node.rc | default(3)) == 3",
		"/opt/faas/current/bin/vmmd",
		"Render fresh-host runtime configuration before pre-stage",
		"/usr/local/bin/gregalectl",
		"- manifest",
		"- render",
		"- --pki-trust-only",
		"ExecStart=/opt/faas/prestage/{{ faas_join_release_git_sha }}/vmmd",
		"when: not faas_join_active_vmmd.stat.exists",
		"Stop the fresh-host bootstrap vmmd after runtime pre-stage",
		"Remove the fresh-host vmmd release override",
		"state: absent",
	} {
		if !strings.Contains(bootstrapBlock, token) {
			t.Errorf("fresh-host vmmd bootstrap is missing %q", token)
		}
	}
}

func TestNodeJoinPreparationStopsBeforeDrainAndActivationRequiresMarker(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	trustGuard := strings.Index(playbook, "Require stable active trust during parallel rollout preparation")
	prestage := strings.Index(playbook, "Pre-stage release-bound runtime bases before draining the node")
	record := strings.Index(playbook, "Record completed non-disruptive rollout preparation")
	endPlay := strings.Index(playbook, "End the node play after non-disruptive rollout preparation")
	verify := strings.Index(playbook, "Verify the prepared rollout marker")
	drain := strings.Index(playbook, "Begin graceful drain of the existing node before release installation")
	if trustGuard < 0 || prestage < 0 || record < 0 || endPlay < 0 || verify < 0 || drain < 0 ||
		!(trustGuard < prestage && prestage < record && record < endPlay && endPlay < verify && verify < drain) {
		t.Fatalf("phased rollout order invalid: trust=%d prestage=%d record=%d end=%d verify=%d drain=%d", trustGuard, prestage, record, endPlay, verify, drain)
	}
	trustBlock := playbook[trustGuard:prestage]
	for _, token := range []string{
		"faas_join_active_cert_fingerprint.stdout | trim) == faas_join_expected_cert_fingerprint",
		"faas_join_active_ca_fingerprint.stdout | trim) == faas_join_candidate_ca_fingerprint",
		"(faas_join_rollout_phase | default('full')) != 'prepare'",
	} {
		if !strings.Contains(trustBlock, token) {
			t.Errorf("parallel preparation trust guard is missing %q", token)
		}
	}
	prepareBlock := playbook[record:verify]
	for _, token := range []string{
		"prepared-release.sha",
		"faas_join_release_git_sha",
		"ansible.builtin.meta: end_play",
		"faas_join_rollout_phase | default('full')) == 'prepare'",
	} {
		if !strings.Contains(prepareBlock, token) {
			t.Errorf("preparation handoff is missing %q", token)
		}
	}
	activationBlock := playbook[verify:drain]
	for _, token := range []string{"grep", "- -Fqx", "prepared-release.sha", "faas_join_rollout_phase | default('full')) == 'activate'"} {
		if !strings.Contains(activationBlock, token) {
			t.Errorf("activation marker gate is missing %q", token)
		}
	}
}

// An activation that converges roles runs node_join.yml from the top, so every
// task skipped in activation leaves a result without its module fields. A later
// task that runs in activation must not read those fields undefaulted: on rc.315
// "Read the serving vmmd process before runtime pre-stage" read
// faas_join_active_vmmd.stat and stopped fsn-2's activation.
func TestNodeJoinActivationNeverReadsResultsItSkipped(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var plays []map[string]any
	if err := yaml.Unmarshal(body, &plays); err != nil {
		t.Fatal(err)
	}
	skippedInActivation := func(when []string) bool {
		for _, w := range when {
			if strings.Contains(w, "!= 'activate'") || strings.Contains(w, "== 'prepare'") {
				return true
			}
		}
		return false
	}
	type task struct {
		body map[string]any
		when []string
	}
	var walk func(items any, inherited []string, out *[]task)
	walk = func(items any, inherited []string, out *[]task) {
		list, _ := items.([]any)
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			when := append([]string(nil), inherited...)
			switch w := m["when"].(type) {
			case string:
				when = append(when, w)
			case []any:
				for _, c := range w {
					when = append(when, fmt.Sprint(c))
				}
			}
			if block, ok := m["block"]; ok {
				walk(block, when, out)
				walk(m["rescue"], when, out)
				walk(m["always"], when, out)
				continue
			}
			*out = append(*out, task{body: m, when: when})
		}
	}
	for _, play := range plays {
		var tasks []task
		walk(play["tasks"], nil, &tasks)
		var skipped []string
		for _, tk := range tasks {
			if !skippedInActivation(tk.when) {
				rest := map[string]any{}
				for k, v := range tk.body {
					if k != "name" && k != "register" {
						rest[k] = v
					}
				}
				text, err := yaml.Marshal(rest)
				if err != nil {
					t.Fatal(err)
				}
				for _, reg := range skipped {
					read := regexp.MustCompile(regexp.QuoteMeta(reg) + `\.\w+(\s*\|\s*default)?`)
					for _, m := range read.FindAllStringSubmatch(string(text), -1) {
						if m[1] == "" {
							t.Errorf("%q runs in activation but reads %q, which activation skipped", tk.body["name"], m[0])
						}
					}
				}
			}
			if reg, ok := tk.body["register"].(string); ok && skippedInActivation(tk.when) {
				skipped = append(skipped, reg)
			}
		}
	}
}

func TestNormalizedJoinRolloutPhase(t *testing.T) {
	for input, want := range map[string]string{"": joinRolloutFull, "full": joinRolloutFull, " prepare ": joinRolloutPrepare, "activate": joinRolloutActivate} {
		got, err := normalizedJoinRolloutPhase(input)
		if err != nil || got != want {
			t.Errorf("normalizedJoinRolloutPhase(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	if _, err := normalizedJoinRolloutPhase("unsafe"); err == nil {
		t.Fatal("normalizedJoinRolloutPhase accepted an unknown phase")
	}
}

func TestNodeJoinRepairsCacheBeforeRuntimePrestage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	repair := strings.Index(playbook, "Repair shared OCI cache directory permissions before pre-stage")
	prestage := strings.Index(playbook, "Pre-stage release-bound runtime bases before draining the node")
	if repair < 0 || prestage < 0 || repair >= prestage {
		t.Fatalf("cache repair must precede runtime pre-stage: repair=%d prestage=%d", repair, prestage)
	}
	block := playbook[repair:prestage]
	for _, token := range []string{"chgrp faas /var/lib/faas/cache", "chmod 2770 /var/lib/faas/cache", "find /var/lib/faas/cache -mindepth 1 -type d"} {
		if !strings.Contains(block, token) {
			t.Errorf("cache repair is missing %q", token)
		}
	}
}

func TestNodeJoinConvergesAndWaitsForGuestServiceProxy(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	converge := strings.Index(playbook, "Converge the guest service proxy listener on managed compute nodes")
	restart := strings.Index(playbook, "Enable and restart the compute-only daemon set")
	wait := strings.Index(playbook, "Wait for the guest service proxy listener")
	dnsWait := strings.Index(playbook, "Wait for the guest DNS TCP listener")
	afterWait := strings.Index(playbook, "Require every compute-only service to be active")
	if converge < 0 || restart < 0 || wait < 0 || dnsWait < 0 || afterWait < 0 || !(converge < restart && restart < wait && wait < dnsWait && dnsWait < afterWait) {
		t.Fatalf("guest service proxy convergence order invalid: converge=%d restart=%d wait=%d dns=%d after=%d", converge, restart, wait, dnsWait, afterWait)
	}
	for _, token := range []string{"/etc/faas/gatewayd-internal.toml", "^service_proxy_listen", "10.100.0.1:10080", "port: 10080", "port: 53"} {
		if !strings.Contains(playbook[converge:afterWait], token) {
			t.Errorf("guest service proxy convergence is missing %q", token)
		}
	}
}

func TestNodeJoinCASStampsRefreshedCertificateBeforePrestage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	inspectOperator := strings.Index(playbook, "Inspect the existing compute-node operator binary")
	inspect := strings.Index(playbook, "Inspect existing compute-node certificate attestation before trust refresh")
	stage := strings.Index(playbook, "Stage the compute trust bundle (the source never includes the CA private key)")
	stamp := strings.Index(playbook, "CAS-stamp the staged vmmd certificate before runtime pre-stage")
	prestage := strings.Index(playbook, "Pre-stage release-bound runtime bases before draining the node")
	if inspectOperator < 0 || inspect < 0 || stage < 0 || stamp < 0 || prestage < 0 || !(inspectOperator < inspect && inspect < stage && stage < stamp && stamp < prestage) {
		t.Fatalf("certificate convergence order invalid: operator=%d inspect=%d stage=%d stamp=%d prestage=%d", inspectOperator, inspect, stage, stamp, prestage)
	}
	// The legacy-binary hazard ends once the play installs the current
	// release's CLI. Bound the block there rather than at prestage: every
	// certificate convergence task runs before that staging, and tasks after
	// it are entitled to use subcommands and --json that an old
	// already-installed gregalectl would not have understood.
	stageOperator := strings.Index(playbook, "Stage the bootstrap operator binary")
	if stageOperator < stamp {
		t.Fatalf("the bootstrap operator binary must be staged after certificate convergence: stamp=%d stageOperator=%d", stamp, stageOperator)
	}
	block := playbook[inspectOperator:stageOperator]
	for _, token := range []string{"Inspect the existing compute-node operator binary", "ansible.builtin.stat", "path: /usr/local/bin/gregalectl", "faas_join_existing_operator.stat.exists", "default(3)", "compute-nodes", "show", "--break-glass-db", "cert_fingerprint=", "regex_findall", "secrets", "stamp", "--expected-fingerprint", "(faas_join_rollout_phase | default('full')) != 'prepare'"} {
		if !strings.Contains(block, token) {
			t.Errorf("certificate convergence block missing %q", token)
		}
	}
	if strings.Contains(block, "from_json") || strings.Contains(block, "- --json") {
		t.Fatal("certificate convergence must parse the stable human output emitted by already-installed legacy gregalectl binaries")
	}
}

func TestNodeJoinUploadsBootstrapOperatorBinaryOnce(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	if got := strings.Count(playbook, `src: "{{ faas_join_bootstrap_binary_source }}"`); got != 1 {
		t.Fatalf("bootstrap operator binary controller uploads = %d, want 1", got)
	}
	stage := strings.Index(playbook, "Stage the bootstrap operator binary")
	mirror := strings.Index(playbook, "Mirror the bootstrap operator binary for release checks")
	verify := strings.Index(playbook, "Verify the release-pinned kernel is present in shared storage")
	if stage < 0 || mirror < 0 || verify < 0 || !(stage < mirror && mirror < verify) {
		t.Fatalf("bootstrap operator staging order invalid: stage=%d mirror=%d verify=%d", stage, mirror, verify)
	}
	block := playbook[mirror:verify]
	for _, token := range []string{
		"src: /usr/local/bin/gregalectl",
		"dest: /var/lib/faas/bootstrap/gregalectl",
		"remote_src: true",
	} {
		if !strings.Contains(block, token) {
			t.Errorf("on-host bootstrap operator mirror missing %q", token)
		}
	}
}

func TestControlPlanePeerConvergenceHasContractFastPath(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join_control_plane.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	probe := strings.Index(playbook, "Probe the control-plane peer contract")
	end := strings.Index(playbook, "ansible.builtin.meta: end_host")
	gather := strings.Index(playbook, "Gather facts for changed control-plane peer convergence")
	persist := strings.Index(playbook, "Persist the converged control-plane peer contract")
	if probe < 0 || end <= probe || gather <= end || persist <= gather {
		t.Fatal("control-plane peer contract must exit unchanged hosts before fact gathering and persist only after convergence")
	}
}

func TestNodeJoinPreregistrationAcknowledgesBootstrapDatabaseWrite(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	start := strings.Index(playbook, "Pre-register the newly adopted node as unavailable before runtime pre-stage")
	end := strings.Index(playbook, "Create the release-bound runtime-base pre-stage directory")
	if start < 0 || end < 0 || start >= end {
		t.Fatal("node_join.yml is missing the compute-node preregistration block")
	}
	block := playbook[start:end]
	for _, token := range []string{
		"- --reason",
		"- node_join_preregister",
		"- --break-glass-db",
		"- --yes",
	} {
		if !strings.Contains(block, token) {
			t.Errorf("compute-node preregistration missing %q", token)
		}
	}
}

func TestNodeJoinDrainsExistingTrafficBeforeStoppingListeners(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	drain := strings.Index(playbook, "Begin graceful drain of the existing node before release installation")
	wait := strings.Index(playbook, "Wait for the existing node to reach an empty maintenance hold")
	stop := strings.Index(playbook, "Stop stale compute-only services before replacing the active release")
	if drain < 0 || wait < 0 || stop < 0 || !(drain < wait && wait < stop) {
		t.Fatalf("graceful drain order invalid: drain=%d wait=%d stop=%d", drain, wait, stop)
	}
	waitBlock := playbook[wait:stop]
	for _, token := range []string{
		"drain-status",
		"--break-glass-db",
		// The barrier must RETRY; the specific count is pinned by
		// TestNodeJoinDrainWindowCoversMigrationCost, which asserts the
		// window is long enough for a migration-based drain. Pinning the
		// literal 48 here made a correct widening look like a regression.
		"retries:",
		"until: faas_compute_node_drain_status.rc == 0",
		"rescue:",
		"Restore an originally active node after graceful drain failure",
		"- activate",
		"- node_join_drain_rollback",
		"'lifecycle=active' in",
		"Abort after restoring the pre-rollout lifecycle",
	} {
		if !strings.Contains(waitBlock, token) {
			t.Errorf("drain barrier missing %q", token)
		}
	}
	stopBlockEnd := strings.Index(playbook[stop:], "Install the verified release, keeping a drained row drained")
	if stopBlockEnd < 0 {
		t.Fatal("node_join is missing the release install after service stop")
	}
	stopBlock := playbook[stop : stop+stopBlockEnd]
	gateway := strings.Index(stopBlock, "faas-gatewayd-internal.service")
	schedd := strings.Index(stopBlock, "faas-schedd.service")
	vmmd := strings.Index(stopBlock, "faas-vmmd.service")
	if gateway < 0 || schedd < 0 || vmmd < 0 || !(gateway < schedd && schedd < vmmd) {
		t.Fatalf("service stop order must quiesce ingress before schedd and vmmd: gateway=%d schedd=%d vmmd=%d", gateway, schedd, vmmd)
	}
}

// production-us rc.319 (2026-11-04): the edge socket stayed open through a
// drained install, a tunnel request socket-activated the edge, and its Wants=
// chain started the old release's gatewayd-internal, vmmd and realtimed
// mid-install. The old gateway crash-looped into its start limit and the
// daemon-set restart was refused. A drained install takes the edge out of
// the tunnel first and returns it after the restart.
func TestNodeJoinTakesTheDrainedEdgeOutOfTheTunnel(t *testing.T) {
	playbook := nodeJoinPlaybook(t)
	out := strings.Index(playbook, "- name: Take the drained node's app edge out of the tunnel before the install")
	stop := strings.Index(playbook, "- name: Stop stale compute-only services before replacing the active release")
	restart := strings.Index(playbook, "- name: Enable and restart the compute-only daemon set")
	back := strings.Index(playbook, "- name: Return the node's app edge to the tunnel")
	ready := strings.Index(playbook, "- name: Require dependency-aware readiness after release installation")
	if out < 0 || stop < 0 || restart < 0 || back < 0 || ready < 0 || !(out < stop && stop < restart && restart < back && back < ready) {
		t.Fatalf("edge order invalid: out=%d stop=%d restart=%d back=%d ready=%d", out, stop, restart, back, ready)
	}
	outBlock := playbook[out:stop]
	for _, token := range []string{"state: stopped", "not (faas_join_skip_drain | bool)", "faas_edge_on_compute_nodes | default(false) | bool"} {
		if !strings.Contains(outBlock, token) {
			t.Errorf("edge take-out missing %q", token)
		}
	}
	// The connector leaves first, so Cloudflare stops sending before the
	// socket refuses; closing the socket is what stops socket activation.
	// public_edge.entry direct runs no connector (ADR-20261102081618 step 6),
	// so both loops name it only behind faas_edge_tunnel.
	connector := strings.Index(outBlock, "'faas-cloudflared.service'")
	socket := strings.Index(outBlock, "'faas-gatewayd-public-edge.socket'")
	if connector < 0 || socket < 0 || connector > socket {
		t.Fatalf("edge take-out must stop the connector, then the socket: connector=%d socket=%d", connector, socket)
	}
	if !strings.Contains(outBlock, "if (faas_edge_tunnel | default(true) | bool)") {
		t.Error("edge take-out stops the connector even without a tunnel")
	}
	backEnd := strings.Index(playbook[back:], "\n    - name: ")
	if backEnd < 0 {
		t.Fatal("edge return task has no successor")
	}
	backBlock := playbook[back : back+backEnd]
	for _, token := range []string{"state: started", "faas_edge_on_compute_nodes | default(false) | bool", "'faas-gatewayd-public-edge.socket'", "'faas-cloudflared.service'", "if (faas_edge_tunnel | default(true) | bool)"} {
		if !strings.Contains(backBlock, token) {
			t.Errorf("edge return missing %q", token)
		}
	}
	if strings.Contains(backBlock, "faas_join_skip_drain") {
		t.Error("the edge returns after every restart, drained or not")
	}
}

func TestNodeJoinDefersFreshHostDaemonsUntilCredentialsAndDoctor(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "node_join.yml"))
	if err != nil {
		t.Fatal(err)
	}
	playbook := string(body)
	install := strings.Index(playbook, "Install the verified release, keeping a drained row drained")
	secrets := strings.Index(playbook, "Initialize host-local runtime identity and backup stubs")
	doctor := strings.Index(playbook, "Run the node-scoped doctor before starting services")
	restart := strings.Index(playbook, "Enable and restart the compute-only daemon set")
	if install < 0 || secrets < 0 || doctor < 0 || restart < 0 ||
		!(install < secrets && secrets < doctor && doctor < restart) {
		t.Fatalf("fresh-host activation order invalid: install=%d secrets=%d doctor=%d restart=%d", install, secrets, doctor, restart)
	}
	installEnd := strings.Index(playbook[install:], "Verify the requested release is the active on-host release")
	// A fresh host never restarts without a drain, so it always defers.
	if installEnd < 0 || !strings.Contains(playbook[install:install+installEnd], `- "--defer-activation={{ 'false' if (faas_join_skip_drain | default(false) | bool) else 'true' }}"`) {
		t.Fatal("node_join release install must defer first-boot daemon start and database activation")
	}
	credentialBlock := playbook[secrets:restart]
	for _, token := range []string{"secrets", "init", "--preserve-existing", "doctor", "--fail-on"} {
		if !strings.Contains(credentialBlock, token) {
			t.Errorf("pre-start credential/readiness block missing %q", token)
		}
	}
}

func splitboxJoinManifest(t *testing.T) string {
	t.Helper()
	body := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:9091\n    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n", 1)
	return writeSplitboxManifest(t, body)
}

func dynamicSplitboxJoinManifest(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile(splitboxJoinManifest(t))
	if err != nil {
		t.Fatal(err)
	}
	dynamic := strings.Replace(string(body), "fleet:\n", `fleet:
  dynamic_compute:
    enabled: true
    max_nodes: 4
    name_prefix: fsn-
    tags: [dynamic]
`, 1)
	dynamic = strings.Replace(dynamic, "daemons:\n", "daemons:\n  vmmd:\n    bind: tcp://0.0.0.0:50051\n", 1)
	return writeSplitboxManifest(t, dynamic)
}

func TestDeployJoinValidateDynamicNodeRequiresVerifiedBundle(t *testing.T) {
	manifestPath := dynamicSplitboxJoinManifest(t)
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "deploy/ansible"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "deploy/ansible/node_join.yml"), []byte("---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := deployJoinOptions{
		ManifestFile: manifestPath,
		Node:         "fsn-4",
		SSHHost:      "10.42.0.4",
		RepoRoot:     repo,
		DryRun:       true,
	}
	if _, err := deployJoinValidate(opts); err == nil || !strings.Contains(err.Error(), "verified signed FleetEnrollmentBundle") {
		t.Fatalf("unsigned dynamic join error = %v", err)
	}
	opts.FleetBundleVerified = true
	report, err := deployJoinValidate(opts)
	if err != nil {
		t.Fatalf("verified dynamic join rejected: %v", err)
	}
	if !report.DynamicScale || report.DatabaseNode != "fsn-4.faas" {
		t.Fatalf("dynamic join report = %#v", report)
	}
}

func TestEffectiveJoinManifestMergesRegisteredDynamicNodes(t *testing.T) {
	base, err := manifest.Load(dynamicSplitboxJoinManifest(t))
	if err != nil {
		t.Fatal(err)
	}
	st := state.NewMemStore()
	role := roleComputeOnly
	if _, err := st.UpsertComputeNodeFromOperator(t.Context(), state.ComputeNode{
		Name: "fsn-4.faas", TargetURL: "tcp://fsn-4.gregale.dev:50051", Role: &role,
		Lifecycle: state.NodeLifecycleActive,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertComputeNodeFromOperator(t.Context(), state.ComputeNode{
		Name: "vmmd.faas", TargetURL: "tcp://vmmd.faas:50051", Role: &role,
		Lifecycle: state.NodeLifecycleActive,
	}); err != nil {
		t.Fatal(err)
	}
	old := computeNodesStoreOpener
	t.Cleanup(func() { computeNodesStoreOpener = old })
	computeNodesStoreOpener = func() (state.Store, func(), error) { return st, func() {}, nil }
	effective, path, err := effectiveJoinManifest(t.Context(), base, deployJoinOptions{
		ManifestFile: basePathForTest(t, base),
		Node:         "fsn-2",
	}, t.TempDir())
	if err != nil {
		t.Fatalf("effectiveJoinManifest: %v", err)
	}
	if path == "" || len(effective.Fleet.Hosts) != 3 {
		t.Fatalf("effective topology path=%q hosts=%#v", path, effective.Fleet.Hosts)
	}
	got := effective.Fleet.Hosts[2]
	if got.Name != "fsn-4" || got.Address != "fsn-4.gregale.dev:50051" {
		t.Fatalf("dynamic host = %#v", got)
	}
}

func basePathForTest(t *testing.T, m *manifest.Manifest) string {
	t.Helper()
	body, err := yaml.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDeployJoinValidate_DryRunNeedsOnlyManifestAndSSH(t *testing.T) {
	manifestPath := splitboxJoinManifest(t)
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "deploy/ansible"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "deploy/ansible/node_join.yml"), []byte("---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := deployJoinValidate(deployJoinOptions{
		ManifestFile: manifestPath,
		Node:         "fsn-2",
		SSHHost:      "198.51.100.20",
		RepoRoot:     repo,
		DryRun:       true,
	})
	if err != nil {
		t.Fatalf("deployJoinValidate: %v", err)
	}
	if report.DatabaseNode != "fsn-2.faas" {
		t.Errorf("DatabaseNode = %q, want fsn-2.faas", report.DatabaseNode)
	}
	if report.ReleaseGitSHA != "abc1234567890abcdef1234567890abcdef12345" {
		t.Errorf("ReleaseGitSHA = %q", report.ReleaseGitSHA)
	}
	if len(report.Steps) < 8 {
		t.Fatalf("steps = %d, want lifecycle plan", len(report.Steps))
	}
}

func TestHasComputeDatabaseEnvRequiresBothDaemonVariables(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compute-db.env")

	tests := []struct {
		name string
		body string
		want bool
	}{
		{
			name: "both entries",
			body: "DATABASE_URL=postgres://faas@example/faas\nFAAS_VMMD_DBURL=postgres://faas@example/faas\n",
			want: true,
		},
		{
			name: "vmmd entry missing",
			body: "DATABASE_URL=postgres://faas@example/faas\n",
			want: false,
		},
		{
			name: "empty vmmd entry",
			body: "DATABASE_URL=postgres://faas@example/faas\nFAAS_VMMD_DBURL=\n",
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tt.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := hasComputeDatabaseEnv(path); got != tt.want {
				t.Fatalf("hasComputeDatabaseEnv() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestValidateRuntimeBasesEnvRequiresAllPinnedRefs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-bases.env")
	valid := strings.Join([]string{
		"FAAS_DEPLOY_BASE_REF_MINIMAL=ghcr.io/example/base-minimal@sha256:" + strings.Repeat("0", 64),
		"FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT=ghcr.io/example/base-debian-parent@sha256:" + strings.Repeat("7", 64),
		"FAAS_DEPLOY_BASE_REF_NODE22=ghcr.io/example/runner-node22@sha256:" + strings.Repeat("a", 64),
		"FAAS_DEPLOY_BASE_REF_PYTHON312=ghcr.io/example/runner-python312@sha256:" + strings.Repeat("b", 64),
		"FAAS_DEPLOY_BASE_REF_GO124=ghcr.io/example/runner-go124@sha256:" + strings.Repeat("c", 64),
		"FAAS_DEPLOY_BASE_REF_GO124_ALPINE=ghcr.io/example/runner-go124-alpine@sha256:" + strings.Repeat("d", 64),
		"FAAS_DEPLOY_BASE_REF_NODE24=ghcr.io/example/runner-node24@sha256:" + strings.Repeat("e", 64),
		"FAAS_DEPLOY_BASE_REF_PYTHON313=ghcr.io/example/runner-python313@sha256:" + strings.Repeat("f", 64),
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateRuntimeBasesEnv(path, nil); err != nil {
		t.Fatalf("valid runtime contract rejected: %v", err)
	}

	if err := os.WriteFile(path, []byte(strings.Replace(valid, "FAAS_DEPLOY_BASE_REF_NODE24=", "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateRuntimeBasesEnv(path, nil); err == nil || !strings.Contains(err.Error(), "NODE24") {
		t.Fatalf("missing runtime ref error = %v", err)
	}
}

func TestValidateRuntimeBasesEnvMatchesSignedManifestRefs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-bases.env")
	ref := "ghcr.io/example/runner-node22@sha256:" + strings.Repeat("a", 64)
	body := "FAAS_DEPLOY_BASE_REF_NODE22=" + ref + "\n"
	for _, line := range []string{
		"FAAS_DEPLOY_BASE_REF_MINIMAL=ghcr.io/example/base-minimal@sha256:" + strings.Repeat("0", 64),
		"FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT=ghcr.io/example/base-debian-parent@sha256:" + strings.Repeat("7", 64),
		"FAAS_DEPLOY_BASE_REF_PYTHON312=ghcr.io/example/runner-python312@sha256:" + strings.Repeat("b", 64),
		"FAAS_DEPLOY_BASE_REF_GO124=ghcr.io/example/runner-go124@sha256:" + strings.Repeat("c", 64),
		"FAAS_DEPLOY_BASE_REF_GO124_ALPINE=ghcr.io/example/runner-go124-alpine@sha256:" + strings.Repeat("d", 64),
		"FAAS_DEPLOY_BASE_REF_NODE24=ghcr.io/example/runner-node24@sha256:" + strings.Repeat("e", 64),
		"FAAS_DEPLOY_BASE_REF_PYTHON313=ghcr.io/example/runner-python313@sha256:" + strings.Repeat("f", 64),
	} {
		body += line + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		"minimal":       "ghcr.io/example/base-minimal@sha256:" + strings.Repeat("0", 64),
		"debian_parent": "ghcr.io/example/base-debian-parent@sha256:" + strings.Repeat("7", 64),
		"node22":        ref,
		"python312":     "ghcr.io/example/runner-python312@sha256:" + strings.Repeat("b", 64),
		"go124":         "ghcr.io/example/runner-go124@sha256:" + strings.Repeat("c", 64),
		"go124_alpine":  "ghcr.io/example/runner-go124-alpine@sha256:" + strings.Repeat("d", 64),
		"node24":        "ghcr.io/example/runner-node24@sha256:" + strings.Repeat("e", 64),
		"python313":     "ghcr.io/example/runner-python313@sha256:" + strings.Repeat("f", 64),
	}
	if err := validateRuntimeBasesEnv(path, expected); err != nil {
		t.Fatalf("signed runtime contract rejected: %v", err)
	}
	expected["node22"] = strings.Replace(ref, "runner-node22", "runner-node24", 1)
	if err := validateRuntimeBasesEnv(path, expected); err == nil || !strings.Contains(err.Error(), "NODE22") {
		t.Fatalf("manifest mismatch error = %v", err)
	}
}

func TestDeployJoinValidate_RejectsControlPlane(t *testing.T) {
	manifestPath := splitboxJoinManifest(t)
	_, err := deployJoinValidate(deployJoinOptions{
		ManifestFile: manifestPath,
		Node:         "fsn-1",
		SSHHost:      "198.51.100.10",
		RepoRoot:     t.TempDir(),
		DryRun:       true,
	})
	if err == nil || !strings.Contains(err.Error(), "requires compute-only") {
		t.Fatalf("error = %v, want compute-only guard", err)
	}
}

func TestDeployJoinValidate_AllowsSignedReleaseOverride(t *testing.T) {
	manifestPath := splitboxJoinManifest(t)
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "deploy/ansible"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "deploy/ansible/node_join.yml"), []byte("---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const release = "0123456789abcdef0123456789abcdef01234567"
	report, err := deployJoinValidate(deployJoinOptions{
		ManifestFile:  manifestPath,
		Node:          "fsn-2",
		SSHHost:       "198.51.100.20",
		ReleaseGitSHA: release,
		RepoRoot:      repo,
		DryRun:        true,
	})
	if err != nil {
		t.Fatalf("deployJoinValidate: %v", err)
	}
	if report.ReleaseGitSHA != release {
		t.Fatalf("ReleaseGitSHA = %q, want %q", report.ReleaseGitSHA, release)
	}
}

func TestDeployJoinValidate_RejectsInvalidReleaseOverride(t *testing.T) {
	manifestPath := splitboxJoinManifest(t)
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "deploy/ansible"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "deploy/ansible/node_join.yml"), []byte("---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := deployJoinValidate(deployJoinOptions{
		ManifestFile:  manifestPath,
		Node:          "fsn-2",
		SSHHost:       "198.51.100.20",
		ReleaseGitSHA: "not-a-sha",
		RepoRoot:      repo,
		DryRun:        true,
	})
	if err == nil || !strings.Contains(err.Error(), "--release-git-sha") {
		t.Fatalf("error = %v, want invalid release override", err)
	}
}

func TestDeployJoinValidate_StorageContract(t *testing.T) {
	manifestPath := splitboxJoinManifest(t)
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "deploy/ansible"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "deploy/ansible/node_join.yml"), []byte("---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := deployJoinOptions{
		ManifestFile: manifestPath,
		Node:         "fsn-2",
		SSHHost:      "198.51.100.20",
		RepoRoot:     repo,
		DryRun:       true,
	}
	base.StorageDevice = "nvme0n1"
	if _, err := deployJoinValidate(base); err == nil || !strings.Contains(err.Error(), "absolute device path") {
		t.Fatalf("relative storage device error = %v, want absolute-path guard", err)
	}
	base.StorageDevice = ""
	base.FormatStorage = true
	if _, err := deployJoinValidate(base); err == nil || !strings.Contains(err.Error(), "requires --storage-device") {
		t.Fatalf("format-without-device error = %v, want explicit device guard", err)
	}
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	withManifestDevice := strings.Replace(
		string(manifestBytes),
		"      address: fsn-2.gregale.dev:50051\n",
		"      address: fsn-2.gregale.dev:50051\n      storage_device: /dev/disk/by-id/google-local-ssd-0\n", 1,
	)
	deviceManifest := writeSplitboxManifest(t, withManifestDevice)
	base.ManifestFile = deviceManifest
	base.FormatStorage = true
	if _, err := deployJoinValidate(base); err != nil {
		t.Fatalf("manifest storage device should satisfy --format-storage: %v", err)
	}
}

func TestOverrideJoinHostVars_UsesProviderSSHOnlyForConnection(t *testing.T) {
	body := []byte("ansible_host: \"fsn-2.gregale.dev\"\nfaas_box_role: compute-only\n")
	got := string(overrideJoinHostVars(body, &deployJoinOptions{
		SSHHost: "203.0.113.8",
		SSHUser: "gregale",
		SSHPort: 2222,
		SSHKey:  "/tmp/id_ed25519",
	}))
	for _, want := range []string{
		`ansible_host: "203.0.113.8"`,
		`ansible_user: "gregale"`,
		"ansible_port: 2222",
		`ansible_ssh_private_key_file: "/tmp/id_ed25519"`,
		"faas_box_role: compute-only",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("host vars missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "ansible_host: \"fsn-2.gregale.dev\"") {
		t.Errorf("provider SSH override left manifest endpoint in place:\n%s", got)
	}
}

func TestOverrideJoinHostVars_PinsKnownHostFile(t *testing.T) {
	got := string(overrideJoinHostVars([]byte("ansible_host: \"fsn-2.gregale.dev\"\n"), &deployJoinOptions{
		SSHHost:           "203.0.113.8",
		SSHUser:           "root",
		SSHPort:           22,
		SSHKnownHostsFile: "/tmp/gregale-known-hosts",
	}))
	want := `ansible_ssh_common_args: "-o UserKnownHostsFile=/tmp/gregale-known-hosts -o StrictHostKeyChecking=yes"`
	if !strings.Contains(got, want) {
		t.Fatalf("known_hosts pinning missing %q:\n%s", want, got)
	}
}

func TestFingerprintMatches(t *testing.T) {
	output := "256 SHA256:other host-a (ED25519)\n256 SHA256:expected host-b (ED25519)\n"
	if !fingerprintMatches(output, "SHA256:expected") {
		t.Fatal("expected fingerprint was not found")
	}
	if fingerprintMatches(output, "SHA256:missing") {
		t.Fatal("missing fingerprint was reported as present")
	}
}

func TestRequireFleetKnownHostsCoversEveryManifestAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBJcCV3B7r6Ey6qjXgmPLQxZQ6Ho9dJv0h5vPXLqyYV3"
	if err := os.WriteFile(path, []byte("fsn-1.gregale.dev "+key+"\nfsn-2.gregale.dev "+key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &manifest.Manifest{Fleet: manifest.Fleet{Hosts: []manifest.Host{
		{Name: "control", Address: "fsn-1.gregale.dev"},
		{Name: "compute-a", Address: "fsn-2.gregale.dev"},
	}}}
	if err := requireFleetKnownHosts(path, m, "", "", 22); err != nil {
		t.Fatal(err)
	}
	m.Fleet.Hosts = append(m.Fleet.Hosts, manifest.Host{Name: "compute-b", Address: "fsn-3.gregale.dev"})
	if err := requireFleetKnownHosts(path, m, "", "", 22); err == nil || !strings.Contains(err.Error(), "compute-b") {
		t.Fatalf("missing peer error = %v", err)
	}
}

func TestOverrideJoinHostVars_PreservesStorageContract(t *testing.T) {
	got := string(overrideJoinHostVars([]byte("faas_box_role: compute-only\n"), &deployJoinOptions{
		SSHHost:       "203.0.113.8",
		SSHUser:       "root",
		SSHPort:       22,
		StorageDevice: "/dev/disk/by-id/scsi-0Google_PersistentDisk_data",
		FormatStorage: true,
	}))
	for _, want := range []string{
		`faas_storage_device: "/dev/disk/by-id/scsi-0Google_PersistentDisk_data"`,
		"faas_storage_format: true",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("host vars missing %q:\n%s", want, got)
		}
	}
}

func TestValidateSharedStorageEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "storage.env")
	valid := "FAAS_STORAGE_BACKEND=oci\n" +
		"FAAS_STORAGE_LOCAL_PREFIXES=none\n" +
		"FAAS_REQUIRE_SHARED_ARTIFACTS=1\n" +
		"FAAS_STORAGE_CACHE_SERVE_STALE=0\n" +
		"FAAS_OCI_REGISTRY=https://registry.example\n"
	if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedStorageEnv(path, false); err != nil {
		t.Fatalf("valid storage env rejected: %v", err)
	}
	gcsMigration := "FAAS_STORAGE_BACKEND=gcs\n" +
		"FAAS_GCS_BUCKET=gregale-artifacts-test\n" +
		"FAAS_STORAGE_FALLBACK_BACKEND=oci\n" +
		"FAAS_OCI_REGISTRY=https://registry.example\n" +
		"FAAS_STORAGE_LOCAL_PREFIXES=none\n" +
		"FAAS_REQUIRE_SHARED_ARTIFACTS=1\n" +
		"FAAS_STORAGE_CACHE_SERVE_STALE=0\n"
	if err := os.WriteFile(path, []byte(gcsMigration), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedStorageEnv(path, false); err != nil {
		t.Fatalf("valid GCS migration env rejected: %v", err)
	}
	s3Env := "FAAS_STORAGE_BACKEND=s3\n" +
		"FAAS_S3_BUCKET=gregale-artifacts-bhs\n" +
		"FAAS_S3_ENDPOINT=https://s3.bhs.io.cloud.ovh.net\n" +
		"FAAS_S3_REGION=bhs\n" +
		"FAAS_S3_ACCESS_KEY_ID=AK\n" +
		"FAAS_S3_SECRET_ACCESS_KEY=SK\n" +
		"FAAS_STORAGE_FALLBACK_BACKEND=gcs\n" +
		"FAAS_GCS_BUCKET=gregale-artifacts-test\n" +
		"FAAS_STORAGE_LOCAL_PREFIXES=none\n" +
		"FAAS_REQUIRE_SHARED_ARTIFACTS=1\n" +
		"FAAS_STORAGE_CACHE_SERVE_STALE=0\n"
	if err := os.WriteFile(path, []byte(s3Env), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedStorageEnv(path, false); err != nil {
		t.Fatalf("valid S3 env with GCS migration fallback rejected: %v", err)
	}
	for name, body := range map[string]string{
		"plain http endpoint":     strings.Replace(s3Env, "https://s3.bhs", "http://s3.bhs", 1),
		"no region":               strings.Replace(s3Env, "FAAS_S3_REGION=bhs\n", "", 1),
		"no secret":               strings.Replace(s3Env, "FAAS_S3_SECRET_ACCESS_KEY=SK\n", "", 1),
		"gcs fallback, no bucket": strings.Replace(s3Env, "FAAS_GCS_BUCKET=gregale-artifacts-test\n", "", 1),
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := validateSharedStorageEnv(path, false); err == nil {
			t.Fatalf("%s: invalid S3 storage env accepted", name)
		}
	}
	if err := os.WriteFile(path, []byte("FAAS_STORAGE_BACKEND=gcs\nFAAS_GCS_BUCKET=b-test\nFAAS_STORAGE_FALLBACK_BACKEND=gcs\nFAAS_STORAGE_LOCAL_PREFIXES=none\nFAAS_REQUIRE_SHARED_ARTIFACTS=1\nFAAS_STORAGE_CACHE_SERVE_STALE=0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedStorageEnv(path, false); err == nil {
		t.Fatal("gcs fallback under gcs accepted")
	}
	if err := os.WriteFile(path, []byte("FAAS_STORAGE_BACKEND=local\nFAAS_OCI_REGISTRY=https://registry.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedStorageEnv(path, false); err == nil || !strings.Contains(err.Error(), "BACKEND=oci") {
		t.Fatalf("local storage env error = %v", err)
	}
	if err := os.WriteFile(path, []byte("FAAS_STORAGE_BACKEND=oci\nFAAS_STORAGE_LOCAL_PREFIXES=snap/,base/\nFAAS_REQUIRE_SHARED_ARTIFACTS=1\nFAAS_STORAGE_CACHE_SERVE_STALE=0\nFAAS_OCI_REGISTRY=https://registry.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedStorageEnv(path, false); err == nil || !strings.Contains(err.Error(), "snap/") {
		t.Fatalf("snap prefix error = %v", err)
	}
	if err := os.WriteFile(path, []byte("FAAS_STORAGE_BACKEND=oci\nFAAS_STORAGE_LOCAL_PREFIXES=none\nFAAS_REQUIRE_SHARED_ARTIFACTS=1\nFAAS_STORAGE_CACHE_SERVE_STALE=0\nFAAS_OCI_REGISTRY=https://registry.example\nFAAS_STORAGE_CACHE_DIR=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedStorageEnv(path, false); err == nil || !strings.Contains(err.Error(), "CACHE_DIR") {
		t.Fatalf("empty cache dir error = %v", err)
	}
	if err := os.WriteFile(path, []byte("FAAS_STORAGE_BACKEND=oci\nFAAS_STORAGE_LOCAL_PREFIXES=none\nFAAS_REQUIRE_SHARED_ARTIFACTS=1\nFAAS_STORAGE_CACHE_SERVE_STALE=0\nFAAS_OCI_REGISTRY=https://registry.example\nFAAS_STORAGE_CACHE_DIR=/srv/custom-cache\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedStorageEnv(path, false); err == nil || !strings.Contains(err.Error(), "managed systemd units") {
		t.Fatalf("non-canonical cache path error = %v, want managed-unit guard", err)
	}
	if err := os.WriteFile(path, []byte("FAAS_STORAGE_BACKEND=oci\nFAAS_OCI_REGISTRY=https://registry.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedStorageEnv(path, false); err == nil || !strings.Contains(err.Error(), "LOCAL_PREFIXES=none") {
		t.Fatalf("incomplete strict contract error = %v", err)
	}
}

func TestValidateImagedStorageEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "imaged-storage.env")
	if err := os.WriteFile(path, []byte("FAAS_S3_ACCESS_KEY_ID=AK\nFAAS_S3_SECRET_ACCESS_KEY=SK\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateImagedStorageEnv(path, false); err != nil {
		t.Fatalf("valid S3 lifecycle env rejected: %v", err)
	}
	if err := os.WriteFile(path, []byte("FAAS_OCI_USERNAME=gregale-bot\nFAAS_OCI_PASSWORD=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateImagedStorageEnv(path, false); err != nil {
		t.Fatalf("valid lifecycle env rejected: %v", err)
	}
	for _, body := range []string{
		"FAAS_OCI_USERNAME=gregale-bot\n",
		"FAAS_OCI_USERNAME=gregale-bot\nFAAS_OCI_PASSWORD=secret\nFAAS_STORAGE_BACKEND=local\n",
		"FAAS_OCI_USERNAME=gregale-bot\nFAAS_OCI_PASSWORD=__SET_FROM_SECRET_STORE__\n",
		"FAAS_S3_ACCESS_KEY_ID=AK\n",
		"FAAS_OCI_USERNAME=gregale-bot\nFAAS_S3_SECRET_ACCESS_KEY=SK\n",
		"FAAS_S3_ACCESS_KEY_ID=AK\nFAAS_S3_SECRET_ACCESS_KEY=SK\nFAAS_OCI_PASSWORD=secret\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := validateImagedStorageEnv(path, false); err == nil {
			t.Fatalf("invalid lifecycle env accepted: %q", body)
		}
	}
}

func TestJoinStorageGrantsFromAnsibleVars(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, tc := range []struct {
		name, vars string
		flag, want bool
		wantErr    bool
	}{
		{name: "flag", flag: true, want: true},
		{name: "no vars file"},
		{name: "vars true", vars: "faas_storage_grants: true\n", want: true},
		{name: "vars string", vars: "faas_storage_grants: \"yes\"\n", wantErr: true},
		{name: "vars string bool", vars: "faas_storage_grants: \"true\"\n", want: true},
		{name: "vars false", vars: "faas_storage_grants: false\n"},
		{name: "vars absent", vars: "faas_other: 1\n"},
		{name: "vars json", vars: `{"faas_storage_grants": true}`, want: true},
		{name: "vars not bool", vars: "faas_storage_grants: [1]\n", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := deployJoinOptions{StorageGrants: tc.flag}
			if tc.vars != "" {
				opts.AnsibleVarsFile = write("vars.yml", tc.vars)
			}
			got, err := joinStorageGrants(opts)
			if (err != nil) != tc.wantErr || (err == nil && got != tc.want) {
				t.Fatalf("got %v, %v; want %v (err %v)", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestGrantableStorageEnvBackends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "storage.env")
	for backend, want := range map[string]bool{"s3": true, "gcs": true, "\"S3\"": true, "oci": false, "": false} {
		body := "FAAS_STORAGE_LOCAL_PREFIXES=none\n"
		if backend != "" {
			body += "FAAS_STORAGE_BACKEND=" + backend + "\n"
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := grantableStorageEnv(path, true); err != nil || got != want {
			t.Fatalf("backend %q: got %v, %v; want %v", backend, got, err, want)
		}
		if got, _ := grantableStorageEnv(path, false); got {
			t.Fatalf("backend %q: grantable without grants", backend)
		}
	}
}

func TestValidateSharedStorageEnvRefusesEmptyKeyLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "storage.env")
	body := "FAAS_STORAGE_BACKEND=s3\nFAAS_S3_BUCKET=gregale-artifacts-bhs\nFAAS_S3_ENDPOINT=https://s3.bhs.io.cloud.ovh.net\nFAAS_S3_REGION=bhs\n" +
		"FAAS_S3_ACCESS_KEY_ID=\nFAAS_S3_SECRET_ACCESS_KEY=\n" +
		"FAAS_STORAGE_LOCAL_PREFIXES=none\nFAAS_REQUIRE_SHARED_ARTIFACTS=1\nFAAS_STORAGE_CACHE_SERVE_STALE=0\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateSharedStorageEnv(path, true); err == nil || !strings.Contains(err.Error(), "set but empty") {
		t.Fatalf("empty key lines under grants: err = %v", err)
	}
}

func TestGrantedLifecycleSkip(t *testing.T) {
	dir := t.TempDir()
	storageEnv := filepath.Join(dir, "storage.env")
	lifecycleEnv := filepath.Join(dir, "imaged-storage.env")
	for _, tc := range []struct {
		name, backend, lifecycle string
		want                     bool
	}{
		{"empty on s3", "s3", "", true},
		{"comments only on gcs", "gcs", "# granted\n\n", true},
		{"empty on oci", "oci", "", false},
		{"keyed on s3", "s3", "FAAS_S3_ACCESS_KEY_ID=AK\nFAAS_S3_SECRET_ACCESS_KEY=SK\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(storageEnv, []byte("FAAS_STORAGE_BACKEND="+tc.backend+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(lifecycleEnv, []byte(tc.lifecycle), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, err := grantedLifecycleSkip(storageEnv, lifecycleEnv); err != nil || got != tc.want {
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestValidateStorageEnvUnderGrants(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "storage.env")
	imaged := filepath.Join(dir, "imaged-storage.env")
	keyless := "FAAS_STORAGE_BACKEND=s3\n" +
		"FAAS_S3_BUCKET=gregale-artifacts-bhs\n" +
		"FAAS_S3_ENDPOINT=https://s3.bhs.io.cloud.ovh.net\n" +
		"FAAS_S3_REGION=bhs\n" +
		"FAAS_STORAGE_LOCAL_PREFIXES=none\n" +
		"FAAS_REQUIRE_SHARED_ARTIFACTS=1\n" +
		"FAAS_STORAGE_CACHE_SERVE_STALE=0\n"
	for _, tc := range []struct {
		name, shared, imaged string
		grants, ok           bool
	}{
		{"keyless with grants", keyless, "", true, true},
		{"keyless without grants", keyless, "", false, false},
		{"half key with grants", keyless + "FAAS_S3_ACCESS_KEY_ID=AK\n", "", true, false},
		{"keyed with grants", keyless + "FAAS_S3_ACCESS_KEY_ID=AK\nFAAS_S3_SECRET_ACCESS_KEY=SK\n", "FAAS_S3_ACCESS_KEY_ID=AK\nFAAS_S3_SECRET_ACCESS_KEY=SK\n", true, true},
		{"half imaged pair with grants", keyless, "FAAS_S3_ACCESS_KEY_ID=AK\n", true, false},
		{"imaged topology with grants", keyless, "FAAS_STORAGE_BACKEND=s3\n", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(shared, []byte(tc.shared), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(imaged, []byte(tc.imaged), 0o600); err != nil {
				t.Fatal(err)
			}
			err := validateSharedStorageEnv(shared, tc.grants)
			if err == nil {
				err = validateImagedStorageEnv(imaged, tc.grants)
			}
			if (err == nil) != tc.ok {
				t.Fatalf("grants=%v: err = %v, want ok=%v", tc.grants, err, tc.ok)
			}
		})
	}
}

func TestScopeDoctorNodes_IsNodeLocal(t *testing.T) {
	rows := []releaseinstall.ComputeNodeRow{
		{Name: "fsn-2.faas"},
		{Name: "fsn-3.faas"},
	}
	scoped, found := scopeDoctorNodes(rows, "fsn-3.faas")
	if !found || len(scoped) != 1 || scoped[0].Name != "fsn-3.faas" {
		t.Fatalf("scopeDoctorNodes = %#v, found=%v", scoped, found)
	}
	if scoped, found := scopeDoctorNodes(rows, "missing.faas"); found || len(scoped) != 0 {
		t.Fatalf("missing node scope = %#v, found=%v; want not found", scoped, found)
	}
}

func TestReleaseAssetPath_FindsCanonicalSibling(t *testing.T) {
	dir := t.TempDir()
	tarball := filepath.Join(dir, releaseTarballName)
	if err := os.WriteFile(filepath.Join(dir, releaseSigName), []byte("sig"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := releaseAssetPath(tarball, releaseSigName)
	if err != nil {
		t.Fatalf("releaseAssetPath: %v", err)
	}
	if got != filepath.Join(dir, releaseSigName) {
		t.Errorf("path = %q", got)
	}
}

func TestCopyTrustBundleNeverCopiesCAKey(t *testing.T) {
	source := t.TempDir()
	caCert, caKey, err := pki.EnsureCA(source, false)
	if err != nil {
		t.Fatal(err)
	}
	extra := pki.AltNames{DNSNames: []string{"fsn-2.gregale.dev"}}
	for _, role := range pki.RolesForBox(roleComputeOnly) {
		var err error
		if pki.RoleUsesNodeIdentity(role) {
			err = pki.EnsureLeafWithCNAndSANs(source, role, "fsn-2.faas", caCert, caKey, false, extra)
		} else {
			err = pki.EnsureLeafWithSANs(source, role, caCert, caKey, false, extra)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	destination := filepath.Join(t.TempDir(), "trust")
	if err := copyTrustBundle(source, destination, roleComputeOnly, extra, "fsn-2.faas"); err != nil {
		t.Fatalf("copyTrustBundle: %v", err)
	}
	if _, err := os.Stat(filepath.Join(destination, "ca", "ca.key")); !os.IsNotExist(err) {
		t.Fatalf("destination CA key stat = %v, want not exist", err)
	}
	if _, err := os.Stat(filepath.Join(destination, "ca", "ca.crt")); err != nil {
		t.Fatalf("destination CA cert: %v", err)
	}
}

func TestCopyTrustBundleIssuesMissingEndpointSANLocally(t *testing.T) {
	source := t.TempDir()
	caCert, caKey, err := pki.EnsureCA(source, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range pki.RolesForBox(roleComputeOnly) {
		if err := pki.EnsureLeaf(source, role, caCert, caKey, false); err != nil {
			t.Fatal(err)
		}
	}
	destination := filepath.Join(t.TempDir(), "trust")
	extra := pki.AltNames{DNSNames: []string{"fsn-3.gregale.dev"}}
	if err := copyTrustBundle(source, destination, roleComputeOnly, extra, "fsn-2.faas"); err != nil {
		t.Fatalf("copyTrustBundle: %v", err)
	}
	if err := pki.ValidateTrustBundleForNode(destination, roleComputeOnly, extra, "fsn-2.faas"); err != nil {
		t.Fatalf("destination trust bundle: %v", err)
	}
	if _, err := os.Stat(filepath.Join(destination, "ca", "ca.key")); !os.IsNotExist(err) {
		t.Fatalf("destination CA key stat = %v, want not exist", err)
	}
}

func TestVerifyAndActivateJoinedNodeUsesControlPlaneRow(t *testing.T) {
	st := state.NewMemStore()
	role := roleComputeOnly
	release := "abcdef"
	hash := "sha256:" + strings.Repeat("a", 64)
	certificate := "-----BEGIN CERTIFICATE-----\njoined-node\n-----END CERTIFICATE-----"
	fingerprint := strings.Repeat("b", 64)
	staleHeartbeat := time.Now().Add(-48 * time.Hour)
	row, err := st.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
		Name:            "fsn-2.faas",
		TargetURL:       "tcp://fsn-2.gregale.dev:50051",
		Role:            &role,
		ReleaseID:       &release,
		ManifestHash:    &hash,
		HostCertificate: &certificate,
		CertFingerprint: &fingerprint,
		LastHeartbeatAt: staleHeartbeat,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetComputeNodeActive(context.Background(), row.ID, false); err != nil {
		t.Fatal(err)
	}
	old := computeNodesStoreOpener
	t.Cleanup(func() { computeNodesStoreOpener = old })
	computeNodesStoreOpener = func() (state.Store, func(), error) { return st, func() {}, nil }
	report := &deployJoinReport{DatabaseNode: "fsn-2.faas", ReleaseGitSHA: release}
	if err := verifyAndActivateJoinedNode(context.Background(), report, hash); err != nil {
		t.Fatalf("verifyAndActivateJoinedNode: %v", err)
	}
	got, err := st.ComputeNodeByName(context.Background(), "fsn-2.faas")
	if err != nil || !got.Active || !got.LastHeartbeatAt.After(staleHeartbeat) {
		t.Fatalf("row after activation = %#v, err=%v", got, err)
	}
}

func TestVerifyAndActivateJoinedNodeRejectsUnstampedIdentity(t *testing.T) {
	st := state.NewMemStore()
	role := roleComputeOnly
	release := "abcdef"
	hash := "sha256:" + strings.Repeat("a", 64)
	row, err := st.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
		Name:         "fsn-2.faas",
		TargetURL:    "tcp://fsn-2.gregale.dev:50051",
		Role:         &role,
		ReleaseID:    &release,
		ManifestHash: &hash,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetComputeNodeActive(context.Background(), row.ID, false); err != nil {
		t.Fatal(err)
	}
	old := computeNodesStoreOpener
	t.Cleanup(func() { computeNodesStoreOpener = old })
	computeNodesStoreOpener = func() (state.Store, func(), error) { return st, func() {}, nil }
	report := &deployJoinReport{DatabaseNode: "fsn-2.faas", ReleaseGitSHA: release}
	if err := verifyAndActivateJoinedNode(context.Background(), report, hash); err == nil || !strings.Contains(err.Error(), "host_certificate is empty") {
		t.Fatalf("verifyAndActivateJoinedNode error = %v, want unstamped identity guard", err)
	}
}

func TestDeactivateJoinedNodeReturnsActivatedRowToDrained(t *testing.T) {
	st := state.NewMemStore()
	role := roleComputeOnly
	row, err := st.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
		Name:      "fsn-2.faas",
		TargetURL: "tcp://fsn-2.gregale.dev:50051",
		Role:      &role,
	})
	if err != nil {
		t.Fatal(err)
	}
	old := computeNodesStoreOpener
	t.Cleanup(func() { computeNodesStoreOpener = old })
	computeNodesStoreOpener = func() (state.Store, func(), error) { return st, func() {}, nil }
	if err := deactivateJoinedNode(context.Background(), &deployJoinReport{DatabaseNode: row.Name}); err != nil {
		t.Fatal(err)
	}
	got, err := st.ComputeNodeByName(context.Background(), row.Name)
	if err != nil || got.Active {
		t.Fatalf("row after re-drain = %#v, err=%v", got, err)
	}
}

func TestDeployJoinApply_RendersProviderConnectionOverride(t *testing.T) {
	manifestPath := splitboxJoinManifest(t)
	repo := t.TempDir()
	ansibleDir := filepath.Join(repo, "deploy", "ansible")
	if err := os.MkdirAll(ansibleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ansibleDir, "node_join.yml"), []byte("---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ansibleDir, "bootstrap.yml"), []byte("---\n- hosts: compute_nodes\n  roles:\n    - role: compute\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ansibleDir, "requirements.yml"), []byte("---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"group_vars", "roles/_shared", "roles/compute", "roles/postgres_capacity", "roles/nftables", "roles/control_plane_peer_access"} {
		if err := os.MkdirAll(filepath.Join(ansibleDir, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ansibleDir, "node_join_control_plane.yml"), []byte("---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	artifactDir := t.TempDir()
	tarball := filepath.Join(artifactDir, releaseTarballName)
	if err := os.WriteFile(tarball, []byte("tarball"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{releaseSigName, releaseSBOMName} {
		if err := os.WriteFile(filepath.Join(artifactDir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bootstrap := filepath.Join(artifactDir, "gregalectl")
	cosign := filepath.Join(artifactDir, "cosign")
	for _, path := range []string{bootstrap, cosign} {
		if err := os.WriteFile(path, []byte("binary"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	standInCosign(t, cosign)
	computeDBEnv := filepath.Join(artifactDir, "compute-db.env")
	if err := os.WriteFile(computeDBEnv, []byte("DATABASE_URL=postgres://faas@example/faas\nFAAS_VMMD_DBURL=postgres://faas@example/faas\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	storageEnv := filepath.Join(artifactDir, "storage.env")
	if err := os.WriteFile(storageEnv, []byte("FAAS_STORAGE_BACKEND=oci\nFAAS_STORAGE_LOCAL_PREFIXES=none\nFAAS_REQUIRE_SHARED_ARTIFACTS=1\nFAAS_STORAGE_CACHE_SERVE_STALE=0\nFAAS_OCI_REGISTRY=https://registry.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	imagedStorageEnv := filepath.Join(artifactDir, "imaged-storage.env")
	if err := os.WriteFile(imagedStorageEnv, []byte("FAAS_OCI_USERNAME=gregale-bot\nFAAS_OCI_PASSWORD=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runtimeBasesEnv := filepath.Join(artifactDir, "runtime-bases.env")
	if err := os.WriteFile(runtimeBasesEnv, []byte(
		"FAAS_DEPLOY_BASE_REF_MINIMAL=ghcr.io/example/base-minimal@sha256:0000000000000000000000000000000000000000000000000000000000000000\n"+
			"FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT=ghcr.io/example/base-debian-parent@sha256:7777777777777777777777777777777777777777777777777777777777777777\n"+
			"FAAS_DEPLOY_BASE_REF_NODE22=ghcr.io/example/runner-node22@sha256:1111111111111111111111111111111111111111111111111111111111111111\n"+"FAAS_DEPLOY_BASE_REF_PYTHON312=ghcr.io/example/runner-python312@sha256:2222222222222222222222222222222222222222222222222222222222222222\n"+"FAAS_DEPLOY_BASE_REF_GO124=ghcr.io/example/runner-go124@sha256:3333333333333333333333333333333333333333333333333333333333333333\n"+"FAAS_DEPLOY_BASE_REF_GO124_ALPINE=ghcr.io/example/runner-go124-alpine@sha256:4444444444444444444444444444444444444444444444444444444444444444\n"+"FAAS_DEPLOY_BASE_REF_NODE24=ghcr.io/example/runner-node24@sha256:5555555555555555555555555555555555555555555555555555555555555555\n"+"FAAS_DEPLOY_BASE_REF_PYTHON313=ghcr.io/example/runner-python313@sha256:6666666666666666666666666666666666666666666666666666666666666666\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fleetIdentity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	fleetAgeKey := filepath.Join(artifactDir, "fleet.age")
	fleetAgeRecipient := filepath.Join(artifactDir, "fleet.age.pub")
	if err := os.WriteFile(fleetAgeKey, []byte(fleetIdentity.String()), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fleetAgeRecipient, []byte(fleetIdentity.Recipient().String()), 0o444); err != nil {
		t.Fatal(err)
	}
	signKey := filepath.Join(artifactDir, "sign.key")
	verifyKey := filepath.Join(artifactDir, "sign-pub.pem")
	for _, path := range []string{signKey, verifyKey} {
		if err := os.WriteFile(path, []byte("key"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pkiDir := filepath.Join(artifactDir, "pki")
	caCertObj, caKeyObj, err := pki.EnsureCA(pkiDir, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range pki.RolesForBox(roleComputeOnly) {
		var err error
		if pki.RoleUsesNodeIdentity(role) {
			err = pki.EnsureLeafWithCNAndSANs(pkiDir, role, "fsn-2.faas", caCertObj, caKeyObj, false, pki.AltNames{DNSNames: []string{"fsn-2.gregale.dev"}})
		} else {
			err = pki.EnsureLeafWithSANs(pkiDir, role, caCertObj, caKeyObj, false, pki.AltNames{DNSNames: []string{"fsn-2.gregale.dev"}})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	_, caKey := pki.CARoot(pkiDir)
	if err := os.Remove(caKey); err != nil {
		t.Fatal(err)
	}

	oldRunner := ansiblePlaybookRunner
	oldVerifier := joinControlPlaneVerifier
	oldRegistrar := joinReleaseBundleRegistrar
	oldLookup := joinPrivateAddressLookup
	oldProbe := joinBootstrapContractProbe
	t.Cleanup(func() {
		ansiblePlaybookRunner = oldRunner
		joinControlPlaneVerifier = oldVerifier
		joinReleaseBundleRegistrar = oldRegistrar
		joinPrivateAddressLookup = oldLookup
		joinBootstrapContractProbe = oldProbe
	})
	contractCurrent, probedContract := true, ""
	joinBootstrapContractProbe = func(_ context.Context, _ string, _ []string, _, want, _ string) (bool, error) {
		probedContract = want
		return contractCurrent, nil
	}
	joinControlPlaneVerifier = func(context.Context, *deployJoinReport, string) error { return nil }
	registrations := 0
	joinReleaseBundleRegistrar = func(context.Context, string, string, string) error {
		registrations++
		return nil
	}
	joinPrivateAddressLookup = func(_ context.Context, _, host string) ([]net.IP, error) {
		switch host {
		case "fsn-1.gregale.dev":
			return []net.IP{net.ParseIP("10.42.0.1")}, nil
		case "fsn-2.gregale.dev":
			return []net.IP{net.ParseIP("10.42.0.2")}, nil
		default:
			return nil, fmt.Errorf("unexpected private host %s", host)
		}
	}
	var calls [][]string
	var rolloutOverlap float64
	ansiblePlaybookRunner = func(_ context.Context, _ string, args []string) error {
		calls = append(calls, append([]string(nil), args...))
		inventory := ""
		for i := range args {
			if args[i] == "-i" && i+1 < len(args) {
				inventory = args[i+1]
			}
			if args[i] == "-e" && i+1 < len(args) && strings.HasSuffix(args[i+1], "join-vars.json") {
				body, err := os.ReadFile(strings.TrimPrefix(args[i+1], "@"))
				if err != nil {
					return err
				}
				var vars map[string]any
				if err := json.Unmarshal(body, &vars); err != nil {
					return err
				}
				rolloutOverlap, _ = vars["faas_postgres_rollout_overlap_nodes"].(float64)
			}
		}
		if inventory == "" {
			return fmt.Errorf("fake runner: missing inventory")
		}
		hostVars, err := os.ReadFile(filepath.Join(filepath.Dir(inventory), "host_vars", "fsn-2.yml"))
		if err != nil {
			return err
		}
		body := string(hostVars)
		if !strings.Contains(body, `ansible_host: "203.0.113.27"`) {
			return fmt.Errorf("provider SSH address missing from generated host vars:\n%s", body)
		}
		if !strings.Contains(body, `faas_vmmd_target_url: "tcp://fsn-2.gregale.dev:50051"`) {
			return fmt.Errorf("stable runtime endpoint was overwritten:\n%s", body)
		}
		return nil
	}

	report, err := deployJoinValidate(deployJoinOptions{
		ManifestFile:            manifestPath,
		Node:                    "fsn-2",
		SSHHost:                 "203.0.113.27",
		ReleaseTarball:          tarball,
		BootstrapBinary:         bootstrap,
		CosignBinary:            cosign,
		PKISource:               pkiDir,
		SignKeySource:           signKey,
		VerifyKeySource:         verifyKey,
		ComputeDBEnvSource:      computeDBEnv,
		StorageEnvSource:        storageEnv,
		ImagedStorageEnvSource:  imagedStorageEnv,
		RuntimeBasesEnvSource:   runtimeBasesEnv,
		FleetAgeKeySource:       fleetAgeKey,
		FleetAgeRecipientSource: fleetAgeRecipient,
		RepoRoot:                repo,
		PostgresOverlapNodes:    4,
		SkipFleetPreflight:      true,
	})
	if err != nil {
		t.Fatalf("deployJoinValidate: %v", err)
	}

	// Retired keys (ADR-20261109170000): node_join.yml removes them from the
	// node, so the join no longer needs sign.key or fleet.age, and still
	// needs both while they are not retired.
	withoutKeys := deployJoinOptions{
		ManifestFile:            manifestPath,
		Node:                    "fsn-2",
		SSHHost:                 "203.0.113.27",
		ReleaseTarball:          tarball,
		BootstrapBinary:         bootstrap,
		CosignBinary:            cosign,
		PKISource:               pkiDir,
		VerifyKeySource:         verifyKey,
		ComputeDBEnvSource:      computeDBEnv,
		StorageEnvSource:        storageEnv,
		ImagedStorageEnvSource:  imagedStorageEnv,
		RuntimeBasesEnvSource:   runtimeBasesEnv,
		FleetAgeRecipientSource: fleetAgeRecipient,
		RepoRoot:                repo,
		PostgresOverlapNodes:    4,
		SkipFleetPreflight:      true,
	}
	if _, err := deployJoinValidate(withoutKeys); err == nil || !strings.Contains(err.Error(), "is required for apply") {
		t.Fatalf("unretired keys missing: err = %v, want a required-for-apply refusal", err)
	}
	retiredVars := filepath.Join(artifactDir, "ansible-vars.yml")
	if err := os.WriteFile(retiredVars, []byte("faas_compute_sign_key_retired: true\nfaas_compute_fleet_key_retired: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withoutKeys.AnsibleVarsFile = retiredVars
	if _, err := deployJoinValidate(withoutKeys); err != nil {
		t.Fatalf("retired keys missing: deployJoinValidate: %v", err)
	}
	signOnly := withoutKeys
	if err := os.WriteFile(filepath.Join(artifactDir, "sign-only.yml"), []byte("faas_compute_sign_key_retired: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	signOnly.AnsibleVarsFile = filepath.Join(artifactDir, "sign-only.yml")
	if _, err := deployJoinValidate(signOnly); err == nil || !strings.Contains(err.Error(), "--fleet-age-key is required for apply") {
		t.Fatalf("fleet key not retired: err = %v, want --fleet-age-key refusal", err)
	}

	applyOpts := deployJoinOptions{
		ManifestFile:            manifestPath,
		Node:                    "fsn-2",
		SSHHost:                 "203.0.113.27",
		SSHUser:                 "root",
		SSHPort:                 22,
		ReleaseTarball:          tarball,
		BootstrapBinary:         bootstrap,
		CosignBinary:            cosign,
		PKISource:               pkiDir,
		SignKeySource:           signKey,
		VerifyKeySource:         verifyKey,
		ComputeDBEnvSource:      computeDBEnv,
		StorageEnvSource:        storageEnv,
		ImagedStorageEnvSource:  imagedStorageEnv,
		RuntimeBasesEnvSource:   runtimeBasesEnv,
		FleetAgeKeySource:       fleetAgeKey,
		FleetAgeRecipientSource: fleetAgeRecipient,
		RepoRoot:                repo,
		PostgresOverlapNodes:    4,
		SkipFleetPreflight:      true,
	}
	if code, err := deployJoinApply(&applyOpts, &report); err != nil || code != 0 {
		t.Fatalf("deployJoinApply: code=%d err=%v", code, err)
	}
	if len(calls) != 3 {
		t.Fatalf("Ansible calls = %d, want control-plane convergence, limited join, and baseline acceptance", len(calls))
	}
	if rolloutOverlap != 4 {
		t.Fatalf("faas_postgres_rollout_overlap_nodes = %v, want 4", rolloutOverlap)
	}
	controlPlane := strings.Join(calls[0], " ")
	if !strings.Contains(controlPlane, "--limit control_plane") || !strings.Contains(controlPlane, "node_join_control_plane.yml") {
		t.Fatalf("Ansible args missing control-plane limit/playbook: %v", calls[0])
	}
	joined := strings.Join(calls[1], " ")
	if !strings.Contains(joined, "--limit fsn-2") || !strings.Contains(joined, "node_join.yml") {
		t.Fatalf("Ansible args missing node limit/playbook: %v", calls[1])
	}
	accepted := strings.Join(calls[2], " ")
	if !strings.Contains(accepted, "--limit fsn-2") || !strings.Contains(accepted, "node_join_accept_release.yml") {
		t.Fatalf("Ansible args missing post-activation baseline acceptance: %v", calls[2])
	}
	if !report.Applied {
		t.Fatal("apply report was not marked applied")
	}
	if registrations != 1 {
		t.Fatalf("full rollout release registrations = %d, want 1", registrations)
	}

	calls = nil
	prepareOpts := applyOpts
	prepareOpts.RolloutPhase = joinRolloutPrepare
	prepareReport := report
	prepareReport.Applied = false
	prepareReport.Prepared = false
	if code, err := deployJoinApply(&prepareOpts, &prepareReport); err != nil || code != 0 {
		t.Fatalf("prepare deployJoinApply: code=%d err=%v", code, err)
	}
	if len(calls) != 1 || !strings.Contains(strings.Join(calls[0], " "), "node_join.yml") {
		t.Fatalf("prepare Ansible calls = %v, want only node preparation", calls)
	}
	if !prepareReport.Prepared || prepareReport.Applied {
		t.Fatalf("prepare report = %#v, want prepared but not applied", prepareReport)
	}
	if registrations != 1 {
		t.Fatalf("preparation registered the shared release bundle; registrations=%d", registrations)
	}

	// The same complete inputs with a cosign that is not the pinned build:
	// node join would stage it as the host's release and provenance verifier.
	pinnedCosignSHA256 = releaseinstall.PinnedCosignSHA256
	if _, err := deployJoinValidate(applyOpts); err == nil || !strings.Contains(err.Error(), "--cosign-binary") ||
		!strings.Contains(err.Error(), releaseinstall.PinnedCosignSHA256) {
		t.Fatalf("unpinned cosign error = %v", err)
	}

	calls = nil
	activateOpts := applyOpts
	activateOpts.RolloutPhase = joinRolloutActivate
	activateReport := report
	activateReport.Applied = false
	activateReport.Prepared = false
	if code, err := deployJoinApply(&activateOpts, &activateReport); err != nil || code != 0 {
		t.Fatalf("activate deployJoinApply: code=%d err=%v", code, err)
	}
	if len(calls) != 3 {
		t.Fatalf("activation Ansible calls = %d, want control-plane, node activation, and baseline acceptance", len(calls))
	}
	activationArgs := calls[1]
	joinedActivation := strings.Join(activationArgs, " ")
	if !strings.Contains(joinedActivation, "--start-at-task Verify the prepared rollout marker") {
		t.Fatalf("activation does not start from the prepared marker: %v", activationArgs)
	}
	if activationArgs[len(activationArgs)-1] != filepath.Join(ansibleDir, "node_join.yml") {
		t.Fatalf("activation playbook must follow Ansible options: %v", activationArgs)
	}
	if !activateReport.Applied {
		t.Fatal("activation report was not marked applied")
	}
	if registrations != 2 {
		t.Fatalf("activation release registrations = %d, want one additional registration", registrations)
	}
	if !strings.HasPrefix(probedContract, "sha256:") || activateReport.RolesConverged {
		t.Fatalf("current-contract activation probed %q, RolesConverged=%v", probedContract, activateReport.RolesConverged)
	}

	// ADR-20261025095348: a stale contract was prepared without role convergence, so
	// activation runs the playbook from the top and converges roles first.
	calls = nil
	contractCurrent = false
	staleReport := report
	staleReport.Applied = false
	staleReport.Prepared = false
	if code, err := deployJoinApply(&activateOpts, &staleReport); err != nil || code != 0 {
		t.Fatalf("stale-contract activate deployJoinApply: code=%d err=%v", code, err)
	}
	if len(calls) != 3 {
		t.Fatalf("stale-contract activation Ansible calls = %d, want control-plane, node activation, and baseline acceptance", len(calls))
	}
	if joined := strings.Join(calls[1], " "); strings.Contains(joined, "--start-at-task") || !strings.Contains(joined, "node_join.yml") {
		t.Fatalf("stale-contract activation must run node_join.yml from the top: %v", calls[1])
	}
	if !staleReport.RolesConverged || !staleReport.Applied {
		t.Fatalf("stale-contract activation report = %#v, want roles converged and applied", staleReport)
	}

	// Converging roles needs the peers' private addresses, which only the fleet
	// preflight caches; the activation job never ran it (rc.314 fsn-2).
	for _, tc := range []struct {
		current bool
		want    []string
	}{
		{current: false, want: []string{"node_join_control_plane.yml", "preflight.yml", "node_join.yml", "node_join_accept_release.yml"}},
		{current: true, want: []string{"node_join_control_plane.yml", "node_join.yml", "node_join_accept_release.yml"}},
	} {
		calls = nil
		contractCurrent = tc.current
		preflightOpts := activateOpts
		preflightOpts.SkipFleetPreflight = false
		preflightReport := report
		preflightReport.Applied = false
		if code, err := deployJoinApply(&preflightOpts, &preflightReport); err != nil || code != 0 {
			t.Fatalf("activate (current=%v) deployJoinApply: code=%d err=%v", tc.current, code, err)
		}
		var playbooks []string
		for _, call := range calls {
			playbooks = append(playbooks, filepath.Base(call[len(call)-1]))
		}
		if !slices.Equal(playbooks, tc.want) {
			t.Fatalf("activation (current contract=%v) playbooks = %v, want %v", tc.current, playbooks, tc.want)
		}
	}
}
