// adr: 1343 — the app edge on compute nodes: unit, role and firewall contract.
package daemonunitspec

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// The edge is gatewayd-public with a compute node's dependencies and
// listeners. Everything else, the hardening above all, must stay identical
// to the control-plane unit it is derived from.
func TestUnitGatewaydPublicEdgeMatchesControlPlaneHardening(t *testing.T) {
	edge, public := UnitGatewaydPublicEdge(), UnitGatewaydPublic()
	for _, deps := range [][]string{edge.After, edge.Wants, edge.Requires} {
		for _, dep := range deps {
			if dep == "postgresql.service" || dep == "faas-apid.service" {
				t.Errorf("edge depends on %s, which a compute node does not run", dep)
			}
		}
	}
	env := map[string]string{}
	for _, kv := range edge.Environment {
		env[kv.Key] = kv.Value
	}
	for key, want := range map[string]string{
		"FAAS_PUBLIC_EDGE_MODE":          "compute",
		"FAAS_GATEWAYD_PUBLIC_ROLE":      "compute-only",
		"FAAS_PUBLIC_LISTEN_ADDR":        "127.0.0.1:8090",
		"FAAS_TRUSTED_INGRESS_CIDRS":     "127.0.0.0/8,::1/128",
		"FAAS_OTEL_SPANS_WRITER_ENABLED": "false",
	} {
		if env[key] != want {
			t.Errorf("edge %s = %q, want %q", key, env[key], want)
		}
	}
	for _, key := range []string{"FAAS_OBJECT_STORAGE_CONFIG", "FAAS_INTERNAL_TARGET", "FAAS_COMPUTE_GATEWAY_DISCOVERY"} {
		if _, ok := env[key]; ok {
			t.Errorf("edge sets %s, which only the control-plane edge reads", key)
		}
	}
	if strings.Contains(edge.EnvironmentFile, "object-storage") {
		t.Errorf("edge loads object-storage credentials: %s", edge.EnvironmentFile)
	}

	// Blank the fields the edge overrides; the rest must be equal.
	edge.Description, public.Description = "", ""
	edge.After, public.After = nil, nil
	edge.Wants, public.Wants = nil, nil
	edge.Requires, public.Requires = nil, nil
	edge.EnvironmentFile, public.EnvironmentFile = "", ""
	edge.Environment, public.Environment = nil, nil
	if !reflect.DeepEqual(edge, public) {
		t.Errorf("edge unit drifted from gatewayd-public beyond its compute-node overrides:\nedge   %+v\npublic %+v", edge, public)
	}
}

// The socket, the unit's declared listener and the registry probe name the
// same address, which must not be gatewayd-internal's 8080 on the same node.
func TestGatewaydPublicEdgeSocketMatchesUnitAndProbe(t *testing.T) {
	root := repoRoot(t)
	socket, err := os.ReadFile(filepath.Join(root, "deploy", "ansible", "roles", "gatewayd_public_edge_service", "files", "faas-gatewayd-public-edge.socket"))
	if err != nil {
		t.Fatal(err)
	}
	listen := regexp.MustCompile(`(?m)^ListenStream=(\S+)$`).FindStringSubmatch(string(socket))
	if listen == nil {
		t.Fatal("edge socket has no ListenStream")
	}
	if !strings.Contains(string(socket), "FileDescriptorName=public\n") {
		t.Error("edge socket must hand gatewayd-public the fd it looks up by name (public)")
	}
	var unitListen string
	for _, kv := range UnitGatewaydPublicEdge().Environment {
		if kv.Key == "FAAS_PUBLIC_LISTEN_ADDR" {
			unitListen = kv.Value
		}
	}
	var probe string
	for _, entry := range OptionalRegistry {
		if entry.Name == "gatewayd-public-edge" {
			probe = entry.Lifecycle.ProbeTarget
			if entry.Role != RoleComputeOnly {
				t.Errorf("gatewayd-public-edge role = %s, want %s", entry.Role, RoleComputeOnly)
			}
		}
	}
	if listen[1] != unitListen || listen[1] != probe {
		t.Errorf("socket %s, unit %s and probe %s disagree", listen[1], unitListen, probe)
	}
	if strings.HasSuffix(listen[1], ":8080") {
		t.Error("edge socket collides with gatewayd-internal's 8080 on a compute node")
	}
}

func TestGatewaydPublicEdgeRoleContract(t *testing.T) {
	root := repoRoot(t)
	roleDir := filepath.Join(root, "deploy", "ansible", "roles", "gatewayd_public_edge_service")
	read := func(rel string) string {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(roleDir, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}

	var defaults struct {
		Enabled bool              `yaml:"faas_edge_on_compute_nodes"`
		Version string            `yaml:"faas_cloudflared_version"`
		SHA256  map[string]string `yaml:"faas_cloudflared_sha256"`
		Token   string            `yaml:"faas_cloudflared_token_path"`
		Grace   string            `yaml:"faas_cloudflared_grace_period"`
		Stop    string            `yaml:"faas_cloudflared_stop_timeout"`
	}
	if err := yaml.Unmarshal([]byte(read("defaults/main.yml")), &defaults); err != nil {
		t.Fatal(err)
	}
	grace, graceErr := time.ParseDuration(defaults.Grace)
	stop, stopErr := time.ParseDuration(defaults.Stop)
	if graceErr != nil || stopErr != nil || stop <= grace || grace < 25*time.Second {
		t.Errorf("connector grace %q / stop timeout %q: the grace must cover the edge's 25 s drain and systemd must outwait it", defaults.Grace, defaults.Stop)
	}
	if err := yaml.Unmarshal([]byte(read("defaults/main.yml")), &defaults); err != nil {
		t.Fatal(err)
	}
	if defaults.Enabled {
		t.Error("the edge must default off; the manifest turns it on per cell")
	}
	// --token-file arrived in cloudflared 2025.4.0.
	var year, month, patch int
	if n, err := fmt.Sscanf(defaults.Version, "%d.%d.%d", &year, &month, &patch); err != nil || n != 3 || year*100+month < 202504 {
		t.Errorf("cloudflared version %q is not a pinned release with --token-file", defaults.Version)
	}
	sha := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, arch := range []string{"amd64", "arm64"} {
		if !sha.MatchString(defaults.SHA256[arch]) {
			t.Errorf("cloudflared %s checksum %q is not a SHA-256", arch, defaults.SHA256[arch])
		}
	}

	main := flattenRoleTasks("main.yml", loadYAMLList(t, filepath.Join(roleDir, "tasks", "main.yml")))
	gates := map[string]string{}
	for _, task := range main {
		if file, ok := task.body["ansible.builtin.include_tasks"].(string); ok {
			gates[file], _ = task.body["when"].(string)
		}
	}
	if gates["enable.yml"] != "faas_edge_on_compute_nodes | bool" || gates["disable.yml"] != "not (faas_edge_on_compute_nodes | bool)" {
		t.Errorf("enable/disable are not gated on the manifest switch: %v", gates)
	}

	installed := map[string]bool{}
	var checksum string
	var contents []string
	enable := flattenRoleTasks("enable.yml", loadYAMLList(t, filepath.Join(roleDir, "tasks", "enable.yml")))
	for _, task := range enable {
		if args, ok := task.body["ansible.builtin.get_url"].(map[string]any); ok {
			checksum, _ = args["checksum"].(string)
		}
		for _, module := range []string{"ansible.builtin.copy", "ansible.builtin.template"} {
			args, ok := task.body[module].(map[string]any)
			if !ok {
				continue
			}
			dest, _ := args["dest"].(string)
			if strings.Contains(dest, "{{ item }}") {
				for _, item := range task.body["loop"].([]any) {
					installed[strings.ReplaceAll(dest, "{{ item }}", item.(string))] = true
				}
			} else if strings.HasPrefix(dest, "/etc/systemd/system/") {
				installed[dest] = true
			}
			if content, ok := args["content"].(string); ok {
				contents = append(contents, content)
			}
		}
		if args, ok := task.body["ansible.builtin.systemd_service"].(map[string]any); ok && args["state"] == "started" {
			if when, _ := task.body["when"].(string); !strings.Contains(when, "faas_join_defer_service_handlers") {
				t.Error("the edge starts during a node join that defers service starts")
			}
		}
	}
	if checksum != "sha256:{{ faas_cloudflared_sha256[faas_cloudflared_arch] }}" {
		t.Errorf("connector download is not verified against the pinned checksum: %q", checksum)
	}
	joined := strings.Join(contents, "\n")
	if !strings.Contains(joined, "Wants=faas-gatewayd-public-edge.service") {
		t.Error("gatewayd-internal does not start the edge")
	}
	// ADR-1343 amendment 2026-12-29: the edge owns ports 443 and 80, so a
	// restart of gatewayd-internal must not take it along. Nodes that carry
	// the old tie lose it before the systemd reload.
	if strings.Contains(joined, "PartOf=faas-gatewayd-internal.service") {
		t.Error("the edge stops with every gatewayd-internal restart, which refuses clients on 443 and 80")
	}
	untied := -1
	for i, task := range enable {
		if args, ok := task.body["ansible.builtin.file"].(map[string]any); ok && args["state"] == "absent" &&
			args["path"] == "/etc/systemd/system/faas-gatewayd-public-edge.service.d/10-faas-edge-partof.conf" {
			untied = i
		}
	}
	reloaded := -1
	for i, task := range enable {
		if args, ok := task.body["ansible.builtin.systemd_service"].(map[string]any); ok && args["daemon_reload"] == true && task.body["when"] == nil {
			reloaded = i
		}
	}
	if untied < 0 || reloaded < untied {
		t.Errorf("the old tie must be removed before an unconditional daemon reload: removed at %d, reload at %d", untied, reloaded)
	}

	// Everything enable installs under /etc/systemd/system, disable removes:
	// a unit file directly, a drop-in through its unit's .d directory.
	var removed []string
	for _, task := range flattenRoleTasks("disable.yml", loadYAMLList(t, filepath.Join(roleDir, "tasks", "disable.yml"))) {
		if args, ok := task.body["ansible.builtin.file"].(map[string]any); ok && args["state"] == "absent" {
			for _, item := range task.body["loop"].([]any) {
				removed = append(removed, item.(string))
			}
		}
	}
	for path := range installed {
		ok := false
		for _, gone := range removed {
			if path == gone || strings.HasPrefix(path, gone+"/") {
				ok = true
			}
		}
		if !ok {
			t.Errorf("disable leaves %s behind", path)
		}
	}

	connector := read("templates/faas-cloudflared.service.j2")
	for _, want := range []string{
		"ConditionPathExists={{ faas_cloudflared_token_path }}",
		"LoadCredential=tunnel-token:{{ faas_cloudflared_token_path }}",
		"--token-file %d/tunnel-token",
		"--no-autoupdate",
		"User=cloudflared",
		"NoNewPrivileges=yes",
		// ADR-1343 §6: on a stop or reboot the connector withdraws before
		// the edge and drains through it, and systemd outwaits the drain.
		"After=network-online.target faas-gatewayd-public-edge.socket faas-gatewayd-public-edge.service",
		"--grace-period {{ faas_cloudflared_grace_period }}",
		"TimeoutStopSec={{ faas_cloudflared_stop_timeout }}",
	} {
		if !strings.Contains(connector, want) {
			t.Errorf("connector unit missing %q", want)
		}
	}
	if strings.Contains(connector, "--token ") {
		t.Error("connector passes the tunnel token on the command line")
	}

	playbook, err := os.ReadFile(filepath.Join(root, "deploy", "ansible", "bootstrap.yml"))
	if err != nil {
		t.Fatal(err)
	}
	computePlay := string(playbook)[strings.Index(string(playbook), "- name: Bootstrap a Gate-B compute-only node"):]
	internal := strings.Index(computePlay, "    - role: gatewayd_internal_service\n")
	edge := strings.Index(computePlay, "    - role: gatewayd_public_edge_service\n")
	if internal < 0 || edge < internal {
		t.Error("compute play must run gatewayd_public_edge_service after gatewayd_internal_service")
	}
	if strings.Count(string(playbook), "role: gatewayd_public_edge_service") != 1 {
		t.Error("gatewayd_public_edge_service must run only in the compute play")
	}
}

// The control plane's private listener and the compute peers' fallback port
// open only while the manifest runs the edge on compute nodes.
func TestComputeEdgeFirewallStandardJinja(t *testing.T) {
	if err := exec.Command("python3", "-c", "import jinja2").Run(); err != nil {
		t.Skip("python3 with jinja2 required for firewall rendering")
	}
	root := repoRoot(t)
	template := filepath.Join(root, "deploy", "ansible", "roles", "nftables", "templates", "policy_nftables.conf.j2")
	script := `import pathlib, sys
from jinja2 import Template
print(Template(pathlib.Path(sys.argv[1]).read_text()).render(public_iface="eth0", masquerade_cidr="10.100.0.0/16",
    faas_edge_on_compute_nodes=sys.argv[2], faas_edge_private_listen_addr="10.42.0.1:8090",
    faas_compute_allowed_cidrs=["10.42.0.2/32"], faas_compute_allowed_ports=[9091],
    faas_edge_peer_cidrs=["10.42.0.2/32", "10.42.0.3/32"], faas_edge_peer_gateway_port=8080,
    faas_control_plane_allowed_cidrs=["10.42.0.1/32"], faas_control_plane_allowed_ports=[9092],
    faas_edge_connector_metrics_port=20241, faas_edge_control_port=9109), end="")
`
	private := `ip saddr 10.42.0.2/32 tcp dport 8090 accept comment "faas app edge forwards from compute (ADR-1343)"`
	peer := `ip saddr 10.42.0.3/32 tcp dport 8080 accept comment "faas app edge compute-pool fallback (ADR-1343)"`
	connector := `ip saddr 10.42.0.1/32 tcp dport 20241 accept comment "faas app edge connector metrics from control (ADR-1343)"`
	control := `ip saddr 10.42.0.1/32 tcp dport 9109 accept comment "faas app edge control listener from control (ADR-1343)"`
	for _, tc := range []struct {
		enabled string
		want    bool
	}{{"true", true}, {"True", true}, {"false", false}} {
		t.Run(tc.enabled, func(t *testing.T) {
			output, err := exec.Command("python3", "-c", script, template, tc.enabled).CombinedOutput()
			if err != nil {
				t.Fatalf("standard Jinja render failed: %v: %s", err, output)
			}
			for _, rule := range []string{private, peer, connector, control} {
				if got := strings.Contains(string(output), rule); got != tc.want {
					t.Errorf("rule %q present = %v, want %v", rule, got, tc.want)
				}
			}
		})
	}

	cp, err := os.ReadFile(filepath.Join(root, "deploy", "ansible", "roles", "gatewayd_public_service", "templates", "99-faas-edge-private.conf.j2"))
	if err != nil {
		t.Fatal(err)
	}
	dropIn := `import pathlib, sys
from jinja2 import Template
print(Template(sys.argv[1]).render(faas_edge_private_listen_addr="10.42.0.1:8090", faas_compute_allowed_cidrs=["10.42.0.2/32"]), end="")
`
	output, err := exec.Command("python3", "-c", dropIn, string(cp)).CombinedOutput()
	if err != nil {
		t.Fatalf("standard Jinja render failed: %v: %s", err, output)
	}
	for _, want := range []string{
		"Environment=FAAS_PUBLIC_PRIVATE_LISTEN_ADDR=10.42.0.1:8090\n",
		"Environment=FAAS_TRUSTED_INGRESS_CIDRS=127.0.0.0/8,::1/128,10.42.0.2/32\n",
	} {
		if !strings.Contains(string(output), want) {
			t.Errorf("control-plane edge drop-in missing %q:\n%s", want, output)
		}
	}
}

// ADR-1343 §5: the control plane scrapes each edge and its connector per node,
// and only while the cell runs the edge; the connector's metrics port is the
// one the firewall admits.
func TestComputeEdgeScrapeJobsFollowTheSwitch(t *testing.T) {
	root := repoRoot(t)
	read := func(parts ...string) string {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(append([]string{root, "deploy", "ansible", "roles"}, parts...)...))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	tmpl := read("prometheus", "templates", "prometheus.yml.j2")
	gate := strings.Index(tmpl, "{% if faas_edge_on_compute_nodes | default(false) | bool %}")
	if gate < 0 {
		t.Fatal("prometheus.yml.j2 does not gate the edge jobs on faas_edge_on_compute_nodes")
	}
	end := gate + strings.Index(tmpl[gate:], "{% endif %}")
	for _, job := range []string{`job_name: "gatewayd-public-edge"`, `job_name: "cloudflared"`} {
		at := strings.Index(tmpl, job)
		if at < gate || at > end {
			t.Errorf("%s is not inside the edge switch", job)
		}
	}
	defaults := read("prometheus", "defaults", "main.yml")
	for _, want := range []string{"/v1/internal/metrics/gatewayd-public-edge-targets", "/v1/internal/metrics/cloudflared-targets"} {
		if !strings.Contains(defaults, want) {
			t.Errorf("prometheus defaults missing %s", want)
		}
	}
	if !strings.Contains(read("gatewayd_public_edge_service", "defaults", "main.yml"), "faas_cloudflared_metrics_addr: 0.0.0.0:20241") {
		t.Error("the connector's metrics are not reachable from the control plane")
	}
	if !strings.Contains(read("nftables", "defaults", "main.yml"), "faas_edge_connector_metrics_port: 20241") {
		t.Error("the firewall admits a different connector metrics port than the connector binds")
	}
	if !strings.Contains(read("nftables", "defaults", "main.yml"), "faas_edge_control_port: "+ComputeEdgeControlPort+"\n") {
		t.Error("the firewall admits a different edge control port than the edge binds")
	}
}

// computeNodeListeners are the listeners on a production compute node (ss
// -ltn, 2026-10-26) plus the app edge's public socket and its connector's
// metrics.
var computeNodeListeners = map[string]string{
	"22": "sshd", "53": "resolver", "5354": "service DNS", "8080": "gatewayd-internal",
	"8090": "the edge's public socket", "9090": "gatewayd-internal control", "9091": "schedd",
	"9092": "gatewayd-internal egress", "9097": "gatewayd-internal private control",
	"9100": "node_exporter", "9102": "imaged", "9103": "schedd metrics", "9104": "vmmd metrics",
	"9105": "builderd", "9107": "realtimed", "10080": "gatewayd-internal", "10081": "gatewayd-internal",
	"20201": "vmmd stream bridge", "20202": "vmmd stream bridge", "20241": "cloudflared metrics",
	"50051": "vmmd",
}

// The edge's control listener binds every address on a compute node, so its
// port must be one no other compute-node listener holds. On rc.296 it was
// 9092, gatewayd-internal's egress listener, and the edge never started.
func TestComputeEdgeControlPortIsFreeOnComputeNodes(t *testing.T) {
	if owner, ok := computeNodeListeners[ComputeEdgeControlPort]; ok {
		t.Fatalf("edge control port %s is held by %s on a compute node", ComputeEdgeControlPort, owner)
	}
	env := map[string]string{}
	for _, kv := range UnitGatewaydPublicEdge().Environment {
		env[kv.Key] = kv.Value
	}
	if want := "0.0.0.0:" + ComputeEdgeControlPort; env["FAAS_PUBLIC_CONTROL_ADDR"] != want {
		t.Errorf("edge FAAS_PUBLIC_CONTROL_ADDR = %q, want %q", env["FAAS_PUBLIC_CONTROL_ADDR"], want)
	}
	for _, d := range OptionalRegistry {
		if d.Name == "gatewayd-public-edge" && d.Lifecycle.ReadyzURL != "http://127.0.0.1:"+ComputeEdgeControlPort+"/readyz" {
			t.Errorf("edge readiness probe %q does not use the edge control port", d.Lifecycle.ReadyzURL)
		}
	}
}
