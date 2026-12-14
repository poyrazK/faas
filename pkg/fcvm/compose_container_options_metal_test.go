//go:build metal

// adr: 20261213183620

// compose_container_options_metal_test.go — proves a Compose service's
// sysctls, cap_add, cap_drop, shm_size, tmpfs and environment: configs reach
// a real guest (ADR-20261213183620). Unit tests cover the plan guest-init
// computes; only a booted VM shows the kernel accepted it: the sysctl writes,
// the ambient and bounding capability sets of the non-root app, the tmpfs
// mount options and the config file written before the app starts.

package fcvm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestMetalComposeContainerOptions(t *testing.T) {
	kernel, base, _ := metalImages(t)
	layer := ensureContainerOptionsProbeLayer(t, t.TempDir())
	m := newMetalManager(t, kernel)
	withCgroupRootAt(t, "/sys/fs/cgroup")

	const instance = "compose-options"
	inst, err := m.ColdBoot(context.Background(), ColdBootRequest{
		Instance:   instance,
		Plan:       "hobby",
		BaseKey:    base,
		LayerKey:   layer,
		VcpuCount:  1,
		MemSizeMiB: 128,
	})
	if err != nil {
		t.Fatalf("cold boot: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })

	url := "http://" + inst.Lease.HostIP.String() + ":8080/probe.txt"
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: status=%d body=%s", url, resp.StatusCode, raw)
	}
	t.Logf("probe:\n%s", raw)
	probe := parseContainerOptionsProbe(string(raw))

	if got := probe["somaxconn"]; got != "1024" {
		t.Errorf("net.core.somaxconn = %q, want 1024", got)
	}
	if got := probe["max_map_count"]; got != "262144" {
		t.Errorf("vm.max_map_count = %q, want 262144", got)
	}
	if uid := probe["uid"]; uid == "" || uid == "0" {
		t.Errorf("app uid = %q, want a non-root user", uid)
	}
	const netBindService, mknod = 10, 27
	if amb := capMask(t, probe, "CapAmb"); amb != 1<<netBindService {
		t.Errorf("CapAmb = %#x, want only NET_BIND_SERVICE", amb)
	}
	if eff := capMask(t, probe, "CapEff"); eff != 1<<netBindService {
		t.Errorf("CapEff = %#x, want only NET_BIND_SERVICE", eff)
	}
	bnd := capMask(t, probe, "CapBnd")
	if bnd&(1<<mknod) != 0 {
		t.Errorf("CapBnd = %#x still holds MKNOD after cap_drop", bnd)
	}
	if bnd&(1<<netBindService) == 0 {
		t.Errorf("CapBnd = %#x lost NET_BIND_SERVICE", bnd)
	}
	if got := probe["bindlow"]; got != "ok" {
		t.Errorf("non-root bind to port 79 = %q, want ok (cap_add NET_BIND_SERVICE)", got)
	}
	scratch := probe["mount /scratch"]
	for _, want := range []string{"tmpfs", "nosuid", "nodev", "noexec", "size=8192k"} {
		if !strings.Contains(scratch, want) {
			t.Errorf("/scratch mount %q lacks %q", scratch, want)
		}
	}
	// /proc/mounts omits tmpfs's default mode, so the probe stats it.
	if got := probe["scratch_mode"]; got != "1777" {
		t.Errorf("/scratch mode = %q, want 1777", got)
	}
	if shm := probe["mount /dev/shm"]; !strings.Contains(shm, "size=16384k") {
		t.Errorf("/dev/shm mount %q, want size=16384k", shm)
	}
	if got := probe["config"]; got != "hello-config" {
		t.Errorf("environment config = %q, want hello-config", got)
	}
}

// ensureContainerOptionsProbeLayer builds a drive1 whose app records what it
// sees into /tmp/probe.txt and serves /tmp. It runs as the default non-root
// app user, which is the case ambient capabilities exist for.
func ensureContainerOptionsProbeLayer(t *testing.T, dir string) string {
	t.Helper()
	bb := "/bin/busybox"
	script := strings.Join([]string{
		"{",
		"echo somaxconn=$(" + bb + " cat /proc/sys/net/core/somaxconn)",
		"echo max_map_count=$(" + bb + " cat /proc/sys/vm/max_map_count)",
		"echo uid=$(" + bb + " id -u)",
		bb + " grep -E '^Cap(Amb|Eff|Bnd):' /proc/self/status | " + bb + " sed 's/:[[:space:]]*/=/'",
		bb + " awk '$2==\"/scratch\"||$2==\"/dev/shm\"{print \"mount \" $2 \"=\" $3 \",\" $4}' /proc/mounts",
		"echo config=$(" + bb + " cat /etc/app/conf.txt)",
		"echo scratch_mode=$(" + bb + " stat -c %a /scratch)",
		// Port 79 is privileged and free in the guest (guest-init listens on
		// 80). nc holds it until timeout kills it; any message on stderr
		// (permission denied, missing applet) is the failure.
		bb + " timeout 1 " + bb + " nc -l -p 79 </dev/null >/dev/null 2>/tmp/bindlow.err",
		"if [ -s /tmp/bindlow.err ]; then echo bindlow=$(" + bb + " cat /tmp/bindlow.err); else echo bindlow=ok; fi",
		"} > /tmp/probe.txt 2>&1",
		"exec " + bb + " httpd -f -p 8080 -h /tmp",
	}, "\n")
	manifest := api.AppManifest{
		Entrypoint: []string{"/bin/sh", "-c", script},
		Port:       8080,
		Env:        map[string]string{"APP_CONF": "hello-config"},
		ConfigFiles: []api.ConfigFile{
			{Target: "/etc/app/conf.txt", Environment: "APP_CONF"},
		},
		ContainerOptions: &api.ContainerOptions{
			Sysctls: []api.Sysctl{
				{Name: "net.core.somaxconn", Value: "1024"},
				{Name: "vm.max_map_count", Value: "262144"},
			},
			CapAdd:       []string{"NET_BIND_SERVICE"},
			CapDrop:      []string{"MKNOD"},
			ShmSizeBytes: 16 << 20,
			Tmpfs:        []api.TmpfsMount{{Target: "/scratch", SizeBytes: 8 << 20, NoExec: true}},
		},
	}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("probe manifest invalid: %v", err)
	}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	skeleton := filepath.Join(dir, "skeleton")
	manifestDir := filepath.Join(skeleton, "upper", "etc", "faas")
	if err := os.MkdirAll(manifestDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manifestDir, "app.json"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "container-options-probe.ext4")
	if err := os.WriteFile(dst, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(dst, 16<<20); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("mkfs.ext4", "-q", "-O", "^has_journal", "-d", skeleton, "-L", "faas-options-probe", "-F", dst)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build probe layer: %v (%s)", err, out)
	}
	return dst
}

func parseContainerOptionsProbe(raw string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = v
		}
	}
	return out
}

func capMask(t *testing.T, probe map[string]string, key string) uint64 {
	t.Helper()
	v, err := strconv.ParseUint(probe[key], 16, 64)
	if err != nil {
		t.Fatalf("%s = %q: %v", key, probe[key], err)
	}
	return v
}
