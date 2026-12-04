package fcvm

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func validColdSpec() ColdBootSpec {
	return ColdBootSpec{
		KernelKey:  "/srv/fc/base/vmlinux-6.1",
		BaseKey:    "/srv/fc/base/runner-node22.ext4",
		LayerKey:   "/srv/fc/apps/app/layer-1.ext4",
		VcpuCount:  2,
		MemSizeMiB: 256,
		Tap:        "tap0",
	}
}

func TestColdBootConfigTwoDrives(t *testing.T) {
	cfg := BuildColdBootConfig(validColdSpec(), 0)
	if len(cfg.Drives) != 2 {
		t.Fatalf("want 2 drives (two-drive scheme §4.6), got %d", len(cfg.Drives))
	}
	base, layer := cfg.Drives[0], cfg.Drives[1]
	if base.DriveID != DriveBase || !base.IsRootDevice || !base.IsReadOnly {
		t.Errorf("drive0 must be the read-only root base, got %+v", base)
	}
	if layer.DriveID != DriveLayer || layer.IsRootDevice || layer.IsReadOnly {
		t.Errorf("drive1 must be the writable non-root layer, got %+v", layer)
	}
}

// adr: 171 — an execution VM has no tenant-facing interface. Vsock remains
// attached by BuildColdBootConfig for the post-restore execution protocol.
func TestColdBootConfigNetworklessOmitsInterfaces(t *testing.T) {
	spec := validColdSpec()
	spec.Tap = ""
	spec.Networkless = true
	cfg := BuildColdBootConfig(spec, 0)
	if len(cfg.NetworkInterfaces) != 0 {
		t.Fatalf("networkless config interfaces = %#v, want none", cfg.NetworkInterfaces)
	}
	if cfg.VsockDevice == nil {
		t.Fatal("networkless execution config must retain vsock")
	}
	if cfg.EphemeralWritable {
		t.Fatal("networkless execution config must retain a private writable layer")
	}
	if strings.Contains(cfg.BootSource.BootArgs, " ip=") || strings.Contains(cfg.BootSource.BootArgs, "eth0") {
		t.Fatalf("networkless boot args contain tenant networking: %q", cfg.BootSource.BootArgs)
	}
	if err := spec.Validate(); err != nil {
		t.Fatalf("networkless cold-boot spec rejected: %v", err)
	}
}

// An app task boots the deployment's signed, node-cached app layer. Its drive1
// must be a private copy: a hard link lets the task write into the cached layer,
// and the next prime on that node refuses the layer as tampered (SB-13).
func TestColdBootConfigAppTaskKeepsPrivateLayer(t *testing.T) {
	spec := validColdSpec()
	spec.SkipReady = true
	spec.AppTask = true
	if err := spec.Validate(); err != nil {
		t.Fatalf("app task cold-boot spec rejected: %v", err)
	}
	if cfg := BuildColdBootConfig(spec, 0); cfg.EphemeralWritable {
		t.Fatal("app task config hard-links the cached app layer; it must stage a private copy")
	}
	builder := validColdSpec()
	builder.SkipReady = true
	if cfg := BuildColdBootConfig(builder, 0); !cfg.EphemeralWritable {
		t.Fatal("builder config must keep the scratch-image hard-link optimization")
	}
}

// A networked sandbox session boots the node's cached sandbox layer and writes
// its overlay upper into drive1. A hard link let the first session write into
// the cached layer and hand it to the jail uid, so the next session on the
// node could not boot: it must stage a private copy, as an app task does.
func TestColdBootConfigSandboxKeepsPrivateLayer(t *testing.T) {
	spec := validColdSpec()
	spec.SkipReady = true
	spec.Sandbox = true
	if err := spec.Validate(); err != nil {
		t.Fatalf("sandbox cold-boot spec rejected: %v", err)
	}
	if cfg := BuildColdBootConfig(spec, 0); cfg.EphemeralWritable {
		t.Fatal("sandbox config hard-links the cached sandbox layer; it must stage a private copy")
	}
}

// adr: 171 — a networkless execution guest must not reference a netns that
// was never created, while ordinary app wakes keep the --netns argument.
func TestJailerCommandNetworklessOmitsNetns(t *testing.T) {
	argv := JailerCommand(JailerSpec{Instance: "exec-1", UID: 20001, GID: 20001, Netns: "fc-exec-1", Networkless: true})
	for _, arg := range argv {
		if arg == "--netns" || arg == "/run/netns/fc-exec-1" {
			t.Fatalf("networkless jailer command contains netns argument: %v", argv)
		}
	}
	ordinary := JailerCommand(JailerSpec{Instance: "app-1", UID: 20001, GID: 20001, Netns: "fc-app-1"})
	joined := strings.Join(ordinary, " ")
	if !strings.Contains(joined, "--netns /run/netns/fc-app-1") {
		t.Fatalf("ordinary jailer command lost netns argument: %v", ordinary)
	}
}

// TestColdBootConfig_SidecarTopology (issue #463 / ADR-069 / PR-B
// AC #6) pins the drive topology for the sidecar Workloads
// branch of BuildColdBootConfig. The contract:
//
//	drive0 = shared read-only base rootfs (DriveBase, IsRootDevice=true)
//	drive1 = main workload layer (DriveLayerMain, RW, non-root)
//	drive2..N = sidecar layers (DriveSidecarPrefix+idx, RO, non-root)
//
// where N = len(Workloads). The main drive MUST stay RW (the
// customer's container writes to /tmp, installs pip packages,
// etc.); sidecars MUST be RO (no second writable layer a
// sidecar could use to escape quota accounting).
//
// A regression that flips the IsReadOnly assignment at
// config.go:218 (e.g. flipping the i!=0 condition, or
// dropping the Workloads branch) is silent in production —
// the VM still boots, the snapshot path still works, and the
// disk-quota accounting drifts in a way the customer notices
// only at the next bill. The unit test pins the wire shape so
// the regression shows up at `go test`.
func TestColdBootConfig_SidecarTopology(t *testing.T) {
	spec := ColdBootSpec{
		KernelKey:  "/srv/fc/base/vmlinux-6.1",
		BaseKey:    "/srv/fc/base/runner-node22.ext4",
		VcpuCount:  2,
		MemSizeMiB: 256,
		Tap:        "tap0",
		Workloads: []WorkloadSpec{
			{Name: "main", Type: "main", StorageKey: "/tmp/main.ext4", RamMB: 256, Port: 8080},
			{Name: "migrator", Type: "init", StorageKey: "/tmp/sc0.ext4", RamMB: 64},
			{Name: "metrics", Type: "sidecar", StorageKey: "/tmp/sc1.ext4", RamMB: 32, Port: 9090},
			{Name: "logger", Type: "sidecar", StorageKey: "/tmp/sc2.ext4", RamMB: 32, Port: 9091},
			{Name: "proxy", Type: "sidecar", StorageKey: "/tmp/sc3.ext4", RamMB: 48, Port: 9092},
			{Name: "tracer", Type: "sidecar", StorageKey: "/tmp/sc4.ext4", RamMB: 16, Port: 9093},
		},
	}
	cfg := BuildColdBootConfig(spec, 0)
	if len(cfg.Drives) != 7 {
		t.Fatalf("drive count = %d, want 7 (base + main + 5 helpers)", len(cfg.Drives))
	}
	// drive0: shared read-only base rootfs.
	if d := cfg.Drives[0]; d.DriveID != DriveBase || !d.IsRootDevice || !d.IsReadOnly || d.PathOnHost != spec.BaseKey {
		t.Errorf("drive0 must be the RO root base, got %+v", d)
	}
	// drive1: main workload RW layer.
	if d := cfg.Drives[1]; d.DriveID != DriveLayerMain || d.IsRootDevice || d.IsReadOnly || d.PathOnHost != "/tmp/main.ext4" {
		t.Errorf("drive1 must be the main workload RW non-root layer, got %+v", d)
	}
	// drive2..N: sidecar RO layers, in spec order with
	// DriveSidecarPrefix+idx.
	for i, want := range []struct {
		id   string
		path string
	}{
		{"layer-sidecar-0", "/tmp/sc0.ext4"},
		{"layer-sidecar-1", "/tmp/sc1.ext4"},
		{"layer-sidecar-2", "/tmp/sc2.ext4"},
		{"layer-sidecar-3", "/tmp/sc3.ext4"},
		{"layer-sidecar-4", "/tmp/sc4.ext4"},
	} {
		d := cfg.Drives[2+i]
		if d.IsRootDevice || d.IsReadOnly == false {
			t.Errorf("sidecar drive %d must be RO non-root, got %+v", 2+i, d)
		}
		if d.DriveID != want.id {
			t.Errorf("sidecar drive %d DriveID = %q, want %q", 2+i, d.DriveID, want.id)
		}
		if d.PathOnHost != want.path {
			t.Errorf("sidecar drive %d PathOnHost = %q, want %q", 2+i, d.PathOnHost, want.path)
		}
	}
}

// TestColdBootConfig_OneSidecarTopology pins the drive-count
// invariant for the 1-sidecar case (PR-B AC #6 secondary
// sub-test). The drive count MUST be 3 (base + main + 1
// sidecar); a regression that drops the sidecar loop's drive
// append would land here as 2 drives, not 3.
func TestColdBootConfig_OneSidecarTopology(t *testing.T) {
	spec := ColdBootSpec{
		KernelKey:  "/srv/fc/base/vmlinux-6.1",
		BaseKey:    "/srv/fc/base/runner-node22.ext4",
		VcpuCount:  2,
		MemSizeMiB: 256,
		Tap:        "tap0",
		Workloads: []WorkloadSpec{
			{Name: "main", Type: "main", StorageKey: "/tmp/main.ext4", RamMB: 256, Port: 8080},
			{Name: "migrator", Type: "init", StorageKey: "/tmp/sc0.ext4", RamMB: 64},
		},
	}
	cfg := BuildColdBootConfig(spec, 0)
	if len(cfg.Drives) != 3 {
		t.Fatalf("drive count = %d, want 3 (base + main + 1 sidecar)", len(cfg.Drives))
	}
	if d := cfg.Drives[2]; d.IsReadOnly == false || d.IsRootDevice {
		t.Errorf("sidecar drive must be RO non-root, got %+v", d)
	}
}

func TestColdBootConfigVirtioRngAlwaysOn(t *testing.T) {
	cfg := BuildColdBootConfig(validColdSpec(), 0)
	if cfg.Entropy == nil {
		t.Error("entropy (virtio-rng) must always be attached (spec §11)")
	}
}

func TestColdBootConfigMarshalsToFirecrackerSchema(t *testing.T) {
	cfg := BuildColdBootConfig(validColdSpec(), 0)
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	// Field names must match the Firecracker API exactly.
	for _, key := range []string{
		`"boot-source"`, `"kernel_image_path"`, `"boot_args"`,
		`"drives"`, `"drive_id"`, `"path_on_host"`, `"is_root_device"`, `"is_read_only"`,
		`"machine-config"`, `"vcpu_count"`, `"mem_size_mib"`, `"smt"`,
		`"network-interfaces"`, `"iface_id"`, `"host_dev_name"`, `"entropy"`,
	} {
		if !strings.Contains(js, key) {
			t.Errorf("marshalled config missing Firecracker key %s\n%s", key, js)
		}
	}
}

// adr: 983 — the Firecracker 1.17 guest config builds in crypto self-tests,
// SELinux and audit, which Gregale never uses; they cost ~250 ms of CPU per
// cold boot on the n2 test node.
func TestBootArgsSkipUnusedGuestKernelWork(t *testing.T) {
	for name, spec := range map[string]ColdBootSpec{
		"cold boot": validColdSpec(),
		"execution": func() ColdBootSpec { s := validColdSpec(); s.Networkless = true; return s }(),
	} {
		args := strings.Fields(BuildColdBootConfig(spec, 0).BootSource.BootArgs)
		for _, want := range []string{"cryptomgr.notests", "selinux=0", "audit=0"} {
			if !slices.Contains(args, want) {
				t.Errorf("%s boot args missing %s: %q", name, want, args)
			}
		}
	}
}

// adr: 907 — every guest reports free blocks from 128 KiB (amendment
// 2026-11-12), so a VM that has served traffic gives fragmented free memory
// back to the host instead of keeping it resident and in its next capture.
func TestBootArgsLowerPageReportingOrder(t *testing.T) {
	for name, spec := range map[string]ColdBootSpec{
		"cold boot": validColdSpec(),
		"execution": func() ColdBootSpec { s := validColdSpec(); s.Networkless = true; return s }(),
	} {
		args := strings.Fields(BuildColdBootConfig(spec, 0).BootSource.BootArgs)
		if !slices.Contains(args, "page_reporting.page_reporting_order=5") {
			t.Errorf("%s boot args missing page_reporting.page_reporting_order=5: %q", name, args)
		}
	}
}

// adr: 1239 — a source-built app runs as the platform app user, and like a
// Docker container it may bind ports below 1024 (prod 2026-11-15: :80 got
// EACCES).
func TestColdBootBootArgsAllowUnprivilegedLowPorts(t *testing.T) {
	args := strings.Fields(BuildColdBootConfig(validColdSpec(), 0).BootSource.BootArgs)
	if !slices.Contains(args, "sysctl.net.ipv4.ip_unprivileged_port_start=0") {
		t.Fatalf("cold boot args missing the unprivileged port start: %q", args)
	}
}

// The tap guard drops all IPv6; a guest with IPv6 on eth0 sent MLD and DAD
// frames of its own that the guard counted as spoofing (2026-12-03).
func TestColdBootBootArgsDisableIPv6OnEth0(t *testing.T) {
	args := strings.Fields(BuildColdBootConfig(validColdSpec(), 0).BootSource.BootArgs)
	if !slices.Contains(args, "sysctl.net.ipv6.conf.eth0.disable_ipv6=1") {
		t.Fatalf("cold boot args leave IPv6 on eth0: %q", args)
	}
	if slices.ContainsFunc(args, func(a string) bool {
		return strings.HasPrefix(a, "ipv6.disable") || strings.Contains(a, "conf.all.disable_ipv6")
	}) {
		t.Fatalf("cold boot args disable IPv6 beyond eth0 (loopback must keep ::1): %q", args)
	}
}

func TestColdBootBootArgsDisableConsole(t *testing.T) {
	cfg := BuildColdBootConfig(validColdSpec(), 0)
	if !strings.Contains(cfg.BootSource.BootArgs, "console=ttyS0,115200n8") {
		t.Errorf("boot args should expose the serial console: %q", cfg.BootSource.BootArgs)
	}
}

// adr: 005 — cold boot is the always-available wake path, so its kernel line
// must stay quiet (every routine boot message is a serial-port VM exit, ~0.6 s
// on the nested-virtualization compute nodes) and must not probe the PS/2
// keyboard Firecracker does not emulate (~775 ms of probe timeouts). The
// console stays attached for guest-init's reports and reboot=k keeps the reset
// path Firecracker observes.
func TestBootArgsKeepConsoleButSuppressRoutineKernelLog(t *testing.T) {
	for name, spec := range map[string]ColdBootSpec{
		"cold boot": validColdSpec(),
		"execution": func() ColdBootSpec { s := validColdSpec(); s.Networkless = true; return s }(),
	} {
		args := strings.Fields(BuildColdBootConfig(spec, 0).BootSource.BootArgs)
		for _, want := range []string{"quiet", "i8042.nokbd", "i8042.noaux"} {
			if !slices.Contains(args, want) {
				t.Errorf("%s boot args missing %s: %q", name, want, args)
			}
		}
		if !slices.Contains(args, "reboot=k") {
			t.Errorf("%s boot args must keep reboot=k (Firecracker observes the i8042 reset): %q", name, args)
		}
		if !slices.Contains(args, "console=ttyS0,115200n8") {
			t.Errorf("%s boot args must keep the serial console: %q", name, args)
		}
	}
}

func TestColdBootBootArgsConfigureIdenticalInnerWorld(t *testing.T) {
	// Every VM gets the same guest IP via kernel autoconfig (ADR-009).
	cfg := BuildColdBootConfig(validColdSpec(), 0)
	if !strings.Contains(cfg.BootSource.BootArgs, "ip=10.0.0.2::10.0.0.1:255.255.255.252::eth0:off") {
		t.Errorf("boot args should carry the identical-inner-world ip= autoconfig: %q", cfg.BootSource.BootArgs)
	}
	if !strings.Contains(cfg.BootSource.BootArgs, "init=/sbin/init") {
		t.Errorf("boot args should exec guest-init as PID1: %q", cfg.BootSource.BootArgs)
	}
}

func TestColdSpecValidate(t *testing.T) {
	if err := validColdSpec().Validate(); err != nil {
		t.Fatalf("valid spec rejected: %v", err)
	}
	tests := map[string]func(*ColdBootSpec){
		"no kernel": func(s *ColdBootSpec) { s.KernelKey = "" },
		"no base":   func(s *ColdBootSpec) { s.BaseKey = "" },
		"no layer":  func(s *ColdBootSpec) { s.LayerKey = "" },
		"zero vcpu": func(s *ColdBootSpec) { s.VcpuCount = 0 },
		"zero mem":  func(s *ColdBootSpec) { s.MemSizeMiB = 0 },
		"no tap":    func(s *ColdBootSpec) { s.Tap = "" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			s := validColdSpec()
			mutate(&s)
			if err := s.Validate(); err == nil {
				t.Errorf("expected validation error for %q", name)
			}
		})
	}
}

func TestJailerCommandMatchesSpec(t *testing.T) {
	argv := JailerCommand(JailerSpec{
		Instance: "abc", UID: 20007, GID: 20007, Netns: "fc-abc",
		ExecFile: "/usr/local/bin/firecracker",
		Plan:     api.PlanHobby, // issue #301 / ADR-044
	})
	line := strings.Join(argv, " ")
	wants := []string{
		"jailer --id abc", // --id is the instance name verbatim (jailer v1.7 rejects '.' / '/' in --id, so no .scope suffix)
		"--uid 20007 --gid 20007",
		"--exec-file /usr/local/bin/firecracker", // required by jailer; names the chroot dir
		"--chroot-base-dir " + JailChrootBase,
		"--netns /run/netns/fc-abc",
		"--cgroup-version 2",
		"--parent-cgroup " + ParentCgroupFor(api.PlanHobby), // 3-level path (issue #301)
		"--cgroup cpu.weight=100",                           // no weight of its own: the cgroup default
		"-- --api-sock api.sock",                            // firecracker's own argv only — no binary name
	}
	for _, w := range wants {
		if !strings.Contains(line, w) {
			t.Errorf("jailer command missing %q\ngot: %s", w, line)
		}
	}
	// --exec-file is a jailer option (before the `--` separator); nothing but
	// firecracker flags may follow `--` (jailer execs the exec-file itself, so a
	// stray "firecracker" positional there would become a firecracker argument).
	sep, ef := indexOf(argv, "--"), indexOf(argv, "--exec-file")
	if ef < 0 || sep < 0 || ef > sep {
		t.Errorf("--exec-file (%d) must precede the `--` separator (%d)", ef, sep)
	}
	if bare := indexOf(argv, "firecracker"); bare > sep {
		t.Errorf("bare 'firecracker' token at %d follows the `--` separator (%d)", bare, sep)
	}
}

func TestJailerCommandIncludesMemoryFenceAtCreation(t *testing.T) {
	argv := JailerCommand(JailerSpec{
		Instance:       "build-1",
		UID:            20000,
		GID:            20000,
		Netns:          "fc-build-1",
		Plan:           api.PlanScale,
		IsBuilder:      true,
		MemoryMaxBytes: 2048 << 20,
	})
	line := strings.Join(argv, " ")
	if !strings.Contains(line, "--cgroup memory.max=2147483648") {
		t.Fatalf("jailer command missing creation-time memory fence: %s", line)
	}
}

func indexOf(ss []string, target string) int {
	for i, s := range ss {
		if s == target {
			return i
		}
	}
	return -1
}

// TestNetworklessConfigListsNoNetworkInterfaces pins the Firecracker config
// shape of networkless VMs: an empty interface list, never null, because
// Firecracker 1.7 rejects "network-interfaces": null and the VM never boots
// (found booting the first database VM, ADR-1027).
func TestNetworklessConfigListsNoNetworkInterfaces(t *testing.T) {
	cfg := BuildColdBootConfig(ColdBootSpec{KernelKey: "k", BaseKey: "b", LayerKey: "l", VcpuCount: 1, MemSizeMiB: 128, Networkless: true}, 0)
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"network-interfaces":[]`) {
		t.Fatalf("networkless config must list no interfaces, never null: %s", raw)
	}
	app := BuildColdBootConfig(ColdBootSpec{KernelKey: "k", BaseKey: "b", LayerKey: "l", VcpuCount: 1, MemSizeMiB: 128, Tap: "tap0"}, 0)
	raw, err = json.Marshal(app)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"network-interfaces":[{"iface_id":"eth0","host_dev_name":"tap0"}]`) {
		t.Fatalf("app config lost its interface: %s", raw)
	}
}

// TestJailerCommandDatabaseOverrides pins the database VM jailer shape
// (ADR-1027): its own chroot base and cgroup parent, and no netns.
func TestJailerCommandDatabaseOverrides(t *testing.T) {
	argv := strings.Join(JailerCommand(JailerSpec{
		Instance: "db-1", UID: 20001, GID: 20001, Networkless: true,
		ChrootBase: "/srv/fc/dbjail", ParentCgroup: "faas.slice/faas-db.slice",
	}), " ")
	for _, want := range []string{"--chroot-base-dir /srv/fc/dbjail", "--parent-cgroup faas.slice/faas-db.slice"} {
		if !strings.Contains(argv, want) {
			t.Errorf("jailer argv missing %q: %s", want, argv)
		}
	}
	if strings.Contains(argv, "--netns") || strings.Contains(argv, JailChrootBase+" ") {
		t.Fatalf("database jailer argv kept app defaults: %s", argv)
	}
	def := strings.Join(JailerCommand(JailerSpec{Instance: "app-1", UID: 20002, GID: 20002, Netns: "fc-app-1"}), " ")
	if !strings.Contains(def, "--chroot-base-dir "+JailChrootBase) {
		t.Fatalf("app jailer argv lost the default chroot base: %s", def)
	}
}
