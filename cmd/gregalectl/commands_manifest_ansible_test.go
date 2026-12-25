package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/manifest"
)

func TestRenderManifestAnsibleFiles_DerivesRouting(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n      storage_device: /dev/disk/by-id/google-local-ssd-0\n", 1)
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}

	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("generated files = %d, want inventory + 2 host_vars", len(files))
	}
	var inventory, computeVars string
	for _, file := range files {
		switch {
		case strings.HasSuffix(file.Path, filepath.Join("inventory", "hosts.ini")):
			inventory = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-2.yml"):
			computeVars = string(file.Body)
		}
	}
	if !strings.Contains(inventory, "[compute_nodes]\nfsn-2\n") {
		t.Errorf("inventory missing compute node:\n%s", inventory)
	}
	if strings.Contains(inventory, "[box]") || strings.Contains(inventory, "box:children") {
		t.Errorf("generated production inventory contains retired combined box group:\n%s", inventory)
	}
	if !strings.Contains(computeVars, `ansible_host: "10.42.0.2"`) {
		t.Errorf("compute host vars missing host address:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_node_name: fsn-2.faas`) {
		t.Errorf("compute host vars missing canonical node identity:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_storage_device: "/dev/disk/by-id/google-local-ssd-0"`) {
		t.Errorf("compute host vars missing provider-neutral storage device:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_storage_mountpoint: "/srv/fc"`) {
		t.Errorf("compute host vars missing manifest storage mountpoint:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_vmmd_target_url: "tcp://10.42.0.2:50051"`) {
		t.Errorf("compute host vars missing derived target:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_gateway_listen: "0.0.0.0:8080"`) {
		t.Errorf("compute host vars missing split gateway listener:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_gateway_target_url: "tcp://10.42.0.2:8080"`) {
		t.Errorf("compute host vars missing database-discovered gateway target:\n%s", computeVars)
	}
	// Multi-host safety cluster PR-9 (audit F8-B): the manifest
	// renderer must emit faas_public_listen_addr + faas_public_control_addr
	// so a correctly bootstrapped fleet never reaches the PR-8
	// boot-time check (gatewayd-public refuses to start on a
	// loopback default when FAAS_NODE_NAME is set).
	if !strings.Contains(computeVars, `faas_public_listen_addr: "10.42.0.2:443"`) {
		t.Errorf("compute host vars missing faas_public_listen_addr emission:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_public_control_addr: "10.42.0.2:9092"`) {
		t.Errorf("compute host vars missing faas_public_control_addr emission:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_gatewayd_egress_listen: "tcp://0.0.0.0:9092"`) {
		t.Errorf("compute host vars missing split egress listener:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_gatewayd_app_errors_target: "tcp://apid.faas:9093"`) {
		t.Errorf("compute host vars missing split AppErrors target:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_githubd_target_url: "tcp://githubd.faas:50053"`) {
		t.Errorf("compute host vars missing source-ref mTLS target:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_vmmd_outbound_relay_target: "tcp://outboundd.faas:8096"`) {
		t.Errorf("compute host vars missing ADR-989 outbound relay target:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_vmmd_schedd_target: "tcp://10.42.0.2:7100"`) {
		t.Errorf("compute host vars missing scheduler target:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_gatewayd_schedd_target: "tcp://10.42.0.2:7100"`) {
		t.Errorf("compute host vars missing local gateway scheduler target:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_gatewayd_apid_loopback: "http://10.42.0.1:8081"`) {
		t.Errorf("compute host vars missing control-plane apid target:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `overlay_cidrs: ["10.42.0.0/24"]`) {
		t.Errorf("compute host vars missing manifest overlay CIDR:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `faas_overlay_provider: "wireguard"`) || !strings.Contains(computeVars, "faas_overlay_iface: wg0") {
		t.Errorf("compute host vars missing manifest overlay provider/interface:\n%s", computeVars)
	}
	var controlVars string
	for _, file := range files {
		if strings.HasSuffix(file.Path, "fsn-1.yml") {
			controlVars = string(file.Body)
		}
	}
	if !strings.Contains(controlVars, `faas_postgres_allowed_cidrs: ["10.42.0.2/32"]`) {
		t.Errorf("control host vars missing compute PostgreSQL allowlist:\n%s", controlVars)
	}
	if !strings.Contains(controlVars, `faas_compute_allowed_cidrs: ["10.42.0.2/32"]`) {
		t.Errorf("control host vars missing compute scheduler allowlist:\n%s", controlVars)
	}
	if !strings.Contains(controlVars, "faas_compute_gateway_discovery: database") {
		t.Errorf("control host vars missing database gateway discovery:\n%s", controlVars)
	}
	if !strings.Contains(controlVars, "faas_cloudflare_origin_only: true") {
		t.Errorf("Cloudflare control host vars do not restrict origin ingress:\n%s", controlVars)
	}
	if strings.Contains(computeVars, "faas_cloudflare_origin_only: true") {
		t.Errorf("compute host vars unexpectedly expose the Cloudflare origin listener:\n%s", computeVars)
	}
	if !strings.Contains(controlVars, `faas_apid_app_errors_listen: "tcp://0.0.0.0:9093"`) {
		t.Errorf("control host vars missing AppErrors listener:\n%s", controlVars)
	}
	if !strings.Contains(controlVars, `faas_githubd_listen_addr: "tcp://0.0.0.0:50053"`) {
		t.Errorf("control host vars missing githubd mTLS listener:\n%s", controlVars)
	}
	if !strings.Contains(controlVars, `faas_schedd_gateway_synth_target: "tcp://127.0.0.1:8080"`) {
		t.Errorf("control host vars missing schedd synth target:\n%s", controlVars)
	}
	if !strings.Contains(controlVars, `faas_schedd_gateway_metrics_url: ""`) {
		t.Errorf("control host vars should disable unreachable remote gateway metrics:\n%s", controlVars)
	}
	// ADR-1736: the durable schedd socket listens on exactly schedd's bind.
	if !strings.Contains(controlVars, `faas_schedd_listen_addr: "tcp://0.0.0.0:7100"`) {
		t.Errorf("control host vars missing schedd listen address from daemons.schedd.bind:\n%s", controlVars)
	}
	if strings.Contains(computeVars, "faas_schedd_listen_addr") {
		t.Errorf("compute host vars must not drive the control-plane schedd socket:\n%s", computeVars)
	}
	if !strings.Contains(controlVars, "faas_meterd_config_managed: true") ||
		!strings.Contains(controlVars, `faas_meterd_egress_socket: "tcp://egress.faas:9092"`) {
		t.Errorf("control host vars missing managed meterd egress route:\n%s", controlVars)
	}
	if !strings.Contains(controlVars, "faas_agentd_schedd_target: \"tcp://") || strings.Contains(computeVars, "faas_agentd_schedd_target") {
		t.Errorf("agentd's schedd target belongs to the control host only:\ncontrol:\n%s\ncompute:\n%s", controlVars, computeVars)
	}
	if !strings.Contains(computeVars, `faas_control_plane_allowed_cidrs: ["10.42.0.1/32"]`) {
		t.Errorf("compute host vars missing control-plane service allowlist:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `10.42.0.1"`) || !strings.Contains(computeVars, `schedd.faas`) || !strings.Contains(computeVars, `githubd.faas`) {
		t.Errorf("compute host vars missing control-plane private alias:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `10.42.0.2"`) || !strings.Contains(computeVars, `vmmd.faas`) {
		t.Errorf("compute host vars missing compute private alias:\n%s", computeVars)
	}
	if !strings.Contains(computeVars, `egress.faas`) {
		t.Errorf("compute host vars missing egress private alias:\n%s", computeVars)
	}
}

// adr: 20261026100000 — the manifest's domain layout reaches every host's
// vars (the drop-ins of every daemon read it), and an unset layout renders
// only the apps domain.
func TestRenderManifestAnsibleFiles_DomainLayout(t *testing.T) {
	render := func(t *testing.T, dns string) map[string]string {
		t.Helper()
		yaml := strings.Replace(validManifestYAML,
			"    - name: fsn-1\n      role: control-plane\n",
			"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n      storage_device: /dev/disk/by-id/google-local-ssd-0\n", 1)
		yaml = strings.Replace(yaml, "dns:\n  apps_domain: apps.gregale.dev\n  mode: cloudflare\n", dns, 1)
		m, err := manifest.Parse([]byte(yaml))
		if err != nil {
			t.Fatalf("manifest.Parse: %v", err)
		}
		if errs := m.Validate(); errs != nil {
			t.Fatalf("manifest.Validate: %v", errs)
		}
		files, err := renderManifestAnsibleFiles(m, t.TempDir())
		if err != nil {
			t.Fatalf("renderManifestAnsibleFiles: %v", err)
		}
		vars := map[string]string{}
		for _, file := range files {
			for _, host := range []string{"fsn-1", "fsn-2"} {
				if strings.HasSuffix(file.Path, host+".yml") {
					vars[host] = string(file.Body)
				}
			}
		}
		return vars
	}

	split := render(t, "dns:\n  apps_domain: gregale.app\n  mode: cloudflare\n  platform_domain: gregale.dev\n  deploy_domain: gregale.app\n  apps_domain_aliases: [gregale.dev]\n  apps_domain_alias_mode: redirect\n")
	for _, host := range []string{"fsn-1", "fsn-2"} {
		for _, want := range []string{
			`gatewayd_apps_domain: "gregale.app"`,
			`faas_platform_domain: "gregale.dev"`,
			`faas_deploy_domain: "gregale.app"`,
			`faas_apps_domain_aliases: ["gregale.dev"]`,
			`faas_apps_domain_alias_mode: "redirect"`,
		} {
			if !strings.Contains(split[host], want) {
				t.Errorf("%s vars missing %s:\n%s", host, want, split[host])
			}
		}
	}

	shared := render(t, "dns:\n  apps_domain: gregale.dev\n  mode: cloudflare\n")
	if !strings.Contains(shared["fsn-1"], `gatewayd_apps_domain: "gregale.dev"`) || strings.Contains(shared["fsn-1"], "faas_platform_domain") ||
		strings.Contains(shared["fsn-1"], "faas_apps_domain_alias") || strings.Contains(shared["fsn-1"], "faas_deploy_domain") {
		t.Errorf("shared layout vars:\n%s", shared["fsn-1"])
	}
}

func TestRenderManifestAnsibleFiles_TwoComputeTargetsAreDistinct(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:7100\n    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n    - name: fsn-3\n      role: compute-only\n      address: fsn-3.gregale.dev:50051\n", 1)
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}

	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	if len(files) != 4 {
		t.Fatalf("generated files = %d, want inventory + 3 host_vars", len(files))
	}
	var inventory, fsn2Vars, fsn3Vars string
	for _, file := range files {
		switch {
		case strings.HasSuffix(file.Path, filepath.Join("inventory", "hosts.ini")):
			inventory = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-2.yml"):
			fsn2Vars = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-3.yml"):
			fsn3Vars = string(file.Body)
		}
	}
	if !strings.Contains(inventory, "[compute_nodes]\nfsn-2\nfsn-3\n") {
		t.Errorf("inventory did not retain both compute hosts:\n%s", inventory)
	}
	if !strings.Contains(fsn2Vars, `faas_vmmd_target_url: "tcp://fsn-2.gregale.dev:50051"`) {
		t.Errorf("fsn-2 target is not node-specific:\n%s", fsn2Vars)
	}
	if !strings.Contains(fsn3Vars, `faas_vmmd_target_url: "tcp://fsn-3.gregale.dev:50051"`) {
		t.Errorf("fsn-3 target is not node-specific:\n%s", fsn3Vars)
	}
	if !strings.Contains(fsn2Vars, `faas_gateway_target_url: "tcp://fsn-2.gregale.dev:8080"`) ||
		!strings.Contains(fsn3Vars, `faas_gateway_target_url: "tcp://fsn-3.gregale.dev:8080"`) {
		t.Errorf("compute gateway targets are not node-specific:\nfsn-2=%s\nfsn-3=%s", fsn2Vars, fsn3Vars)
	}
	if !strings.Contains(fsn2Vars, `faas_vmmd_schedd_target: "tcp://fsn-2.gregale.dev:7100"`) ||
		!strings.Contains(fsn3Vars, `faas_vmmd_schedd_target: "tcp://fsn-3.gregale.dev:7100"`) {
		t.Errorf("compute scheduler targets are not node-local:\nfsn-2=%s\nfsn-3=%s", fsn2Vars, fsn3Vars)
	}
	if !strings.Contains(fsn2Vars, `faas_gatewayd_schedd_target: "tcp://fsn-2.gregale.dev:7100"`) ||
		!strings.Contains(fsn3Vars, `faas_gatewayd_schedd_target: "tcp://fsn-3.gregale.dev:7100"`) {
		t.Errorf("compute gateway scheduler targets are not node-local:\nfsn-2=%s\nfsn-3=%s", fsn2Vars, fsn3Vars)
	}
	if strings.Count(fsn2Vars, `names: ["fsn-2.gregale.dev", "vmmd.faas", "egress.faas"]`) != 1 {
		t.Errorf("first compute compatibility aliases missing or duplicated:\n%s", fsn2Vars)
	}
	if strings.Contains(fsn3Vars, `names: ["fsn-3.gregale.dev", "vmmd.faas`) ||
		strings.Contains(fsn3Vars, `names: ["fsn-3.gregale.dev", "egress.faas`) {
		t.Errorf("second compute received an ambiguous shared alias:\n%s", fsn3Vars)
	}
}

func TestRenderManifestAnsibleFiles_HostnameEndpointsUseOverlayBoundary(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:7100\n    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n", 1)
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}

	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	var controlVars, computeVars string
	for _, file := range files {
		switch {
		case strings.HasSuffix(file.Path, "fsn-1.yml"):
			controlVars = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-2.yml"):
			computeVars = string(file.Body)
		}
	}
	for _, want := range []string{
		`ansible_host: "fsn-1.gregale.dev"`,
		`faas_compute_gateway_discovery: database`,
		`faas_postgres_listen_addresses: "fsn-1.gregale.dev"`,
		`faas_postgres_allowed_cidrs: ["10.42.0.0/24"]`,
		`faas_compute_allowed_cidrs: ["10.42.0.0/24"]`,
	} {
		if !strings.Contains(controlVars, want) {
			t.Errorf("control host vars missing %q:\n%s", want, controlVars)
		}
	}
	for _, want := range []string{
		`ansible_host: "fsn-2.gregale.dev"`,
		`faas_gatewayd_apid_loopback: "http://fsn-1.gregale.dev:8081"`,
		`faas_control_plane_allowed_cidrs: ["10.42.0.0/24"]`,
	} {
		if !strings.Contains(computeVars, want) {
			t.Errorf("compute host vars missing %q:\n%s", want, computeVars)
		}
	}
	for _, want := range []string{
		`faas_private_dns_mode: "managed_hosts"`,
		`faas_private_dns_zone: "gregale.dev"`,
		`faas_private_hosts:`,
		`- inventory_host: "fsn-1"`,
		`names: ["fsn-1.gregale.dev", "schedd.faas", "apid.faas", "githubd.faas", "outboundd.faas"]`,
		`- inventory_host: "fsn-2"`,
		`names: ["fsn-2.gregale.dev", "vmmd.faas", "egress.faas"]`,
	} {
		if !strings.Contains(computeVars, want) {
			t.Fatalf("hostname endpoints missing generated private resolver record %q:\n%s", want, computeVars)
		}
	}
	if strings.Contains(computeVars, "10.42.0.2") || strings.Contains(computeVars, "faas_internal_hosts:") {
		t.Fatalf("hostname endpoints leaked a provider IP or legacy private-host variable:\n%s", computeVars)
	}
}

func TestRenderManifestAnsibleFiles_RejectsSingleBox(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane",
		"    - name: fsn-1\n      role: single-box\n      address: 127.0.0.1:7100", 1)
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	if _, err := renderManifestAnsibleFiles(m, t.TempDir()); err == nil || !strings.Contains(err.Error(), "unsupported production role") {
		t.Fatalf("single-box manifest error = %v, want unsupported production role", err)
	}
}

func TestWriteGeneratedAnsibleFile_RefusesDrift(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inventory", "hosts.ini")
	if err := writeGeneratedAnsibleFile(path, []byte("first\n"), false); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := writeGeneratedAnsibleFile(path, []byte("second\n"), false); err == nil {
		t.Fatal("drifted generated file was overwritten without --force")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "first\n" {
		t.Fatalf("file after refused overwrite = %q, err=%v", got, err)
	}
}

// TestCmdManifestAnsible_MissingFlags pins the --manifest-file /
// --output-dir required-flag check (exit 2, usage error).
func TestCmdManifestAnsible_MissingFlags(t *testing.T) {
	prevStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = prevStderr })
	code := cmdManifestAnsible([]string{})
	_ = w.Close()
	var buf bytes.Buffer
	tmp := make([]byte, 1024)
	for {
		n, err := r.Read(tmp)
		if n > 0 {
			buf.Write(tmp[:n])
		}
		if err != nil {
			break
		}
	}
	_ = r.Close()
	if code != 2 {
		t.Errorf("cmdManifestAnsible(no flags) = %d, want 2 (usage)", code)
	}
	if !strings.Contains(buf.String(), "--manifest-file and --output-dir are required") {
		t.Errorf("stderr missing required-flag diagnostic: %q", buf.String())
	}
}

// TestCmdManifestAnsible_InvalidFlag pins the flag.Parse failure
// path (exit 2, "flag provided but not defined").
func TestCmdManifestAnsible_InvalidFlag(t *testing.T) {
	if code := cmdManifestAnsible([]string{"--bogus"}); code != 2 {
		t.Errorf("cmdManifestAnsible(--bogus) = %d, want 2 (parse error)", code)
	}
}

// TestCmdManifestAnsible_NonexistentManifest pins the load-error
// path (exit 3, "load:" prefix).
func TestCmdManifestAnsible_NonexistentManifest(t *testing.T) {
	prevStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = prevStderr })
	code := cmdManifestAnsible([]string{
		"--manifest-file=/nonexistent/manifest.yaml",
		"--output-dir=" + t.TempDir(),
	})
	_ = w.Close()
	var buf bytes.Buffer
	tmp := make([]byte, 1024)
	for {
		n, err := r.Read(tmp)
		if n > 0 {
			buf.Write(tmp[:n])
		}
		if err != nil {
			break
		}
	}
	_ = r.Close()
	if code != 3 {
		t.Errorf("cmdManifestAnsible(bad manifest) = %d, want 3 (load error)", code)
	}
	if !strings.Contains(buf.String(), "manifest ansible: load:") {
		t.Errorf("stderr missing load diagnostic: %q", buf.String())
	}
}

// adr: 372 — a declared tenant egress gateway gives every compute host the
// tunnel contract with a name-derived address; the control plane gets none.
func TestRenderManifestAnsibleFiles_TenantEgressGateway(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:7100\n    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n", 1)
	yaml += "egress:\n  tenant_gateway:\n    endpoint: egress-gw.gregale.dev:51820\n    public_key: " +
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n    tunnel_cidr: 10.43.0.0/24\n"
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	var cpVars, computeVars, gatewayVars, inventory string
	for _, file := range files {
		switch {
		case strings.HasSuffix(file.Path, "hosts.ini"):
			inventory = string(file.Body)
		case strings.HasSuffix(file.Path, "tenant-egress-gateway.yml"):
			gatewayVars = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-1.yml"):
			cpVars = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-2.yml"):
			computeVars = string(file.Body)
		}
	}
	for _, want := range []string{
		`faas_tenant_egress_iface: "wg-tenant"`,
		`faas_tenant_egress_gateway_endpoint: "egress-gw.gregale.dev:51820"`,
		`faas_tenant_egress_gateway_public_key: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="`,
		`faas_tenant_egress_tunnel_cidr: "10.43.0.0/24"`,
		`faas_tenant_egress_tunnel_address: "10.43.0.3/24"`,
	} {
		if !strings.Contains(computeVars, want) {
			t.Errorf("compute host vars missing %s:\n%s", want, computeVars)
		}
	}
	if strings.Contains(cpVars, "faas_tenant_egress_") {
		t.Errorf("control-plane host received tenant egress vars:\n%s", cpVars)
	}
	if !strings.Contains(inventory, "[tenant_egress_gateway]\ntenant-egress-gateway\n") {
		t.Errorf("inventory has no gateway group:\n%s", inventory)
	}
	for _, want := range []string{
		`ansible_host: "egress-gw.gregale.dev"`,
		`faas_tenant_egress_gateway_address: "10.43.0.1/24"`,
		`faas_tenant_egress_listen_port: 51820`,
		`faas_tenant_egress_tunnel_cidr: "10.43.0.0/24"`,
	} {
		if !strings.Contains(gatewayVars, want) {
			t.Errorf("gateway host vars missing %s:\n%s", want, gatewayVars)
		}
	}
}

// adr: 20261117185346 §1–§2 — a declared agent egress gateway gives every
// compute host its tunnel slice and address, derived from its name, and the
// gateway host its own listener and public addresses; the control plane
// gets none.
func TestRenderManifestAnsibleFiles_AgentEgressGateway(t *testing.T) {
	for _, proxy := range []bool{false, true} {
		t.Run(fmt.Sprintf("proxy=%t", proxy), func(t *testing.T) { testRenderAgentEgressGateway(t, proxy) })
	}
}

// adr: 20261112121456 §3 amendment 1 — egress.sandbox_node_egress lets
// web-mode sandbox sessions on compute hosts leave from the node's own
// address; the control plane gets nothing, and it is off by default.
func TestRenderManifestAnsibleFiles_SandboxNodeEgress(t *testing.T) {
	base := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:7100\n    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n", 1)
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("on=%t", on), func(t *testing.T) {
			yaml := base
			if on {
				yaml += "egress:\n  sandbox_node_egress: true\n"
			}
			m, err := manifest.Parse([]byte(yaml))
			if err != nil {
				t.Fatalf("manifest.Parse: %v", err)
			}
			if errs := m.Validate(); errs != nil {
				t.Fatalf("manifest.Validate: %v", errs)
			}
			files, err := renderManifestAnsibleFiles(m, t.TempDir())
			if err != nil {
				t.Fatalf("renderManifestAnsibleFiles: %v", err)
			}
			var cpVars, computeVars string
			for _, file := range files {
				switch {
				case strings.HasSuffix(file.Path, "fsn-1.yml"):
					cpVars = string(file.Body)
				case strings.HasSuffix(file.Path, "fsn-2.yml"):
					computeVars = string(file.Body)
				}
			}
			if got := strings.Contains(computeVars, "faas_sandbox_web_node_egress: true\n"); got != on {
				t.Errorf("compute host vars carry node egress = %t, want %t:\n%s", got, on, computeVars)
			}
			if strings.Contains(cpVars, "faas_sandbox_web_node_egress") {
				t.Errorf("control-plane host received node egress:\n%s", cpVars)
			}
		})
	}
}

// adr: 20261117185346 §4 — with proxy on, the gateway runs agentproxyd and
// every node's vmmd gets its registration URL; off, neither.
func testRenderAgentEgressGateway(t *testing.T, proxy bool) {
	t.Helper()
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:7100\n    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n", 1)
	yaml += "egress:\n  agent_gateway:\n    endpoint: egress-gw.gregale.dev:51821\n    public_key: " +
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n    tunnel_cidr: 10.78.0.0/16\n    addresses: [198.51.100.7, 198.51.100.8]\n"
	proxyURL := ""
	if proxy {
		yaml += "    proxy: true\n"
		proxyURL = "http://10.78.0.1:15081"
	}
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	var cpVars, computeVars, gatewayVars, inventory string
	for _, file := range files {
		switch {
		case strings.HasSuffix(file.Path, "hosts.ini"):
			inventory = string(file.Body)
		case strings.HasSuffix(file.Path, "agent-egress-gateway.yml"):
			gatewayVars = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-1.yml"):
			cpVars = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-2.yml"):
			computeVars = string(file.Body)
		}
	}
	for _, want := range []string{
		`faas_agent_egress_iface: "wg-agent"`,
		`faas_agent_egress_gateway_endpoint: "egress-gw.gregale.dev:51821"`,
		`faas_agent_egress_tunnel_cidr: "10.78.0.0/16"`,
		`faas_agent_egress_node_slice: "10.78.8.0/22"`,
		`faas_agent_egress_node_address: "10.78.8.1/32"`,
		`faas_agent_egress_gateway_address: "10.78.0.1"` + "\n",
		fmt.Sprintf("faas_agent_egress_proxy_url: %q\n", proxyURL),
	} {
		if !strings.Contains(computeVars, want) {
			t.Errorf("compute host vars missing %s:\n%s", want, computeVars)
		}
	}
	if strings.Contains(cpVars, "faas_agent_egress_") || strings.Contains(computeVars, "faas_tenant_egress_") {
		t.Errorf("unexpected egress vars:\ncontrol plane:\n%s\ncompute:\n%s", cpVars, computeVars)
	}
	if !strings.Contains(inventory, "[agent_egress_gateway]\nagent-egress-gateway\n") {
		t.Errorf("inventory has no agent gateway group:\n%s", inventory)
	}
	for _, want := range []string{
		`ansible_host: "egress-gw.gregale.dev"`,
		`faas_agent_egress_gateway_address: "10.78.0.1/16"`,
		`faas_agent_egress_listen_port: 51821`,
		"faas_agent_egress_node_prefix: 22\n",
		fmt.Sprintf("faas_agentproxyd_enabled: %t\n", proxy),
		"faas_agentproxyd_registration_port: 15081\n",
		"faas_agent_egress_addresses:\n  - \"198.51.100.7\"\n  - \"198.51.100.8\"\n",
	} {
		if !strings.Contains(gatewayVars, want) {
			t.Errorf("gateway host vars missing %s:\n%s", want, gatewayVars)
		}
	}
}

// adr: 20261117185346 amendment 2026-12-06 — egress.agent_gateway.node puts
// the gateway on that compute host: it alone is a client, dialing the local
// underlay, it gets the gateway's namespace vars, and there is no gateway
// host in the inventory. A node that is not a compute host is refused.
func TestRenderManifestAnsibleFiles_AgentNodeGateway(t *testing.T) {
	base := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:7100\n"+
			"    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n"+
			"    - name: fsn-3\n      role: compute-only\n      address: fsn-3.gregale.dev:50051\n", 1)
	render := func(node string) ([]manifestAnsibleFile, error) {
		m, err := manifest.Parse([]byte(base + "egress:\n  agent_gateway:\n    tunnel_cidr: 10.78.0.0/16\n    proxy: true\n    node: " + node + "\n"))
		if err != nil {
			t.Fatalf("manifest.Parse: %v", err)
		}
		if errs := m.Validate(); errs != nil {
			t.Fatalf("manifest.Validate: %v", errs)
		}
		return renderManifestAnsibleFiles(m, t.TempDir())
	}
	files, err := render("fsn-2")
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	var placed, other, inventory string
	for _, file := range files {
		switch {
		case strings.HasSuffix(file.Path, "hosts.ini"):
			inventory = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-2.yml"):
			placed = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-3.yml"):
			other = string(file.Body)
		case strings.HasSuffix(file.Path, "agent-egress-gateway.yml"):
			t.Errorf("node-placed gateway rendered gateway host vars:\n%s", file.Body)
		}
	}
	for _, want := range []string{
		`faas_agent_egress_iface: "wg-agent"`,
		`faas_agent_egress_gateway_endpoint: "10.79.255.2:51821"`,
		`faas_agent_egress_node_slice: "10.78.8.0/22"`,
		`faas_agent_egress_proxy_url: "http://10.78.0.1:15081"`,
		"faas_agent_egress_node_gateway: true\n",
		`faas_agent_egress_node_underlay_host: "10.79.255.1/30"`,
		`faas_agent_egress_node_underlay_gateway: "10.79.255.2/30"`,
		`faas_agent_egress_node_uplink_host: "10.79.255.5/30"`,
		`faas_agent_egress_node_uplink_gateway: "10.79.255.6/30"`,
		`faas_agent_egress_node_uplink_network: "10.79.255.4/30"`,
		`faas_agent_egress_node_gateway_tunnel_address: "10.78.0.1/16"`,
		"faas_agentproxyd_enabled: true\n",
	} {
		if !strings.Contains(placed, want) {
			t.Errorf("placing host vars missing %s:\n%s", want, placed)
		}
	}
	if strings.Contains(other, "faas_agent_egress_") {
		t.Errorf("another compute host became a client of a node-placed gateway:\n%s", other)
	}
	if strings.Contains(inventory, "agent_egress_gateway") {
		t.Errorf("inventory has a gateway host for a node-placed gateway:\n%s", inventory)
	}
	// N6: the control plane scrapes the one node's proxy.
	for _, file := range files {
		if strings.HasSuffix(file.Path, "fsn-1.yml") {
			for _, want := range []string{"faas_agentproxyd_node_scrape: true\n", `faas_agentproxyd_node_scrape_nodes: "(fsn-2)(\\.faas)?"`} {
				if !strings.Contains(string(file.Body), want) {
					t.Errorf("control plane vars missing %s:\n%s", want, file.Body)
				}
			}
		}
	}
	if _, err := render("fsn-1"); err == nil || !strings.Contains(err.Error(), "egress.agent_gateway.node") {
		t.Errorf("a control-plane node was accepted: %v", err)
	}
}

// adr: 20261117185346 amendment 2026-12-06 N5 — per_node gives every
// compute host its own client and gateway vars, each on its own slice, and
// no gateway host.
func TestRenderManifestAnsibleFiles_AgentPerNodeGateway(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:7100\n"+
			"    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n"+
			"    - name: fsn-3\n      role: compute-only\n      address: fsn-3.gregale.dev:50051\n", 1)
	yaml += "egress:\n  agent_gateway:\n    tunnel_cidr: 10.78.0.0/16\n    proxy: true\n    per_node: true\n"
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	vars := map[string]string{}
	for _, file := range files {
		switch {
		case strings.HasSuffix(file.Path, "fsn-1.yml"), strings.HasSuffix(file.Path, "fsn-2.yml"), strings.HasSuffix(file.Path, "fsn-3.yml"):
			vars[filepath.Base(file.Path)] = string(file.Body)
		case strings.HasSuffix(file.Path, "hosts.ini"):
			if strings.Contains(string(file.Body), "agent_egress_gateway") {
				t.Errorf("inventory has a gateway host for per-node gateways:\n%s", file.Body)
			}
		}
	}
	for host, slice := range map[string]string{"fsn-2.yml": "10.78.8.0/22", "fsn-3.yml": "10.78.12.0/22"} {
		for _, want := range []string{
			`faas_agent_egress_gateway_endpoint: "10.79.255.2:51821"`,
			fmt.Sprintf("faas_agent_egress_node_slice: %q", slice),
			"faas_agent_egress_node_gateway: true\n",
			`faas_agent_egress_proxy_url: "http://10.78.0.1:15081"`,
		} {
			if !strings.Contains(vars[host], want) {
				t.Errorf("%s missing %s:\n%s", host, want, vars[host])
			}
		}
	}
	if strings.Contains(vars["fsn-1.yml"], "faas_agent_egress_") {
		t.Errorf("the control plane got agent egress vars:\n%s", vars["fsn-1.yml"])
	}
	// Without agent_gateway.sessions no node's vmmd uses the gateway.
	for _, host := range []string{"fsn-2.yml", "fsn-3.yml"} {
		if strings.Contains(vars[host], "faas_agent_egress_gateway:") {
			t.Errorf("%s turns sessions onto the gateway without sessions:\n%s", host, vars[host])
		}
	}
	// N6: the control plane scrapes every node's proxy.
	for _, want := range []string{"faas_agentproxyd_node_scrape: true\n", `faas_agentproxyd_node_scrape_nodes: "(fsn-2|fsn-3)(\\.faas)?"`} {
		if !strings.Contains(vars["fsn-1.yml"], want) {
			t.Errorf("control plane vars missing %s:\n%s", want, vars["fsn-1.yml"])
		}
	}
	for _, host := range []string{"fsn-2.yml", "fsn-3.yml"} {
		if strings.Contains(vars[host], "faas_agentproxyd_node_scrape") {
			t.Errorf("%s got the control plane's scrape switch:\n%s", host, vars[host])
		}
	}
}

// ADR-20261213134629 amendment 2026-12-18: egress.agent_gateway.ipv6 renders
// every node gateway's IPv6 side, each address the IPv4 one mapped.
func TestRenderManifestAnsibleFiles_AgentPerNodeGatewayIPv6(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:7100\n"+
			"    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n", 1)
	yaml += "egress:\n  tenant_ipv6: true\n  agent_gateway:\n    tunnel_cidr: 10.78.0.0/16\n    proxy: true\n    per_node: true\n    ipv6: true\n"
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	var node string
	for _, file := range files {
		if strings.HasSuffix(file.Path, "fsn-2.yml") {
			node = string(file.Body)
		}
	}
	for _, want := range []string{
		"faas_tenant_ipv6: true\n",
		"faas_agent_egress_ipv6: true\n",
		`faas_agent_egress_tunnel_cidr6: "fd64:fa01::a4e:0/112"`,
		`faas_agent_egress_node_slice6: "fd64:fa01::a4e:800/118"`,
		`faas_agent_egress_node_address6: "fd64:fa01::a4e:801/128"`,
		`faas_agent_egress_gateway_address6: "fd64:fa01::a4e:1"`,
		`faas_agent_egress_node_gateway_tunnel_address6: "fd64:fa01::a4e:1/128"`,
		`faas_agent_egress_node_uplink_host6: "fd64:fa02::a4f:ff05/126"`,
		`faas_agent_egress_node_uplink_gateway6: "fd64:fa02::a4f:ff06/126"`,
		`faas_agent_egress_node_uplink_network6: "fd64:fa02::a4f:ff04/126"`,
	} {
		if !strings.Contains(node, want) {
			t.Errorf("fsn-2 missing %s:\n%s", want, node)
		}
	}
}

// ADR-520: public_edge.custom_domains turns on the control plane's
// on-demand customer certificates. Only the control plane runs the public
// edge, so compute hosts must not receive the switches.
func TestRenderManifestAnsibleFiles_CustomDomainEdge(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n", 1)
	yaml += "public_edge:\n  custom_domains:\n    mode: on_demand\n    target: edge.gregale.dev\n" +
		"    addresses: [203.0.113.10, \"2001:db8::10\"]\n    acme_email: ops@gregale.dev\n"
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	var controlVars, computeVars string
	for _, file := range files {
		switch {
		case strings.HasSuffix(file.Path, "fsn-1.yml"):
			controlVars = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-2.yml"):
			computeVars = string(file.Body)
		}
	}
	for _, want := range []string{
		"faas_custom_domain_tls: true",
		`faas_custom_domain_target: "edge.gregale.dev"`,
		`faas_custom_domain_addresses: ["203.0.113.10", "2001:db8::10"]`,
		`faas_custom_domain_acme_email: "ops@gregale.dev"`,
	} {
		if !strings.Contains(controlVars, want) {
			t.Errorf("control host vars missing %q:\n%s", want, controlVars)
		}
	}
	if strings.Contains(computeVars, "faas_custom_domain") {
		t.Errorf("compute host vars carry public-edge custom-domain switches:\n%s", computeVars)
	}
}

// ADR-20261103172551: dns.origin_pull sets how the control plane's Caddy
// treats Cloudflare, the zone's client certificate or, knowingly, any zone;
// unset renders neither, so the public_edge role refuses to deploy.
func TestRenderManifestAnsibleFiles_DNSOriginPull(t *testing.T) {
	const (
		required = "faas_public_edge_authenticated_origin_pulls: true"
		anyZone  = "faas_public_edge_allow_any_cloudflare_zone: true"
	)
	for _, tc := range []struct {
		originPull string
		want       []string
		absent     []string
	}{
		{"", nil, []string{required, anyZone}},
		{manifest.DNSOriginPullRequired, []string{required}, []string{anyZone}},
		{manifest.DNSOriginPullAnyZone, []string{anyZone}, []string{required}},
	} {
		t.Run("origin_pull="+tc.originPull, func(t *testing.T) {
			yaml := strings.Replace(validManifestYAML,
				"    - name: fsn-1\n      role: control-plane\n",
				"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n", 1)
			if tc.originPull != "" {
				yaml = strings.Replace(yaml, "  mode: cloudflare\n", "  mode: cloudflare\n  origin_pull: "+tc.originPull+"\n", 1)
			}
			m, err := manifest.Parse([]byte(yaml))
			if err != nil {
				t.Fatalf("manifest.Parse: %v", err)
			}
			if errs := m.Validate(); errs != nil {
				t.Fatalf("manifest.Validate: %v", errs)
			}
			files, err := renderManifestAnsibleFiles(m, t.TempDir())
			if err != nil {
				t.Fatalf("renderManifestAnsibleFiles: %v", err)
			}
			var controlVars, computeVars string
			for _, file := range files {
				switch {
				case strings.HasSuffix(file.Path, "fsn-1.yml"):
					controlVars = string(file.Body)
				case strings.HasSuffix(file.Path, "fsn-2.yml"):
					computeVars = string(file.Body)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(controlVars, want) {
					t.Errorf("control host vars missing %q:\n%s", want, controlVars)
				}
			}
			for _, absent := range append(tc.absent, tc.want...) {
				if strings.Contains(computeVars, absent) {
					t.Errorf("compute host vars carry %q:\n%s", absent, computeVars)
				}
			}
			for _, absent := range tc.absent {
				if strings.Contains(controlVars, absent) {
					t.Errorf("control host vars carry %q:\n%s", absent, controlVars)
				}
			}
		})
	}
}

// ADR-1343: public_edge.compute_nodes runs the app edge on the compute nodes.
// The control plane gets a private listener for the edges' forwarded routes,
// each compute node gets that listener as its target and admits its peers'
// edges for the compute-pool fallback; with the switch off nothing renders.
func TestRenderManifestAnsibleFiles_ComputeEdge(t *testing.T) {
	base := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n", 1)
	for _, tc := range []struct {
		name      string
		yaml      string
		enabled   bool
		placement bool
		direct    bool
		entry     string
		noTunnel  bool
		edgedns   bool
		spread    bool
	}{
		{name: "off", yaml: base},
		{name: "on", yaml: base + "public_edge:\n  compute_nodes: true\n", enabled: true},
		{name: "placement routing", yaml: base + "public_edge:\n  compute_nodes: true\n  placement_routing: true\n", enabled: true, placement: true},
		{name: "direct entry", yaml: base + "public_edge:\n  compute_nodes: true\n  entry: both\n", enabled: true, direct: true, entry: "both"},
		{name: "direct entry without the tunnel", yaml: base + "public_edge:\n  compute_nodes: true\n  entry: direct\n", enabled: true, direct: true, entry: "direct", noTunnel: true},
		{name: "spread and local first", yaml: base + "public_edge:\n  compute_nodes: true\n  placement_routing: true\n  placement_node_set: true\n  local_first: true\n", enabled: true, placement: true, spread: true},
		{name: "direct entry with edgednsd", yaml: strings.Replace(base, "address: 10.42.0.2:50051\n", "address: 10.42.0.2:50051\n      public_ipv4: 203.0.113.2\n", 1) +
			"public_edge:\n  compute_nodes: true\n  entry: both\n  dns:\n    zone_id: zone-1\n    names: [pilot.example.dev]\n", enabled: true, direct: true, entry: "both", edgedns: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := manifest.Parse([]byte(tc.yaml))
			if err != nil {
				t.Fatalf("manifest.Parse: %v", err)
			}
			if errs := m.Validate(); errs != nil {
				t.Fatalf("manifest.Validate: %v", errs)
			}
			files, err := renderManifestAnsibleFiles(m, t.TempDir())
			if err != nil {
				t.Fatalf("renderManifestAnsibleFiles: %v", err)
			}
			var controlVars, computeVars string
			for _, file := range files {
				switch {
				case strings.HasSuffix(file.Path, "fsn-1.yml"):
					controlVars = string(file.Body)
				case strings.HasSuffix(file.Path, "fsn-2.yml"):
					computeVars = string(file.Body)
				}
			}
			if !tc.enabled {
				if strings.Contains(controlVars+computeVars, "faas_edge_") {
					t.Fatalf("edge switches rendered with public_edge.compute_nodes off:\n%s\n%s", controlVars, computeVars)
				}
				return
			}
			for _, want := range []string{"faas_edge_on_compute_nodes: true", `faas_edge_private_listen_addr: "10.42.0.1:8090"`} {
				if !strings.Contains(controlVars, want) {
					t.Errorf("control host vars missing %q:\n%s", want, controlVars)
				}
			}
			for _, want := range []string{"faas_edge_on_compute_nodes: true", `faas_edge_control_plane_target: "http://10.42.0.1:8090"`, `faas_edge_peer_cidrs: ["10.42.0.2/32"]`} {
				if !strings.Contains(computeVars, want) {
					t.Errorf("compute host vars missing %q:\n%s", want, computeVars)
				}
			}
			if strings.Contains(controlVars, "faas_edge_control_plane_target") || strings.Contains(computeVars, "faas_edge_private_listen_addr") {
				t.Errorf("edge switches rendered on the wrong role:\n%s\n%s", controlVars, computeVars)
			}
			// ADR-20261031105055: placement routing is a compute edge switch.
			if got := strings.Contains(computeVars, "faas_edge_placement_routing: true\n"); got != tc.placement {
				t.Errorf("compute host placement routing = %v, want %v:\n%s", got, tc.placement, computeVars)
			}
			if strings.Contains(controlVars, "faas_edge_placement_routing") {
				t.Errorf("placement routing rendered on the control plane:\n%s", controlVars)
			}
			// ADR-20261102081618: direct entry opens the compute edges' TLS
			// listener and keeps their 80/443 Cloudflare-only.
			if got := strings.Contains(computeVars, "faas_cloudflare_origin_only: true\n"); got != tc.direct {
				t.Errorf("compute host Cloudflare-only firewall = %v, want %v:\n%s", got, tc.direct, computeVars)
			}
			if tc.direct && !strings.Contains(computeVars, fmt.Sprintf("faas_edge_entry: %q\n", tc.entry)) {
				t.Errorf("compute host vars missing faas_edge_entry %q:\n%s", tc.entry, computeVars)
			}
			// ADR-20261102081618 step 6: entry direct drops the tunnel
			// connector on the compute hosts and its scrape on the control plane.
			for host, vars := range map[string]string{"control": controlVars, "compute": computeVars} {
				if got := strings.Contains(vars, "faas_edge_tunnel: false\n"); got != tc.noTunnel {
					t.Errorf("%s host faas_edge_tunnel: false = %v, want %v:\n%s", host, got, tc.noTunnel, vars)
				}
			}
			if strings.Contains(controlVars, "faas_edge_entry") {
				t.Errorf("direct entry rendered on the control plane:\n%s", controlVars)
			}
			// ADR-20261102081618 §3: edgednsd runs on the control plane, with
			// each compute host's address under its registry name.
			wantDNS := "faas_edgednsd_managed: true\n" +
				"faas_edgednsd_names: [\"zone-1:pilot.example.dev\"]\n" +
				"faas_edgednsd_node_addresses: [\"fsn-2.faas=203.0.113.2\"]\n" +
				"faas_edgednsd_node_private_addresses: [\"fsn-2.faas=10.42.0.2\"]\n" +
				"faas_edgednsd_dry_run: true\n"
			if got := strings.Contains(controlVars, wantDNS); got != tc.edgedns {
				t.Errorf("control plane edgednsd vars = %v, want %v:\n%s", got, tc.edgedns, controlVars)
			}
			if strings.Contains(computeVars, "faas_edgednsd") {
				t.Errorf("edgednsd rendered on a compute host:\n%s", computeVars)
			}
			// ADR-20261102081618 §5: both switches are compute-node settings.
			for _, line := range []string{"faas_edge_placement_node_set: true\n", "faas_gateway_edge_local_first: true\n"} {
				if got := strings.Contains(computeVars, line); got != tc.spread {
					t.Errorf("compute host has %q = %v, want %v:\n%s", line, got, tc.spread, computeVars)
				}
				if strings.Contains(controlVars, line) {
					t.Errorf("%q rendered on the control plane:\n%s", line, controlVars)
				}
			}
		})
	}
}

// ADR-20261103163954 §6: front: none puts the compute edges' entry on their
// entry addresses with the client limits on, and makes edgednsd's names
// DNS-only at those addresses, apart from the proxied ones.
func TestRenderManifestAnsibleFiles_EdgeWithNoFront(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n      public_ipv4: 203.0.113.2\n      entry_ipv4: 198.51.100.2\n", 1) +
		"public_edge:\n  compute_nodes: true\n  entry: both\n  front: none\n  dns:\n    zone_id: zone-1\n    names: [pilot.example.dev, \"*.example.dev\"]\n    proxied: [\"*.example.dev\", attacked.example.dev]\n"
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	var controlVars, computeVars string
	for _, file := range files {
		switch {
		case strings.HasSuffix(file.Path, "fsn-1.yml"):
			controlVars = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-2.yml"):
			computeVars = string(file.Body)
		}
	}
	for _, want := range []string{
		"faas_edge_entry: \"both\"\n",
		"faas_edge_public_front: \"none\"\n",
		"faas_edge_client_limits: true\n",
		"faas_public_entry_addrs: [\"198.51.100.2\"]\n",
	} {
		if !strings.Contains(computeVars, want) {
			t.Errorf("compute host vars missing %q:\n%s", want, computeVars)
		}
	}
	wantDNS := "faas_edgednsd_names: [\"zone-1:pilot.example.dev:dns-only\", \"zone-1:*.example.dev\", \"zone-1:attacked.example.dev\"]\n" +
		"faas_edgednsd_node_addresses: [\"fsn-2.faas=198.51.100.2\"]\n"
	if !strings.Contains(controlVars, wantDNS) {
		t.Errorf("control plane edgednsd vars missing\n%s\nin:\n%s", wantDNS, controlVars)
	}
	for _, line := range []string{"faas_edge_public_front", "faas_public_entry_addrs", "faas_edge_client_limits"} {
		if strings.Contains(controlVars, line) {
			t.Errorf("%s rendered on the control plane:\n%s", line, controlVars)
		}
	}

	// On GCP the forwarding rule's address is the entry address.
	forwarded := strings.Replace(yaml, "      entry_ipv4: 198.51.100.2\n", "      public_ipv4_forwarded: true\n", 1)
	m, err = manifest.Parse([]byte(forwarded))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	files, err = renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	var rendered strings.Builder
	for _, file := range files {
		rendered.Write(file.Body)
	}
	for _, want := range []string{"faas_public_entry_addrs: [\"203.0.113.2\"]\n", "faas_edgednsd_node_addresses: [\"fsn-2.faas=203.0.113.2\"]\n"} {
		if !strings.Contains(rendered.String(), want) {
			t.Errorf("forwarded public_ipv4 render missing %q:\n%s", want, rendered.String())
		}
	}
}

// ADR-20261103163954 §3: public_edge.dns.certificate turns on edgednsd's
// certificate in the managed zone; serve switches the compute edges to it.
func TestRenderManifestAnsibleFiles_EdgeCertificate(t *testing.T) {
	base := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n      public_ipv4: 203.0.113.2\n      entry_ipv4: 198.51.100.2\n", 1) +
		"public_edge:\n  compute_nodes: true\n  entry: both\n  front: none\n  dns:\n    zone_id: zone-1\n    names: [\"*.example.dev\"]\n"
	render := func(t *testing.T, yaml string) (controlVars, computeVars string) {
		t.Helper()
		m, err := manifest.Parse([]byte(yaml))
		if err != nil {
			t.Fatalf("manifest.Parse: %v", err)
		}
		if errs := m.Validate(); errs != nil {
			t.Fatalf("manifest.Validate: %v", errs)
		}
		files, err := renderManifestAnsibleFiles(m, t.TempDir())
		if err != nil {
			t.Fatalf("renderManifestAnsibleFiles: %v", err)
		}
		for _, file := range files {
			switch {
			case strings.HasSuffix(file.Path, "fsn-1.yml"):
				controlVars = string(file.Body)
			case strings.HasSuffix(file.Path, "fsn-2.yml"):
				computeVars = string(file.Body)
			}
		}
		return controlVars, computeVars
	}
	controlVars, computeVars := render(t, base)
	if strings.Contains(controlVars+computeVars, "certificate") || strings.Contains(computeVars, "cert_source") {
		t.Fatalf("no certificate configured, yet one rendered:\n%s\n%s", controlVars, computeVars)
	}
	controlVars, computeVars = render(t, base+"    certificate:\n      names: [\"*.example.dev\"]\n")
	for _, want := range []string{
		"faas_edgednsd_certificate_names: [\"*.example.dev\"]\n",
		"faas_edgednsd_certificate_zone_id: \"zone-1\"\n",
		"faas_edgednsd_acme_ca: \"letsencrypt-staging\"\n",
	} {
		if !strings.Contains(controlVars, want) {
			t.Errorf("control plane vars missing %q:\n%s", want, controlVars)
		}
	}
	if strings.Contains(computeVars, "faas_edge_public_tls_cert_source") {
		t.Errorf("the edges serve the certificate before serve is set:\n%s", computeVars)
	}
	if strings.Contains(controlVars, "faas_edgednsd_ct_") {
		t.Errorf("a transparency watch rendered without its block:\n%s", controlVars)
	}
	controlVars, _ = render(t, base+"    certificate:\n      names: [\"*.example.dev\"]\n      transparency:\n        domain: Example.dev\n        allow_names: [\"example.dev\", \"*.example.dev\"]\n")
	for _, want := range []string{
		"faas_edgednsd_ct_domain: \"example.dev\"\n",
		"faas_edgednsd_ct_allow_names: [\"example.dev\", \"*.example.dev\"]\n",
	} {
		if !strings.Contains(controlVars, want) {
			t.Errorf("control plane vars missing %q:\n%s", want, controlVars)
		}
	}
	// The move to production: edgednsd orders from it while the edges still
	// serve the staging certificate it stored before.
	controlVars, computeVars = render(t, base+"    certificate:\n      names: [\"*.example.dev\"]\n      ca: letsencrypt\n      serve: letsencrypt-staging\n")
	if !strings.Contains(controlVars, "faas_edgednsd_acme_ca: \"letsencrypt\"\n") {
		t.Errorf("control plane vars miss the production CA:\n%s", controlVars)
	}
	for _, want := range []string{"faas_edge_public_tls_cert_source: \"database\"\n", "faas_edge_public_tls_cert_ca: \"letsencrypt-staging\"\n"} {
		if !strings.Contains(computeVars, want) {
			t.Errorf("compute vars missing %q:\n%s", want, computeVars)
		}
		if strings.Contains(controlVars, want) {
			t.Errorf("%q rendered on the control plane", want)
		}
	}
}

// ADR-1141 amendment 2026-10-24: workload_identity.source_dir reaches both
// roles' hosts, so the control plane installs the JWKS and each compute node
// the signing key. Without it nothing renders and issuance stays off.
func TestRenderManifestAnsibleFiles_WorkloadIdentity(t *testing.T) {
	base := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n", 1)
	render := func(t *testing.T, yaml string) string {
		t.Helper()
		m, err := manifest.Parse([]byte(yaml))
		if err != nil {
			t.Fatalf("manifest.Parse: %v", err)
		}
		if errs := m.Validate(); errs != nil {
			t.Fatalf("manifest.Validate: %v", errs)
		}
		files, err := renderManifestAnsibleFiles(m, t.TempDir())
		if err != nil {
			t.Fatalf("renderManifestAnsibleFiles: %v", err)
		}
		var vars strings.Builder
		for _, file := range files {
			if strings.HasSuffix(file.Path, "fsn-1.yml") || strings.HasSuffix(file.Path, "fsn-2.yml") {
				vars.Write(file.Body)
			}
		}
		return vars.String()
	}
	if vars := render(t, base); strings.Contains(vars, "faas_workload_identity_source_dir") {
		t.Fatalf("workload identity rendered without workload_identity:\n%s", vars)
	}
	vars := render(t, base+"workload_identity:\n  source_dir: /srv/faas/workload-identity\n")
	if got := strings.Count(vars, `faas_workload_identity_source_dir: "/srv/faas/workload-identity"`); got != 2 {
		t.Fatalf("source dir rendered on %d of 2 hosts:\n%s", got, vars)
	}
	m, err := manifest.Parse([]byte(base + "workload_identity:\n  source_dir: relative/dir\n"))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs == nil || !strings.Contains(errs.Error(), "workload_identity.source_dir") {
		t.Fatalf("relative source_dir validated: %v", errs)
	}
}

// ADR-1344 §8: postgresql.standby puts the warm standby in its own inventory
// group, outside control_plane and compute_nodes, and tells the primary which
// address to admit for replication. Without it nothing renders.
func TestRenderManifestAnsibleFiles_PostgresStandby(t *testing.T) {
	base := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n", 1)
	withStandby := strings.Replace(base, "  policy: on-boot\n",
		"  policy: on-boot\n  standby:\n    name: standby-1\n    address: 10.42.0.9\n    ssh_host: 198.51.100.9\n", 1)
	for _, tc := range []struct {
		name    string
		yaml    string
		standby bool
	}{
		{name: "absent", yaml: base},
		{name: "declared", yaml: withStandby, standby: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := manifest.Parse([]byte(tc.yaml))
			if err != nil {
				t.Fatalf("manifest.Parse: %v", err)
			}
			if errs := m.Validate(); errs != nil {
				t.Fatalf("manifest.Validate: %v", errs)
			}
			files, err := renderManifestAnsibleFiles(m, t.TempDir())
			if err != nil {
				t.Fatalf("renderManifestAnsibleFiles: %v", err)
			}
			var inventory, controlVars, computeVars, standbyVars string
			for _, file := range files {
				switch {
				case strings.HasSuffix(file.Path, "hosts.ini"):
					inventory = string(file.Body)
				case strings.HasSuffix(file.Path, "fsn-1.yml"):
					controlVars = string(file.Body)
				case strings.HasSuffix(file.Path, "fsn-2.yml"):
					computeVars = string(file.Body)
				case strings.HasSuffix(file.Path, "standby-1.yml"):
					standbyVars = string(file.Body)
				}
			}
			if !tc.standby {
				if strings.Contains(inventory, "postgres_standby") || strings.Contains(controlVars, "faas_postgres_standby") || standbyVars != "" {
					t.Fatalf("standby rendered without postgresql.standby:\n%s\n%s", inventory, controlVars)
				}
				return
			}
			if !strings.Contains(inventory, "[postgres_standby]\nstandby-1\n") {
				t.Errorf("inventory has no postgres_standby group:\n%s", inventory)
			}
			for _, group := range []string{"[control_plane]", "[compute_nodes]"} {
				section := inventory[strings.Index(inventory, group):]
				if next := strings.Index(section[1:], "["); next >= 0 {
					section = section[:next+1]
				}
				if strings.Contains(section, "standby-1") {
					t.Errorf("standby is in %s, which would turn on leases or count it as compute:\n%s", group, inventory)
				}
			}
			if !strings.Contains(controlVars, `faas_postgres_standby_address: "10.42.0.9"`) {
				t.Errorf("primary does not admit the standby:\n%s", controlVars)
			}
			if strings.Contains(computeVars, "faas_postgres_standby") {
				t.Errorf("compute host carries standby vars:\n%s", computeVars)
			}
			for _, want := range []string{`ansible_host: "198.51.100.9"`, `faas_private_address: "10.42.0.9"`, "faas_postgres_standby_mode: true"} {
				if !strings.Contains(standbyVars, want) {
					t.Errorf("standby host vars missing %q:\n%s", want, standbyVars)
				}
			}
		})
	}
}

// ADR 20261025111015: the manifest, not a hand edit, decides whether the
// playbooks own s3-gatewayd.
func TestRenderManifestAnsibleFiles_ObjectStorageGateway(t *testing.T) {
	base := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n", 1)
	render := func(t *testing.T, yaml string) (string, string) {
		t.Helper()
		m, err := manifest.Parse([]byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		if errs := m.Validate(); errs != nil {
			t.Fatal(errs)
		}
		files, err := renderManifestAnsibleFiles(m, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var cp, compute string
		for _, f := range files {
			switch {
			case strings.HasSuffix(f.Path, "fsn-1.yml"):
				cp = string(f.Body)
			case strings.HasSuffix(f.Path, "fsn-2.yml"):
				compute = string(f.Body)
			}
		}
		return cp, compute
	}
	cp, _ := render(t, base)
	if strings.Contains(cp, "faas_object_storage") {
		t.Fatalf("unmanaged manifest rendered gateway vars:\n%s", cp)
	}
	managed := base + "object_storage:\n  gateway: managed\n  config_src: /operator/object-storage.json\n  provider_env_src: /operator/provider.env\n"
	cp, compute := render(t, managed)
	for _, want := range []string{"faas_object_storage_gateway_managed: true\n", `faas_object_storage_config_src: "/operator/object-storage.json"`, `faas_object_storage_provider_env_src: "/operator/provider.env"`} {
		if !strings.Contains(cp, want) {
			t.Errorf("control-plane vars missing %q:\n%s", want, cp)
		}
	}
	if strings.Contains(compute, "faas_object_storage") {
		t.Errorf("compute node got gateway vars:\n%s", compute)
	}
}

// maild is installed on the control plane only when the manifest manages it
// (ADR-20261209094951 slice 8).
func TestRenderManifestAnsibleFiles_InternalMail(t *testing.T) {
	base := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n", 1)
	render := func(t *testing.T, yaml string) (string, string) {
		t.Helper()
		m, err := manifest.Parse([]byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		if errs := m.Validate(); errs != nil {
			t.Fatal(errs)
		}
		files, err := renderManifestAnsibleFiles(m, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var cp, compute string
		for _, f := range files {
			switch {
			case strings.HasSuffix(f.Path, "fsn-1.yml"):
				cp = string(f.Body)
			case strings.HasSuffix(f.Path, "fsn-2.yml"):
				compute = string(f.Body)
			}
		}
		return cp, compute
	}
	if cp, _ := render(t, base); strings.Contains(cp, "faas_internal_mail") {
		t.Fatalf("unmanaged manifest rendered maild vars:\n%s", cp)
	}
	cp, compute := render(t, base+"internal_mail:\n  service: managed\n  env_src: /operator/maild.env\n  age_identity_src: /operator/mail.age\n")
	for _, want := range []string{"faas_internal_mail_managed: true\n", "faas_internal_mail_enabled: true\n",
		`faas_internal_mail_env_src: "/operator/maild.env"`, `faas_internal_mail_age_identity_src: "/operator/mail.age"`} {
		if !strings.Contains(cp, want) {
			t.Errorf("control-plane vars missing %q:\n%s", want, cp)
		}
	}
	if strings.Contains(compute, "faas_internal_mail") {
		t.Errorf("compute node got maild vars:\n%s", compute)
	}
}

// The archive bucket comes from the manifest, on every host; without a
// log_archive section nothing is rendered, so a converge keeps each host's
// existing envelope instead of a bucket hard-coded in the repo.
func TestRenderManifestAnsibleFiles_LogArchive(t *testing.T) {
	base := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n", 1)
	render := func(t *testing.T, yaml string) []string {
		t.Helper()
		m, err := manifest.Parse([]byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		if errs := m.Validate(); errs != nil {
			t.Fatal(errs)
		}
		files, err := renderManifestAnsibleFiles(m, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		var hosts []string
		for _, f := range files {
			if strings.HasSuffix(f.Path, "fsn-1.yml") || strings.HasSuffix(f.Path, "fsn-2.yml") {
				hosts = append(hosts, string(f.Body))
			}
		}
		if len(hosts) != 2 {
			t.Fatalf("rendered %d host files, want 2", len(hosts))
		}
		return hosts
	}
	for _, vars := range render(t, base) {
		if strings.Contains(vars, "faas_log_archive") {
			t.Fatalf("manifest without log_archive rendered archive vars:\n%s", vars)
		}
	}

	gcs := base + "log_archive:\n  bucket: prod-log-archive\n  endpoint: https://storage.googleapis.com\n  auth: gcp_metadata\n"
	for _, vars := range render(t, gcs) {
		for _, want := range []string{`faas_log_archive_bucket: "prod-log-archive"`, `faas_log_archive_endpoint: "https://storage.googleapis.com"`, `faas_log_archive_region: "auto"`, `faas_log_archive_auth_mode: "gcp_metadata"`} {
			if !strings.Contains(vars, want) {
				t.Errorf("host vars missing %q:\n%s", want, vars)
			}
		}
		if strings.Contains(vars, "faas_log_archive_credentials_src") {
			t.Errorf("keyless archive rendered a credentials source:\n%s", vars)
		}
	}

	static := base + "log_archive:\n  bucket: ovh-logs\n  endpoint: https://s3.gra.io.cloud.ovh.net\n  region: gra\n  auth: static\n  credentials_src: /operator/secrets/log-archive.json\n"
	for _, vars := range render(t, static) {
		for _, want := range []string{`faas_log_archive_region: "gra"`, `faas_log_archive_auth_mode: ""`, `faas_log_archive_credentials_src: "/operator/secrets/log-archive.json"`} {
			if !strings.Contains(vars, want) {
				t.Errorf("host vars missing %q:\n%s", want, vars)
			}
		}
	}
}

// ADR-20261031122757: object_storage.compute_nodes runs the object gateway on
// each compute node with the gateway-only credential and its port share,
// rendered from the host's port speed; the control plane gets none of it.
func TestRenderManifestAnsibleFiles_ComputeObjectGateway(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n      port_mbps: 1000\n", 1) +
		"public_edge:\n  compute_nodes: true\n" +
		"object_storage:\n  gateway: managed\n  config_src: /operator/object-storage.json\n  provider_env_src: /operator/provider.env\n  compute_nodes: true\n  gateway_provider_env_src: /operator/gateway-provider.env\n"
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	var controlVars, computeVars string
	for _, file := range files {
		switch {
		case strings.HasSuffix(file.Path, "fsn-1.yml"):
			controlVars = string(file.Body)
		case strings.HasSuffix(file.Path, "fsn-2.yml"):
			computeVars = string(file.Body)
		}
	}
	// 1,000 Mbit/s is 125,000,000 bytes/s; 30% of it is 37,500,000.
	for _, want := range []string{
		"faas_object_gateway_on_compute_nodes: true",
		`faas_object_storage_config_src: "/operator/object-storage.json"`,
		`faas_object_storage_gateway_provider_env_src: "/operator/gateway-provider.env"`,
		"faas_object_gateway_max_bytes_per_second: 37500000",
	} {
		if !strings.Contains(computeVars, want) {
			t.Errorf("compute host vars missing %q:\n%s", want, computeVars)
		}
	}
	if strings.Contains(computeVars, "provider_env_src: \"/operator/provider.env\"") {
		t.Errorf("compute host got the bucket-admin credential:\n%s", computeVars)
	}
	// The control plane scrapes the compute gateways, and holds nothing else
	// of theirs.
	if !strings.Contains(controlVars, "faas_object_gateway_on_compute_nodes: true\n") {
		t.Errorf("control host vars miss the compute gateway switch:\n%s", controlVars)
	}
	if strings.Contains(controlVars, "faas_object_gateway_max_bytes_per_second") || strings.Contains(controlVars, "gateway_provider_env_src") {
		t.Errorf("control host got compute gateway vars:\n%s", controlVars)
	}
	if strings.Contains(computeVars, "public_read") {
		t.Errorf("compute host serves public reads without compute_public_reads:\n%s", computeVars)
	}

	// With compute_public_reads the edge's public reads take 33% of the
	// share and s3-gatewayd the rest: 12,375,000 and 25,125,000 bytes/s.
	m, err = manifest.Parse([]byte(yaml + "  compute_public_reads: true\n"))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	if files, err = renderManifestAnsibleFiles(m, t.TempDir()); err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	for _, file := range files {
		body := string(file.Body)
		switch {
		case strings.HasSuffix(file.Path, "fsn-1.yml"):
			if strings.Contains(body, "public_read") {
				t.Errorf("control host got compute public read vars:\n%s", body)
			}
		case strings.HasSuffix(file.Path, "fsn-2.yml"):
			for _, want := range []string{
				"faas_object_gateway_max_bytes_per_second: 25125000\n",
				"faas_object_public_reads_on_compute_nodes: true\n",
				"faas_object_public_read_max_bytes_per_second: 12375000\n",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("compute host vars missing %q:\n%s", want, body)
				}
			}
		}
	}
}

// ADR-20261110123517: public_edge.overload reaches the compute hosts only, and
// only when it is not off.
func TestRenderManifestAnsibleFiles_EdgeOverload(t *testing.T) {
	for _, tc := range []struct {
		overload, want string
	}{
		{overload: "", want: ""},
		{overload: "  overload: off\n", want: ""},
		{overload: "  overload: observe\n", want: "faas_edge_overload: \"observe\"\n"},
		{overload: "  overload: on\n", want: "faas_edge_overload: \"on\"\n"},
	} {
		yaml := strings.Replace(validManifestYAML,
			"    - name: fsn-1\n      role: control-plane\n",
			"    - name: fsn-1\n      role: control-plane\n      address: 10.42.0.1:7100\n    - name: fsn-2\n      role: compute-only\n      address: 10.42.0.2:50051\n      public_ipv4: 203.0.113.2\n      entry_ipv4: 198.51.100.2\n", 1) +
			"public_edge:\n  compute_nodes: true\n  entry: both\n  front: none\n" + tc.overload
		m, err := manifest.Parse([]byte(yaml))
		if err != nil {
			t.Fatalf("manifest.Parse: %v", err)
		}
		if errs := m.Validate(); errs != nil {
			t.Fatalf("manifest.Validate: %v", errs)
		}
		files, err := renderManifestAnsibleFiles(m, t.TempDir())
		if err != nil {
			t.Fatalf("renderManifestAnsibleFiles: %v", err)
		}
		for _, file := range files {
			body := string(file.Body)
			compute := strings.HasSuffix(file.Path, "fsn-2.yml")
			has := strings.Contains(body, "faas_edge_overload")
			switch {
			case compute && tc.want != "" && !strings.Contains(body, tc.want):
				t.Errorf("%q: compute host vars missing %q:\n%s", tc.overload, tc.want, body)
			case compute && tc.want == "" && has:
				t.Errorf("%q: compute host vars set the overload level:\n%s", tc.overload, body)
			case !compute && has:
				t.Errorf("%q: %s sets the overload level:\n%s", tc.overload, file.Path, body)
			}
		}
	}
}

// ADR-20261117185346 §3: egress.agent_gateway.sessions turns every client
// node's vmmd switch on.
func TestRenderManifestAnsibleFiles_AgentGatewaySessions(t *testing.T) {
	yaml := strings.Replace(validManifestYAML,
		"    - name: fsn-1\n      role: control-plane\n",
		"    - name: fsn-1\n      role: control-plane\n      address: fsn-1.gregale.dev:7100\n"+
			"    - name: fsn-2\n      role: compute-only\n      address: fsn-2.gregale.dev:50051\n"+
			"    - name: fsn-3\n      role: compute-only\n      address: fsn-3.gregale.dev:50051\n", 1)
	yaml += "egress:\n  agent_gateway:\n    tunnel_cidr: 10.78.0.0/16\n    proxy: true\n    per_node: true\n    sessions: true\n"
	m, err := manifest.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("manifest.Parse: %v", err)
	}
	if errs := m.Validate(); errs != nil {
		t.Fatalf("manifest.Validate: %v", errs)
	}
	files, err := renderManifestAnsibleFiles(m, t.TempDir())
	if err != nil {
		t.Fatalf("renderManifestAnsibleFiles: %v", err)
	}
	for _, file := range files {
		base := filepath.Base(file.Path)
		on := strings.Contains(string(file.Body), "faas_agent_egress_gateway: true\n")
		switch base {
		case "fsn-2.yml", "fsn-3.yml":
			if !on {
				t.Errorf("%s lacks faas_agent_egress_gateway:\n%s", base, file.Body)
			}
		case "fsn-1.yml":
			if on {
				t.Errorf("the control plane got the vmmd gateway switch:\n%s", file.Body)
			}
		}
	}
}
