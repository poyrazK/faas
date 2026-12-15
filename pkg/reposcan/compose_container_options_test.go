package reposcan

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestComposeContainerOptions(t *testing.T) {
	for _, tc := range []struct {
		name, keys string
		want       *api.ContainerOptions
		warning    string
		noWarning  string
	}{
		{"sysctls mapping", "sysctls: {net.core.somaxconn: 1024, vm.overcommit_memory: 1}",
			&api.ContainerOptions{Sysctls: []api.Sysctl{{Name: "net.core.somaxconn", Value: "1024"}, {Name: "vm.overcommit_memory", Value: "1"}}}, "", "sysctls"},
		{"sysctls list with slashes", "sysctls: [\"net/ipv4/tcp_syncookies=0\"]",
			&api.ContainerOptions{Sysctls: []api.Sysctl{{Name: "net.ipv4.tcp_syncookies", Value: "0"}}}, "", "sysctl"},
		{"sysctl outside the allowlist", "sysctls: {kernel.panic: 1, vm.max_map_count: 262144}",
			&api.ContainerOptions{Sysctls: []api.Sysctl{{Name: "vm.max_map_count", Value: "262144"}}}, "sysctl kernel.panic ignored", ""},
		{"capabilities", "cap_add: [CAP_NET_ADMIN, ipc_lock, SYS_ADMIN]\n    cap_drop: [MKNOD]",
			&api.ContainerOptions{CapAdd: []string{"IPC_LOCK", "NET_ADMIN"}, CapDrop: []string{"MKNOD"}}, "cap_add SYS_ADMIN ignored", ""},
		{"cap_drop ALL", "cap_drop: [ALL]\n    cap_add: [NET_BIND_SERVICE]",
			&api.ContainerOptions{CapAdd: []string{"NET_BIND_SERVICE"}, CapDrop: []string{"ALL"}}, "", "cap_"},
		{"unknown capability", "cap_add: [FLY]", nil, "cap_add FLY ignored: not a Linux capability", ""},
		{"shm_size", "shm_size: 256m", &api.ContainerOptions{ShmSizeBytes: 256 << 20}, "", "shm_size"},
		{"tmpfs short form", "tmpfs: [\"/cache:size=64m,mode=0700,noexec\", /run/app]",
			&api.ContainerOptions{Tmpfs: []api.TmpfsMount{{Target: "/cache", SizeBytes: 64 << 20, Mode: 0o700, NoExec: true}, {Target: "/run/app"}}}, "", "tmpfs"},
		{"tmpfs volume with a YAML octal mode", "volumes: [{type: tmpfs, target: /cache, tmpfs: {mode: 0755}}]",
			&api.ContainerOptions{Tmpfs: []api.TmpfsMount{{Target: "/cache", Mode: 0o755}}}, "", "tmpfs"},
		{"tmpfs short form 0o mode", "tmpfs: [\"/cache:mode=0o1777\"]",
			&api.ContainerOptions{Tmpfs: []api.TmpfsMount{{Target: "/cache", Mode: 0o1777}}}, "", "tmpfs"},
		{"tmpfs over /var/run", "tmpfs: [/var/run]", nil, "tmpfs /var/run ignored", ""},
		{"empty sysctl value", "sysctls: {net.core.somaxconn: }", nil, "sysctl net.core.somaxconn ignored: sysctl \"net.core.somaxconn\" has no value", ""},
		{"an unset variable in a bind volume only warns", "volumes: [\"${DATA_DIR:?set it}:/data\"]", nil, "volumes ignored:", ""},
		{"tmpfs volume", "volumes: [{type: tmpfs, target: /scratch, tmpfs: {size: 1048576}}]",
			&api.ContainerOptions{Tmpfs: []api.TmpfsMount{{Target: "/scratch", SizeBytes: 1 << 20}}}, "", "volumes"},
		{"bind volume still warns", "volumes: [\"./data:/data\", {type: tmpfs, target: /scratch}]",
			&api.ContainerOptions{Tmpfs: []api.TmpfsMount{{Target: "/scratch"}}}, "volumes ignored", ""},
		{"tmpfs over a platform path", "tmpfs: [/run, /tmp]", nil, "tmpfs /run ignored", ""},
		{"tmpfs option not supported", "tmpfs: [\"/cache:uid=1000\"]", nil, `option "uid" is not supported`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  web:\n    image: docker.io/library/nginx:1.27\n    ports: [80]\n    " + tc.keys + "\n"
			result, err := scanCompose(t, body)
			if err != nil {
				t.Fatal(err)
			}
			workload := composeBuildWorkload(t, result, "web")
			if !reflect.DeepEqual(workload.ContainerOptions, tc.want) {
				t.Fatalf("ContainerOptions = %+v, want %+v", workload.ContainerOptions, tc.want)
			}
			if tc.warning != "" && !containsWarning(result.Warnings, tc.warning) {
				t.Fatalf("warnings %q lack %q", result.Warnings, tc.warning)
			}
			for _, warning := range result.Warnings {
				if tc.noWarning != "" && strings.Contains(warning, tc.noWarning) {
					t.Errorf("unexpected warning %q", warning)
				}
			}
			if plan := PlanWorkload(workload); !reflect.DeepEqual(plan.ContainerOptions, tc.want) {
				t.Fatalf("plan ContainerOptions = %+v, want %+v", plan.ContainerOptions, tc.want)
			}
		})
	}
}
