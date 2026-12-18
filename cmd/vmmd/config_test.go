// Tests for vmmd config loading: defaults, missing file, parse errors.
package main

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

func TestLoadConfigSparseInitSnapshots(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	t.Setenv("FAAS_SPARSE_INIT_SNAPSHOTS", "")
	if cfg, err := LoadConfig(path); err != nil || cfg.SparseInitSnapshots {
		t.Fatalf("expected sparse init off by default, err=%v", err)
	}
	if err := os.WriteFile(path, []byte("sparse_init_snapshots = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"", "0", "1"} {
		t.Setenv("FAAS_SPARSE_INIT_SNAPSHOTS", env)
		if cfg, err := LoadConfig(path); err != nil || cfg.SparseInitSnapshots != (env != "0") {
			t.Fatalf("sparse init override %q, err=%v", env, err)
		}
	}
	t.Setenv("FAAS_SPARSE_INIT_SNAPSHOTS", "sometimes")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "FAAS_SPARSE_INIT_SNAPSHOTS") {
		t.Fatalf("expected invalid override error, got %v", err)
	}
}

func TestLoadConfigPublicIfaceEnvConfiguresRuntimePolicy(t *testing.T) {
	t.Setenv("FAAS_PUBLIC_IFACE", "ens4")
	t.Setenv("FAAS_HOST_BRIDGE_CIDR", "10.123.0.0/16")
	t.Setenv("FAAS_PRIVATE_INGRESS_CIDRS", "10.156.0.0/20")
	t.Setenv("FAAS_PRIVATE_INGRESS_TCP_PORTS", "50051,8080,9104")

	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	bridge, err := netip.ParsePrefix(cfg.ComputeNode.HostBridgeCIDR)
	if err != nil {
		t.Fatalf("ParsePrefix: %v", err)
	}
	policy := runtimeHostPolicy(cfg.ComputeNode, bridge, false)
	if policy.PublicIface != "ens4" {
		t.Fatalf("PublicIface = %q, want ens4", policy.PublicIface)
	}
	if policy.MasqueradeCIDR != "10.123.0.0/16" {
		t.Fatalf("MasqueradeCIDR = %q, want 10.123.0.0/16", policy.MasqueradeCIDR)
	}
	rendered := policy.Render()
	if !strings.Contains(rendered, `iifname "br-tenants" oifname "ens4" accept`) {
		t.Fatalf("runtime policy did not render provider interface:\n%s", rendered)
	}
	if !strings.Contains(rendered, `ip saddr 10.156.0.0/20 tcp dport { 50051, 8080, 9104 } accept`) {
		t.Fatalf("runtime policy did not retain private ingress rule:\n%s", rendered)
	}
}

// adr: 372 — the tenant egress gateway interface reaches the runtime host
// policy, so wake-time rebuilds keep tenant egress on the tunnel.
// ADR-20261112030000 amendment 1: the kernel digest comes from the
// firecracker role's drop-in, and a malformed one stops vmmd instead of
// booting a key nothing published.
func TestLoadConfigKernelDigestFromEnvironment(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	t.Setenv("FAAS_VMMD_KERNEL_DIGEST", digest)
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.KernelDigest != digest {
		t.Fatalf("KernelDigest = %q, want %q", cfg.KernelDigest, digest)
	}
	t.Setenv("FAAS_VMMD_KERNEL_DIGEST", "not-a-digest")
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml")); err == nil || !strings.Contains(err.Error(), "kernel_digest") {
		t.Fatalf("LoadConfig error = %v, want kernel_digest validation error", err)
	}
}

func TestLoadConfigTenantEgressIfaceConfiguresRuntimePolicy(t *testing.T) {
	t.Setenv("FAAS_TENANT_EGRESS_IFACE", "wg-tenant")
	t.Setenv("FAAS_HOST_BRIDGE_CIDR", "10.100.0.0/16")
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	bridge := netip.MustParsePrefix(cfg.ComputeNode.HostBridgeCIDR)
	rendered := runtimeHostPolicy(cfg.ComputeNode, bridge, false).Render()
	if !strings.Contains(rendered, `oifname "wg-tenant" masquerade`) || strings.Contains(rendered, `iifname "br-tenants" oifname "eth0" accept`) {
		t.Fatalf("runtime policy did not route tenant egress through wg-tenant:\n%s", rendered)
	}
	t.Setenv("FAAS_TENANT_EGRESS_IFACE", `wg"; flush ruleset`)
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml")); err == nil || !strings.Contains(err.Error(), "tenant_egress_iface") {
		t.Fatalf("LoadConfig error = %v, want tenant_egress_iface validation error", err)
	}
}

// adr: 576 — the service TCP switch reaches the runtime host policy on the
// host's own bridge, so wake-time rebuilds keep the service-address NAT.
func TestLoadConfigServiceTCPConfiguresRuntimePolicy(t *testing.T) {
	t.Setenv("FAAS_HOST_BRIDGE_CIDR", "10.123.0.0/16")
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	bridge := netip.MustParsePrefix(cfg.ComputeNode.HostBridgeCIDR)
	if off := runtimeHostPolicy(cfg.ComputeNode, bridge, true); off.ServiceTCP != nil {
		t.Fatal("service TCP is on without FAAS_SERVICE_TCP_ENABLED")
	}

	t.Setenv("FAAS_SERVICE_TCP_ENABLED", "true")
	cfg, err = LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	for _, tc := range []struct {
		https bool
		ports string
	}{{false, "{ 10080, 10081 }"}, {true, "{ 443, 10080, 10081 }"}} {
		rendered := runtimeHostPolicy(cfg.ComputeNode, bridge, tc.https).Render()
		want := `iifname "br-tenants" ip daddr 198.19.0.0/16 tcp dport ` + tc.ports + ` dnat ip to 10.123.0.1`
		if !strings.Contains(rendered, want) || !strings.Contains(rendered, "meta l4proto tcp dnat ip to 10.123.0.1:10082") {
			t.Fatalf("https=%v: runtime policy lacks the service NAT on the host bridge:\n%s", tc.https, rendered)
		}
	}

	t.Setenv("FAAS_SERVICE_TCP_ENABLED", "sometimes")
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml")); err == nil || !strings.Contains(err.Error(), "FAAS_SERVICE_TCP_ENABLED") {
		t.Fatalf("LoadConfig error = %v, want FAAS_SERVICE_TCP_ENABLED parse error", err)
	}
}

// adr: 1027 — the database route switch Ansible renders from the manifest.
func TestLoadConfigDatabaseRouteFromEnvironment(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil || cfg.ComputeNode.DatabaseRouteEnabled {
		t.Fatalf("default = %v, %v; want off", cfg.ComputeNode.DatabaseRouteEnabled, err)
	}
	t.Setenv("FAAS_VMMD_DATABASE_ROUTE_ENABLED", "true")
	if cfg, err = LoadConfig(filepath.Join(t.TempDir(), "missing.toml")); err != nil || !cfg.ComputeNode.DatabaseRouteEnabled {
		t.Fatalf("with the switch = %v, %v; want on", cfg.ComputeNode.DatabaseRouteEnabled, err)
	}
	t.Setenv("FAAS_VMMD_DATABASE_ROUTE_ENABLED", "maybe")
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml")); err == nil || !strings.Contains(err.Error(), "FAAS_VMMD_DATABASE_ROUTE_ENABLED") {
		t.Fatalf("LoadConfig error = %v, want a parse error", err)
	}
}

func TestLoadConfigRejectsInvalidPublicIface(t *testing.T) {
	t.Setenv("FAAS_PUBLIC_IFACE", `ens4"; flush ruleset`)
	_, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err == nil || !strings.Contains(err.Error(), "public_iface") {
		t.Fatalf("LoadConfig error = %v, want public_iface validation error", err)
	}
}

func TestLoadConfigPrivateNetworkTransportEnvOverlay(t *testing.T) {
	t.Setenv("FAAS_PRIVATE_NETWORK_TRANSPORT_ENABLED", "true")
	t.Setenv("FAAS_PRIVATE_NETWORK_TRANSPORT_INTERFACE", "tailscale0")
	t.Setenv("FAAS_PRIVATE_NETWORK_TRANSPORT_PEERS", "100.64.0.12, 100.64.0.11")
	t.Setenv("FAAS_OVERLAY_IP", "100.64.0.10")

	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.ComputeNode.PrivateNetworkTransportEnabled {
		t.Fatal("transport enabled = false, want true")
	}
	if cfg.ComputeNode.PrivateNetworkTransportInterface != "tailscale0" {
		t.Fatalf("transport interface = %q, want tailscale0", cfg.ComputeNode.PrivateNetworkTransportInterface)
	}
	if got, want := cfg.ComputeNode.PrivateNetworkTransportPeers, []string{"100.64.0.12", "100.64.0.11"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("transport peers = %v, want %v", got, want)
	}
	if cfg.ComputeNode.OverlayIP != "100.64.0.10" {
		t.Fatalf("overlay IP = %q, want 100.64.0.10", cfg.ComputeNode.OverlayIP)
	}
}

func TestLoadConfigRejectsInvalidPrivateNetworkTransportEnabled(t *testing.T) {
	t.Setenv("FAAS_PRIVATE_NETWORK_TRANSPORT_ENABLED", "sometimes")
	_, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err == nil || !strings.Contains(err.Error(), "FAAS_PRIVATE_NETWORK_TRANSPORT_ENABLED") {
		t.Fatalf("LoadConfig error = %v, want named transport-enabled validation error", err)
	}
}

func TestLoadConfig_MissingFileReturnsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.toml")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("missing file: %v", err)
	}
	if cfg.SocketPath != "/run/faas/vmmd.sock" {
		t.Errorf("SocketPath = %q, want default", cfg.SocketPath)
	}
	if cfg.KernelPath != "/srv/fc/base/vmlinux-6.1" {
		t.Errorf("KernelPath = %q, want default", cfg.KernelPath)
	}
	if cfg.OwnerUser != "faas-vmmd" {
		t.Errorf("OwnerUser = %q, want default", cfg.OwnerUser)
	}
	if cfg.MetricsAddr != "" {
		t.Errorf("MetricsAddr = %q, want empty (disabled)", cfg.MetricsAddr)
	}
	if cfg.RestoreConcurrency != 3 {
		t.Errorf("RestoreConcurrency = %d, want default 3", cfg.RestoreConcurrency)
	}
	// Issue #95: server-mTLS paths default empty.
	if cfg.ListenAddr != "" || cfg.TLSCertPath != "" || cfg.TLSKeyPath != "" || cfg.TLSCAPath != "" {
		t.Errorf("TLS/listen defaults not all empty: %+v", cfg)
	}
	// PR scale-out readiness #4 asserted this against
	// api.DefaultComputeNodeCeilingMB to prove config.go routed through a
	// shared helper rather than a literal. That intent still holds, but the
	// ceiling is now derived from the host: on the 64 GB reference box the
	// derivation resolves to DefaultComputeNodeCeilingMB, while on a
	// CI runner it is correctly much smaller. Asserting the constant here
	// would pass on macOS (where detection is stubbed to 0 and the legacy
	// fallback applies) and fail on Linux — so assert the derivation, which
	// is the real wiring under test.
	want := api.DeriveNodeSizing(hostMemTotalMB(), hostCPUs())
	if got := cfg.ComputeNode.AdmissionCeilingMB; got != want.AdmissionCeilingMB {
		t.Errorf("ComputeNode.AdmissionCeilingMB = %d, want %d (derived for this host)",
			got, want.AdmissionCeilingMB)
	}
	if cfg.ComputeNode.AdmissionCeilingMB <= 0 {
		t.Errorf("ceiling must stay positive for the migration 00123 CHECK, got %d",
			cfg.ComputeNode.AdmissionCeilingMB)
	}
}

// adr: 149 — prepared wake networks are on by default; vmmd.toml or
// FAAS_PREPARED_NETWORKS can still size or disable the cache.
func TestLoadConfig_PreparedNetworksDefaultOnAndOverridable(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PreparedNetworks != api.DefaultPreparedNetworkCacheSize || cfg.PreparedNetworks == 0 || cfg.PreparedNetworksExplicit {
		t.Errorf("PreparedNetworks = %d (explicit %v), want default %d", cfg.PreparedNetworks, cfg.PreparedNetworksExplicit, api.DefaultPreparedNetworkCacheSize)
	}

	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, []byte("prepared_networks = 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err = LoadConfig(path); err != nil || cfg.PreparedNetworks != 0 || !cfg.PreparedNetworksExplicit {
		t.Errorf("TOML prepared_networks = 0: got %d (explicit %v), err %v; want explicitly disabled", cfg.PreparedNetworks, cfg.PreparedNetworksExplicit, err)
	}

	// Native recovery refuses the cache (ADR-568): the default yields to
	// it, while an explicit size is kept so vmmd still reports the conflict.
	native := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(native, []byte("native_process_recovery = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err = LoadConfig(native); err != nil || cfg.PreparedNetworks != 0 {
		t.Errorf("native_process_recovery default: got %d, err %v; want disabled", cfg.PreparedNetworks, err)
	}
	if err := os.WriteFile(native, []byte("native_process_recovery = true\nprepared_networks = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err = LoadConfig(native); err != nil || cfg.PreparedNetworks != 2 {
		t.Errorf("native_process_recovery explicit: got %d, err %v; want 2", cfg.PreparedNetworks, err)
	}

	t.Setenv("FAAS_PREPARED_NETWORKS", "0")
	if cfg, err = LoadConfig(filepath.Join(t.TempDir(), "missing.toml")); err != nil || cfg.PreparedNetworks != 0 || !cfg.PreparedNetworksExplicit {
		t.Errorf("FAAS_PREPARED_NETWORKS=0: got %d (explicit %v), err %v; want explicitly disabled", cfg.PreparedNetworks, cfg.PreparedNetworksExplicit, err)
	}
}

func TestLoadConfig_RestoreConcurrencyOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, []byte("restore_concurrency = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig TOML override: %v", err)
	}
	if cfg.RestoreConcurrency != 2 {
		t.Errorf("RestoreConcurrency = %d, want TOML override 2", cfg.RestoreConcurrency)
	}

	t.Setenv("FAAS_RESTORE_CONCURRENCY", "4")
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig env override: %v", err)
	}
	if cfg.RestoreConcurrency != 4 {
		t.Errorf("RestoreConcurrency = %d, want env override 4", cfg.RestoreConcurrency)
	}
}

func TestLoadConfig_RejectsInvalidRestoreConcurrency(t *testing.T) {
	for _, value := range []string{"0", "65", "bad"} {
		t.Run("env_"+value, func(t *testing.T) {
			t.Setenv("FAAS_RESTORE_CONCURRENCY", value)
			_, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
			if err == nil || !strings.Contains(err.Error(), "FAAS_RESTORE_CONCURRENCY") {
				t.Fatalf("LoadConfig env %q error = %v, want named validation error", value, err)
			}
		})
	}
	for _, value := range []string{"0", "65"} {
		t.Run("toml_"+value, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "vmmd.toml")
			if err := os.WriteFile(path, []byte("restore_concurrency = "+value+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadConfig(path)
			if err == nil || !strings.Contains(err.Error(), "restore_concurrency") {
				t.Fatalf("LoadConfig TOML %q error = %v, want named validation error", value, err)
			}
		})
	}
}

func TestLoadConfig_OverridesFromTOML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	body := `
socket_path = "/run/faas/other.sock"
listen_addr = "tcp://0.0.0.0:50051"
tls_cert_path = "/etc/faas/tls/vmmd.crt"
tls_key_path = "/etc/faas/tls/vmmd.key"
tls_ca_path = "/etc/faas/tls/ca.pem"
metrics_addr = "127.0.0.1:9090"
owner_user = "vmmd-other"
kernel_path = "/srv/fc/alt/vmlinux"
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.SocketPath != "/run/faas/other.sock" {
		t.Errorf("SocketPath = %q", cfg.SocketPath)
	}
	if cfg.ListenAddr != "tcp://0.0.0.0:50051" {
		t.Errorf("ListenAddr = %q", cfg.ListenAddr)
	}
	if cfg.TLSCertPath == "" || cfg.TLSKeyPath == "" || cfg.TLSCAPath == "" {
		t.Errorf("TLS path overrides not all set: %+v", cfg)
	}
	if cfg.MetricsAddr != "127.0.0.1:9090" {
		t.Errorf("MetricsAddr = %q", cfg.MetricsAddr)
	}
	if cfg.OwnerUser != "vmmd-other" {
		t.Errorf("OwnerUser = %q", cfg.OwnerUser)
	}
	if cfg.KernelPath != "/srv/fc/alt/vmlinux" {
		t.Errorf("KernelPath = %q", cfg.KernelPath)
	}
	// node_key_path override (ADR-053). The default (empty string)
	// is the "use the env var or canonical default" sentinel;
	// setting it explicitly means "load from THIS path".
	// The Override body above doesn't include the key, so this
	// stays empty — see TestLoadConfig_NodeKeyPathOverride below
	// for the positive case.
	if cfg.NodeKeyPath != "" {
		t.Errorf("NodeKeyPath = %q, want empty (not in toml body)", cfg.NodeKeyPath)
	}
}

// TestLoadConfig_RoutingEnvironmentOverlay pins the deployment-owned
// systemd drop-in path used by multi-box hosts. This keeps the routable
// target in Ansible configuration and removes the need for a post-boot DB
// patch, while preserving the separate wildcard bind address.
func TestLoadConfig_RoutingEnvironmentOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAAS_VMMD_LISTEN_ADDR", "tcp://0.0.0.0:50051")
	t.Setenv("FAAS_VMMD_TARGET_URL", "tcp://fsn-2.internal:50051")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ListenAddr != "tcp://0.0.0.0:50051" {
		t.Errorf("ListenAddr = %q, want tcp bind target", cfg.ListenAddr)
	}
	if cfg.ComputeNode.TargetURL != "tcp://fsn-2.internal:50051" {
		t.Errorf("ComputeNode.TargetURL = %q, want routable dial target", cfg.ComputeNode.TargetURL)
	}
}

// TestLoadConfig_NodeKeyPathOverride pins the wiring between
// vmmd.toml and loadNodeSigningKey (ADR-053). Without this seam,
// operators using a non-canonical install path (air-gapped fleet,
// tmpdir in CI, read-only PKI mount) would have to set
// FAAS_VMMD_NODE_KEY_PATH per-process instead of declaratively in
// the toml. The canonical install leaves NodeKeyPath empty; only
// override-bearing fixtures set it.
func TestLoadConfig_NodeKeyPathOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	body := `node_key_path = "/etc/faas/secrets/vmmd/node.key"` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.NodeKeyPath != "/etc/faas/secrets/vmmd/node.key" {
		t.Errorf("NodeKeyPath = %q, want %q",
			cfg.NodeKeyPath, "/etc/faas/secrets/vmmd/node.key")
	}
}

func TestLoadConfig_PartialTOMLKeepsDefaults(t *testing.T) {
	// Only override one field; the rest must stay at the defaults.
	path := filepath.Join(t.TempDir(), "partial.toml")
	body := `metrics_addr = "127.0.0.1:9090"` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.MetricsAddr != "127.0.0.1:9090" {
		t.Errorf("MetricsAddr = %q", cfg.MetricsAddr)
	}
	if cfg.SocketPath != "/run/faas/vmmd.sock" {
		t.Errorf("SocketPath = %q (default lost after partial unmarshal)", cfg.SocketPath)
	}
}

// TestLoadConfig_DefaultNodeSizing pins the issue #938 / PR-A wiring between
// cmd/vmmd/config.go and pkg/api, now that sizing is derived from the host
// rather than fixed at the single-box constants. The default must still
// satisfy migration 00123's vcpu_budget > 0 CHECK on every machine, and must
// never advertise more memory than the host actually has — that was the bug:
// a 16 GiB node registering 56,000 MB and a 47,600 MB ceiling.
//
// Asserted against DeriveNodeSizing rather than the raw constants so the test
// is meaningful on a CI runner as well as on the 64 GB reference box, where
// the derivation resolves to exactly api.VCPUSlots / 47,600.
func TestLoadConfig_DefaultNodeSizing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	want := api.DeriveNodeSizing(hostMemTotalMB(), hostCPUs())
	if cfg.ComputeNode.VCPUBudget != want.VCPUSlots {
		t.Errorf("ComputeNode.VCPUBudget = %d, want %d (derived for this host)",
			cfg.ComputeNode.VCPUBudget, want.VCPUSlots)
	}
	if cfg.ComputeNode.AdmissionCeilingMB != want.AdmissionCeilingMB {
		t.Errorf("ComputeNode.AdmissionCeilingMB = %d, want %d (derived for this host)",
			cfg.ComputeNode.AdmissionCeilingMB, want.AdmissionCeilingMB)
	}
	if cfg.ComputeNode.VCPUBudget <= 0 || cfg.ComputeNode.AdmissionCeilingMB <= 0 {
		t.Errorf("sizing must stay positive for the migration 00123 CHECK: %+v", cfg.ComputeNode)
	}
	// The overcommit bug, pinned: never advertise more RAM than the host has.
	if hostMem := hostMemTotalMB(); hostMem > 0 && cfg.ComputeNode.MemMB > hostMem {
		t.Errorf("ComputeNode.MemMB = %d exceeds the host's real %d MB",
			cfg.ComputeNode.MemMB, hostMem)
	}
}

// TestLoadConfig_VCPUBudgetOverride: a per-host [compute_node].vcpu_budget
// flows through verbatim to ComputeNodeConfig.VCPUBudget.
func TestLoadConfig_VCPUBudgetOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	body := `
[compute_node]
vcpu_budget = 40
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ComputeNode.VCPUBudget != 40 {
		t.Errorf("ComputeNode.VCPUBudget = %d, want 40 (operator override)", cfg.ComputeNode.VCPUBudget)
	}
}

// TestLoadConfig_RejectsNonPositiveVCPUBudget: non-positive values
// must fail at LoadConfig so the migration 00123 CHECK
// (vcpu_budget > 0) cannot trip the self-registration upsert.
func TestLoadConfig_RejectsNonPositiveVCPUBudget(t *testing.T) {
	cases := []struct {
		name, body string
	}{
		{"zero", `
[compute_node]
vcpu_budget = 0
`},
		{"negative", `
[compute_node]
vcpu_budget = -1
`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "vmmd.toml")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadConfig(path)
			if err == nil {
				t.Fatalf("expected non-positive vcpu_budget to be rejected")
			}
			if !strings.Contains(err.Error(), "vcpu_budget") {
				t.Errorf("error %q should name vcpu_budget", err.Error())
			}
		})
	}
}

// TestLoadConfig_FAASVCPUBudgetOverride pins the env-overlay seam
// (issue #938 / PR-A): FAAS_VCPU_BUDGET wins over the TOML value when
// both are set, mirroring the FAAS_NODE_NAME / FAAS_HOST_BRIDGE_CIDR
// pattern. Empty keeps the TOML value.
func TestLoadConfig_FAASVCPUBudgetOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	body := `
[compute_node]
vcpu_budget = 40
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAAS_VCPU_BUDGET", "80")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ComputeNode.VCPUBudget != 80 {
		t.Errorf("ComputeNode.VCPUBudget = %d, want 80 (env override)", cfg.ComputeNode.VCPUBudget)
	}
}

func TestLoadConfig_ComputeCapacityEnvOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	body := `
[compute_node]
vpcpus = 160
mem_mb = 56000
max_concurrency = 200
admission_ceiling_mb = 47600
vcpu_budget = 160
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAAS_COMPUTE_VCPUS", "4")
	t.Setenv("FAAS_COMPUTE_MEM_MB", "15985")
	t.Setenv("FAAS_COMPUTE_MAX_CONCURRENCY", "20")
	t.Setenv("FAAS_COMPUTE_ADMISSION_CEILING_MB", "13587")
	t.Setenv("FAAS_VCPU_BUDGET", "32")

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	got := cfg.ComputeNode
	if got.VPCPUs != 4 || got.MemMB != 15985 || got.MaxConcurrency != 20 ||
		got.AdmissionCeilingMB != 13587 || got.VCPUBudget != 32 {
		t.Fatalf("ComputeNode capacity = %+v, want host-derived 4/15985/20/13587/32", got)
	}
}

func TestLoadConfig_ComputeCapacityEnvRejectsNonPositive(t *testing.T) {
	for _, name := range []string{
		"FAAS_COMPUTE_VCPUS",
		"FAAS_COMPUTE_MEM_MB",
		"FAAS_COMPUTE_MAX_CONCURRENCY",
		"FAAS_COMPUTE_ADMISSION_CEILING_MB",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "0")
			_, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("LoadConfig error = %v, want named positive-integer validation", err)
			}
		})
	}
}

// TestLoadConfig_FAASVCPUBudgetRejectsNonPositive pins the env-overlay
// validator (issue #938 / PR-A): non-positive FAAS_VCPU_BUDGET fails
// at LoadConfig rather than at the upsert.
func TestLoadConfig_FAASVCPUBudgetRejectsNonPositive(t *testing.T) {
	t.Setenv("FAAS_VCPU_BUDGET", "0")
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	_, err := LoadConfig(path)
	if err == nil {
		t.Fatal("expected non-positive FAAS_VCPU_BUDGET to be rejected")
	}
	if !strings.Contains(err.Error(), "FAAS_VCPU_BUDGET") {
		t.Errorf("error %q should name FAAS_VCPU_BUDGET", err.Error())
	}
}

func TestLoadConfig_BadTOMLErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.toml")
	if err := os.WriteFile(path, []byte("not valid toml === ==="), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadConfig(path)
	if err == nil {
		t.Fatal("expected parse error")
	}
	if !strings.Contains(err.Error(), "parse") {
		t.Errorf("error %q should mention parse failure", err.Error())
	}
}

func TestLoadConfig_ReadErrorOther(t *testing.T) {
	// A path that exists but is a directory produces a non-ENOENT read error.
	dir := t.TempDir()
	_, err := LoadConfig(dir)
	if err == nil {
		t.Fatal("expected error reading a directory")
	}
	if strings.Contains(err.Error(), "not found") {
		t.Errorf("error %q should not be 'not found' — directory read is a real error", err.Error())
	}
}

// TestLoadConfig_RejectsOverlayCIDRInsideDenySet pins the M3
// load-time validator: an [compute_node].overlay_cidr that's a
// subset of any §11 deny entry (RFC1918 / CGNAT / link-local) MUST
// fail at LoadConfig, NOT at the first EgressPolicyChanged reload
// where the renderer would panic. The error must name BOTH the
// offending overlay CIDR and the swallowing deny entry so the
// operator can fix it without re-reading spec §11.
func TestLoadConfig_RejectsOverlayCIDRInsideDenySet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	toml := []byte(`
[compute_node]
name = "vmmd-fsn-2"
overlay_cidr = "10.0.0.0/16"  # subset of §11 10.0.0.0/8 deny
`)
	if err := os.WriteFile(path, toml, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadConfig(path)
	if err == nil {
		t.Fatal("LoadConfig must reject overlay_cidr inside §11 deny set; got nil")
	}
	if !strings.Contains(err.Error(), "overlay_cidr") {
		t.Errorf("error %q must name the offending field for operator grep", err.Error())
	}
	if !strings.Contains(err.Error(), "10.0.0.0/16") {
		t.Errorf("error %q must name the offending overlay CIDR", err.Error())
	}
	if !strings.Contains(err.Error(), "10.0.0.0/8") {
		t.Errorf("error %q must name the swallowing deny entry", err.Error())
	}
}

// TestLoadConfig_AcceptsOverlayCIDROutsideDenySet pins the happy
// path: a public-range overlay (TEST-NET-3 203.0.113.0/24) loads
// without error. Default-empty overlay_cidr (single-host dev) is
// also accepted (covered by TestLoadConfig_OverridesFromTOML).
func TestLoadConfig_AcceptsOverlayCIDROutsideDenySet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	toml := []byte(`
[compute_node]
name = "vmmd-fsn-2"
overlay_cidr = "203.0.113.0/24"  # TEST-NET-3; outside §11 deny set
`)
	if err := os.WriteFile(path, toml, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig must accept public-range overlay CIDR; got %v", err)
	}
	if cfg.ComputeNode.OverlayCIDR != "203.0.113.0/24" {
		t.Errorf("overlay_cidr not loaded: got %q", cfg.ComputeNode.OverlayCIDR)
	}
}

// Issue #95: ResolveListenTarget prefers listen_addr, falls back to
// unix://+socket_path. The fallback must remain unchanged for
// single-box deployments.
func TestConfig_ResolveListenTarget(t *testing.T) {
	c := &Config{SocketPath: "/run/faas/vmmd.sock"}
	if got := c.ResolveListenTarget(); got != "unix:///run/faas/vmmd.sock" {
		t.Errorf("fallback = %q, want unix:///run/faas/vmmd.sock", got)
	}
	c.ListenAddr = "tcp://0.0.0.0:50051"
	if got := c.ResolveListenTarget(); got != "tcp://0.0.0.0:50051" {
		t.Errorf("explicit = %q, want tcp://0.0.0.0:50051", got)
	}
}

// Issue #95: LoadServerTLS rejects partial cluster — the wire helper
// names the missing fields. Empty config returns (nil, nil) and is the
// single-box path.
func TestConfig_LoadServerTLS(t *testing.T) {
	c := &Config{}
	tls, err := c.LoadServerTLS()
	if err != nil || tls != nil {
		t.Errorf("all-empty: tls=%v err=%v, want nil", tls, err)
	}

	c.TLSCertPath = "/some/cert"
	if _, err := c.LoadServerTLS(); err == nil {
		t.Errorf("partial (cert only): expected error naming missing fields")
	} else if !strings.Contains(err.Error(), "tls_key_path") || !strings.Contains(err.Error(), "tls_ca_path") {
		t.Errorf("err = %q, want both tls_key_path and tls_ca_path named", err.Error())
	}
}

// TestValidateHostBridgeCIDR covers the Gap #3 wiring gate. The
// canonical use case (an operator setting a per-host RFC1918 /16 —
// the default is 10.100.0.0/16) MUST pass: the deny catalog is for
// tenant egress, not host infrastructure. The two narrow rejection
// paths remain: non-/16 prefix length and non-network-form input.
func TestValidateHostBridgeCIDR(t *testing.T) {
	cases := []struct {
		name      string
		cidr      string
		wantErr   bool
		wantConta string // substring expected in the error message
	}{
		{
			name:    "canonical RFC1918 default passes",
			cidr:    "10.100.0.0/16",
			wantErr: false,
		},
		{
			name:    "operator-chosen 10.42.0.0/16 passes",
			cidr:    "10.42.0.0/16",
			wantErr: false,
		},
		{
			name:    "172.16.0.0/16 passes",
			cidr:    "172.16.0.0/16",
			wantErr: false,
		},
		{
			name:    "192.168.0.0/16 passes",
			cidr:    "192.168.0.0/16",
			wantErr: false,
		},
		{
			name:    "100.64.0.0/16 (CGN) passes",
			cidr:    "100.64.0.0/16",
			wantErr: false,
		},
		{
			name:      "non-/16 rejected",
			cidr:      "10.100.0.0/24",
			wantErr:   true,
			wantConta: "prefix length must be /16",
		},
		{
			name:      "non-network-form rejected (host bits set)",
			cidr:      "10.42.0.5/16",
			wantErr:   true,
			wantConta: "not in network form",
		},
		{
			name:      "non-network-form rejected (host bits set, different position)",
			cidr:      "10.100.0.255/16",
			wantErr:   true,
			wantConta: "not in network form",
		},
		{
			name:      "unparseable CIDR rejected",
			cidr:      "not-a-cidr",
			wantErr:   true,
			wantConta: "parse",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateHostBridgeCIDR(tc.cidr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("validateHostBridgeCIDR(%q) = nil, want error containing %q", tc.cidr, tc.wantConta)
				}
				if !strings.Contains(err.Error(), tc.wantConta) {
					t.Errorf("validateHostBridgeCIDR(%q) error %q does not contain %q", tc.cidr, err, tc.wantConta)
				}
				return
			}
			if err != nil {
				t.Errorf("validateHostBridgeCIDR(%q) = %v, want nil", tc.cidr, err)
			}
		})
	}
}

// TestTargetURLIsWildcardDial is the unit-level pin for the issue #900
// raw-string detector. Every shape the operator might paste into
// [compute_node].target_url is exhaustively covered: IPv4 wildcard, IPv6
// wildcard, routable IP, FQDN, unix://, dns://, and parse failures. The
// (wildcard, err) tuple is asserted directly so a future refactor that
// over-rejects (treats FQDN as wildcard) or under-rejects (accepts
// 0.0.0.0) surfaces here.
func TestTargetURLIsWildcardDial(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		wantWild   bool
		wantErrSub string // empty = no error expected
	}{
		{"ipv4-0.0.0.0 wildcard", "tcp://0.0.0.0:50051", true, ""},
		{"ipv6-:: wildcard", "tcp://[::]:50051", true, ""},
		{"ipv4-routable accepted", "tcp://100.64.0.1:50051", false, ""},
		{"ipv4-routable-192.168 accepted", "tcp://192.168.1.10:50051", false, ""},
		{"fqdn accepted", "tcp://vmmd-2.faas:50051", false, ""},
		{"fqdn-with-dots accepted", "tcp://vmmd.us-east-1.faas:50051", false, ""},
		{"unix-scheme accepted", "unix:///run/faas/vmmd.sock", false, ""},
		{"dns-scheme accepted", "dns:///vmmd-2.faas:50051", false, ""},
		{"bogus-scheme parse error", "bogus://nope", false, "parse"},
		{"empty-host-parse error", "tcp://", false, "parse"},
		{"missing-port-parse error", "tcp://0.0.0.0", false, "parse"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wildcard, err := targetURLIsWildcardDial(tc.raw)
			if tc.wantErrSub != "" {
				if err == nil {
					t.Fatalf("targetURLIsWildcardDial(%q) = nil err, want containing %q", tc.raw, tc.wantErrSub)
				}
				if !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Errorf("targetURLIsWildcardDial(%q) err = %q, want containing %q", tc.raw, err, tc.wantErrSub)
				}
				return
			}
			if err != nil {
				t.Fatalf("targetURLIsWildcardDial(%q) unexpected error: %v", tc.raw, err)
			}
			if wildcard != tc.wantWild {
				t.Errorf("targetURLIsWildcardDial(%q) wildcard = %v, want %v", tc.raw, wildcard, tc.wantWild)
			}
		})
	}
}

// TestLoadConfig_RejectsWildcardTargetURL pins the load-time gate for
// issue #900. The accepted shapes (FQDN, routable IP, unix://, dns://,
// empty) load without error; the wildcard bind forms (0.0.0.0, ::) are
// rejected with the canonical "bind form" message that names the
// offending field for operator grep. The gate fires regardless of
// whether overlay_ip is also set — the explicit override is the
// load-bearing path and the fallback chain is not in scope here.
func TestLoadConfig_RejectsWildcardTargetURL(t *testing.T) {
	reject := []struct {
		name string
		toml string
	}{
		{
			name: "ipv4 wildcard",
			toml: `
[compute_node]
name = "vmmd-fsn-2"
target_url = "tcp://0.0.0.0:50051"
`,
		},
		{
			name: "ipv6 wildcard",
			toml: `
[compute_node]
name = "vmmd-fsn-2"
target_url = "tcp://[::]:50051"
`,
		},
		{
			name: "ipv4 wildcard even with overlay_ip set",
			toml: `
[compute_node]
name = "vmmd-fsn-2"
target_url = "tcp://0.0.0.0:50051"
overlay_ip = "100.64.0.1"
`,
		},
		{
			name: "ipv6 wildcard even with overlay_ip set",
			toml: `
[compute_node]
name = "vmmd-fsn-2"
target_url = "tcp://[::]:50051"
overlay_ip = "100.64.0.1"
`,
		},
	}
	for _, tc := range reject {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "vmmd.toml")
			if err := os.WriteFile(path, []byte(tc.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadConfig(path)
			if err == nil {
				t.Fatalf("LoadConfig must reject wildcard target_url; got nil")
			}
			if !strings.Contains(err.Error(), "target_url") {
				t.Errorf("error %q must name target_url for operator grep", err.Error())
			}
			if !strings.Contains(err.Error(), "bind form") {
				t.Errorf("error %q must indicate bind form (4-line operator guidance)", err.Error())
			}
			// Don't pin the doc URL — the load-time path only
			// attaches it when the full reproduction path is
			// available; the LoadConfig error is the canonical
			// operator-facing shape.
		})
	}
}

// TestLoadConfig_AcceptsRoutableTargetURL pins the inverse: the
// issue #900 wildcard gate is narrowly scoped to bind forms. Operators
// on a multi-box fleet set [compute_node].target_url to a routable
// FQDN or IP; that path is accepted. Default-empty target_url
// (single-box dev) is also accepted (covered by
// TestLoadConfig_MissingFileReturnsDefaults).
func TestLoadConfig_AcceptsRoutableTargetURL(t *testing.T) {
	accept := []struct {
		name string
		toml string
		want string
	}{
		{
			name: "fqdn",
			toml: `
[compute_node]
name = "vmmd-fsn-2"
target_url = "tcp://vmmd-2.faas:50051"
`,
			want: "tcp://vmmd-2.faas:50051",
		},
		{
			name: "routable ipv4",
			toml: `
[compute_node]
name = "vmmd-fsn-2"
target_url = "tcp://100.64.0.1:50051"
`,
			want: "tcp://100.64.0.1:50051",
		},
		{
			name: "unix-scheme",
			toml: `
[compute_node]
name = "vmmd-fsn-2"
target_url = "unix:///run/faas/vmmd.sock"
`,
			want: "unix:///run/faas/vmmd.sock",
		},
		{
			name: "dns-scheme",
			toml: `
[compute_node]
name = "vmmd-fsn-2"
target_url = "dns:///vmmd-2.faas:50051"
`,
			want: "dns:///vmmd-2.faas:50051",
		},
	}
	for _, tc := range accept {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "vmmd.toml")
			if err := os.WriteFile(path, []byte(tc.toml), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatalf("LoadConfig must accept %q; got %v", tc.want, err)
			}
			if cfg.ComputeNode.TargetURL != tc.want {
				t.Errorf("TargetURL = %q, want %q", cfg.ComputeNode.TargetURL, tc.want)
			}
		})
	}
}

// TestConfig_MetricsListener_Defaults / OverridesRespected — ADR-122
// canonical shape (mirrors cmd/meterd/config_test.go).
func TestConfig_MetricsListener_Defaults(t *testing.T) {
	c := &Config{}
	read, write, idle, mhb := c.MetricsListener()
	if read != time.Duration(api.MetricsReadTimeoutSecondsDefault)*time.Second {
		t.Errorf("read=%v want %v", read, api.MetricsReadTimeoutSecondsDefault)
	}
	if write != time.Duration(api.MetricsWriteTimeoutSecondsDefault)*time.Second {
		t.Errorf("write=%v want %v", write, api.MetricsWriteTimeoutSecondsDefault)
	}
	if idle != time.Duration(api.MetricsIdleTimeoutSecondsDefault)*time.Second {
		t.Errorf("idle=%v want %v", idle, api.MetricsIdleTimeoutSecondsDefault)
	}
	if mhb != api.DefaultMaxHeaderBytes {
		t.Errorf("mhb=%v want %v", mhb, api.DefaultMaxHeaderBytes)
	}
}

func TestConfig_MetricsListener_OverridesRespected(t *testing.T) {
	c := &Config{
		MetricsReadTimeout:    30 * time.Second,
		MetricsWriteTimeout:   45 * time.Second,
		MetricsIdleTimeout:    120 * time.Second,
		MetricsMaxHeaderBytes: 4 << 20,
	}
	read, write, idle, mhb := c.MetricsListener()
	if read != 30*time.Second || write != 45*time.Second || idle != 120*time.Second || mhb != int64(4<<20) {
		t.Errorf("override lost: read=%v write=%v idle=%v mhb=%v", read, write, idle, mhb)
	}
}

// adr: 224 — the restore working-set prefetch is on by default; TOML can
// disable it and FAAS_RESTORE_PREFETCH overrides TOML in either direction.
func TestLoadConfig_RestorePrefetchSwitch(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DisableRestorePrefetch {
		t.Fatal("restore prefetch must default to enabled")
	}
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, []byte("disable_restore_prefetch = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env      string
		disabled bool
	}{{"", true}, {"1", false}, {"true", false}, {"0", true}, {"false", true}} {
		t.Run("env="+tc.env, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("FAAS_RESTORE_PREFETCH", tc.env)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DisableRestorePrefetch != tc.disabled {
				t.Fatalf("DisableRestorePrefetch = %v, want %v", cfg.DisableRestorePrefetch, tc.disabled)
			}
		})
	}
	t.Setenv("FAAS_RESTORE_PREFETCH", "sometimes")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "FAAS_RESTORE_PREFETCH") {
		t.Fatalf("invalid FAAS_RESTORE_PREFETCH error = %v, want named validation error", err)
	}
}

// adr: 907 — free page reporting is on by default; TOML can disable it and
// FAAS_FREE_PAGE_REPORTING overrides TOML in either direction.
func TestLoadConfig_FreePageReportingSwitch(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DisableFreePageReporting {
		t.Fatal("free page reporting must default to enabled")
	}
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, []byte("disable_free_page_reporting = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env      string
		disabled bool
	}{{"", true}, {"1", false}, {"true", false}, {"0", true}, {"false", true}} {
		t.Run("env="+tc.env, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("FAAS_FREE_PAGE_REPORTING", tc.env)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DisableFreePageReporting != tc.disabled {
				t.Fatalf("DisableFreePageReporting = %v, want %v", cfg.DisableFreePageReporting, tc.disabled)
			}
		})
	}
	t.Setenv("FAAS_FREE_PAGE_REPORTING", "sometimes")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "FAAS_FREE_PAGE_REPORTING") {
		t.Fatalf("invalid FAAS_FREE_PAGE_REPORTING error = %v, want named validation error", err)
	}
}

// adr: 20261109120000 — the restore clock advance is on by default; TOML can
// disable it and FAAS_RESTORE_CLOCK_REALTIME overrides TOML in either direction.
func TestLoadConfig_RestoreClockRealtimeSwitch(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DisableRestoreClockRealtime {
		t.Fatal("restore clock advance must default to enabled")
	}
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, []byte("disable_restore_clock_realtime = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env      string
		disabled bool
	}{{"", true}, {"1", false}, {"true", false}, {"0", true}, {"false", true}} {
		t.Run("env="+tc.env, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("FAAS_RESTORE_CLOCK_REALTIME", tc.env)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DisableRestoreClockRealtime != tc.disabled {
				t.Fatalf("DisableRestoreClockRealtime = %v, want %v", cfg.DisableRestoreClockRealtime, tc.disabled)
			}
		})
	}
	t.Setenv("FAAS_RESTORE_CLOCK_REALTIME", "sometimes")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "FAAS_RESTORE_CLOCK_REALTIME") {
		t.Fatalf("invalid FAAS_RESTORE_CLOCK_REALTIME error = %v, want named validation error", err)
	}
}

// adr: 20261109130000 — connection release before destroy is on by default;
// TOML can disable it and FAAS_RELEASE_CONNECTIONS_ON_DESTROY overrides TOML.
func TestLoadConfig_ReleaseConnectionsOnDestroySwitch(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DisableReleaseConnectionsOnDestroy {
		t.Fatal("connection release must default to enabled")
	}
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, []byte("disable_release_connections_on_destroy = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env      string
		disabled bool
	}{{"", true}, {"1", false}, {"true", false}, {"0", true}, {"false", true}} {
		t.Run("env="+tc.env, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("FAAS_RELEASE_CONNECTIONS_ON_DESTROY", tc.env)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DisableReleaseConnectionsOnDestroy != tc.disabled {
				t.Fatalf("DisableReleaseConnectionsOnDestroy = %v, want %v", cfg.DisableReleaseConnectionsOnDestroy, tc.disabled)
			}
		})
	}
	t.Setenv("FAAS_RELEASE_CONNECTIONS_ON_DESTROY", "sometimes")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "FAAS_RELEASE_CONNECTIONS_ON_DESTROY") {
		t.Fatalf("invalid FAAS_RELEASE_CONNECTIONS_ON_DESTROY error = %v, want named validation error", err)
	}
}

// adr: 20261024105607 — the thread-mode reseed barrier client is off by
// default; TOML can enable it and FAAS_RESTORE_RESEED_THREAD overrides TOML
// in either direction.
func TestLoadConfig_RestoreReseedThreadSwitch(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RestoreReseedThread {
		t.Fatal("the thread-mode reseed client must default to off")
	}
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, []byte("restore_reseed_thread = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env     string
		enabled bool
	}{{"", true}, {"1", true}, {"0", false}, {"false", false}} {
		t.Run("env="+tc.env, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("FAAS_RESTORE_RESEED_THREAD", tc.env)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.RestoreReseedThread != tc.enabled {
				t.Fatalf("RestoreReseedThread = %v, want %v", cfg.RestoreReseedThread, tc.enabled)
			}
		})
	}
	t.Setenv("FAAS_RESTORE_RESEED_THREAD", "sometimes")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "FAAS_RESTORE_RESEED_THREAD") {
		t.Fatalf("invalid FAAS_RESTORE_RESEED_THREAD error = %v, want named validation error", err)
	}
}

// adr: 20261026120000 — the bridge stream headroom switch is on by default
// (amendment 2026-10-27); TOML can disable it and FAAS_BRIDGE_STREAM_HEADROOM
// overrides TOML.
func TestLoadConfig_BridgeStreamHeadroomSwitch(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.BridgeStreamHeadroom {
		t.Fatal("bridge stream headroom must default to on")
	}
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, []byte("bridge_stream_headroom = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env     string
		enabled bool
	}{{"", false}, {"1", true}, {"0", false}, {"false", false}} {
		t.Run("env="+tc.env, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("FAAS_BRIDGE_STREAM_HEADROOM", tc.env)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.BridgeStreamHeadroom != tc.enabled {
				t.Fatalf("BridgeStreamHeadroom = %v, want %v", cfg.BridgeStreamHeadroom, tc.enabled)
			}
		})
	}
	t.Setenv("FAAS_BRIDGE_STREAM_HEADROOM", "sometimes")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "FAAS_BRIDGE_STREAM_HEADROOM") {
		t.Fatalf("invalid FAAS_BRIDGE_STREAM_HEADROOM error = %v, want named validation error", err)
	}
}

// adr: 20261026113920 — volatile journal writes are off by default. The tmpfs
// copies default to /run/faas/vmmd-resources, and to none when the journal is
// moved, so a private test journal never reads another vmmd's copies.
func TestLoadConfig_ResourceJournalVolatile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.toml")
	for _, tc := range []struct {
		name       string
		env        map[string]string
		wantDir    string
		wantWrites bool
		wantErr    string
	}{
		{name: "defaults", wantDir: "/run/faas/vmmd-resources"},
		{name: "writes on", env: map[string]string{"FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_WRITES": "1"}, wantDir: "/run/faas/vmmd-resources", wantWrites: true},
		{name: "moved journal has no copies", env: map[string]string{"FAAS_VMMD_RESOURCE_JOURNAL_DIR": "/tmp/private-journal"}},
		{name: "moved journal with its own copies", env: map[string]string{"FAAS_VMMD_RESOURCE_JOURNAL_DIR": "/tmp/private-journal", "FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_DIR": "/run/private-copies"}, wantDir: "/run/private-copies"},
		{name: "empty disables copies", env: map[string]string{"FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_DIR": ""}},
		{name: "writes need copies", env: map[string]string{"FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_DIR": "", "FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_WRITES": "true"}, wantErr: "resource_journal_volatile_dir"},
		{name: "relative copies", env: map[string]string{"FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_DIR": "run/copies"}, wantErr: "FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_DIR"},
		{name: "invalid switch", env: map[string]string{"FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_WRITES": "sometimes"}, wantErr: "FAAS_VMMD_RESOURCE_JOURNAL_VOLATILE_WRITES"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			cfg, err := LoadConfig(missing)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one naming %s", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.resourceJournal(); got.VolatileDir != tc.wantDir || got.VolatileWrites != tc.wantWrites {
				t.Fatalf("journal = %+v, want volatile dir %q writes %v", got, tc.wantDir, tc.wantWrites)
			}
		})
	}
}

// adr: 20261025150000 — the invoke-hook backoff is on by default (amendment
// 2026-10-27); TOML can disable it and FAAS_INVOKE_HOOK_BACKOFF overrides TOML
// in either direction.
func TestLoadConfig_InvokeHookBackoffSwitch(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.InvokeHookBackoff {
		t.Fatal("the invoke-hook backoff must default to on")
	}
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, []byte("invoke_hook_backoff = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env     string
		enabled bool
	}{{"", false}, {"1", true}, {"0", false}, {"false", false}} {
		t.Run("env="+tc.env, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("FAAS_INVOKE_HOOK_BACKOFF", tc.env)
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.InvokeHookBackoff != tc.enabled {
				t.Fatalf("InvokeHookBackoff = %v, want %v", cfg.InvokeHookBackoff, tc.enabled)
			}
		})
	}
	t.Setenv("FAAS_INVOKE_HOOK_BACKOFF", "sometimes")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "FAAS_INVOKE_HOOK_BACKOFF") {
		t.Fatalf("invalid FAAS_INVOKE_HOOK_BACKOFF error = %v, want named validation error", err)
	}
}

// adr: 908 — per-account pmem bases are on by default ("auto"); vmmd.toml
// or the environment can name a directory or turn them off, and the
// environment overrides TOML.
func TestLoadConfig_PmemBaseDir(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil || cfg.PmemBaseDir != fcvm.PmemBaseDirAuto {
		t.Fatalf("default PmemBaseDir = %q, err %v; want %q", cfg.PmemBaseDir, err, fcvm.PmemBaseDirAuto)
	}
	path := filepath.Join(t.TempDir(), "vmmd.toml")
	if err := os.WriteFile(path, []byte("pmem_base_dir = \"/srv/fc/pmem\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err = LoadConfig(path); err != nil || cfg.PmemBaseDir != "/srv/fc/pmem" {
		t.Fatalf("TOML PmemBaseDir = %q, err %v", cfg.PmemBaseDir, err)
	}
	t.Setenv("FAAS_PMEM_BASE_DIR", "")
	if cfg, err = LoadConfig(path); err != nil || cfg.PmemBaseDir != "" {
		t.Fatalf("FAAS_PMEM_BASE_DIR= PmemBaseDir = %q, err %v; want off", cfg.PmemBaseDir, err)
	}
}
