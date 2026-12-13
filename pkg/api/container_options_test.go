package api

import (
	"strings"
	"testing"
)

func TestValidateContainerOptions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options *ContainerOptions
		wantErr string
	}{
		{"nil", nil, ""},
		{"allowed", &ContainerOptions{
			Sysctls: []Sysctl{{Name: "fs.mqueue.msg_max", Value: "64"}, {Name: "net.core.somaxconn", Value: "1024"}},
			CapAdd:  []string{"NET_ADMIN", "SYS_NICE"}, CapDrop: []string{"MKNOD"},
			ShmSizeBytes: 1 << 20, Tmpfs: []TmpfsMount{{Target: "/cache", Mode: 0o700}},
		}, ""},
		{"sysctl not allowed", &ContainerOptions{Sysctls: []Sysctl{{Name: "kernel.randomize_va_space", Value: "0"}}}, "cannot be set"},
		{"sysctl prefix alone", &ContainerOptions{Sysctls: []Sysctl{{Name: "net.", Value: "1"}}}, "cannot be set"},
		{"sysctl path escape", &ContainerOptions{Sysctls: []Sysctl{{Name: "net../../kernel/panic", Value: "1"}}}, "cannot be set"},
		{"sysctl newline", &ContainerOptions{Sysctls: []Sysctl{{Name: "net.core.somaxconn", Value: "1\n2"}}}, "one line"},
		{"sysctls unsorted", &ContainerOptions{Sysctls: []Sysctl{{Name: "net.b", Value: "1"}, {Name: "net.a", Value: "1"}}}, "sorted"},
		{"cap_add refused", &ContainerOptions{CapAdd: []string{"SYS_PTRACE"}}, "cannot be granted"},
		{"cap_drop ALL alone", &ContainerOptions{CapDrop: []string{"ALL", "MKNOD"}}, "stands alone"},
		{"tmpfs root", &ContainerOptions{Tmpfs: []TmpfsMount{{Target: "/"}}}, "clean directory path"},
		{"tmpfs over /run", &ContainerOptions{Tmpfs: []TmpfsMount{{Target: "/run"}}}, "would cover"},
		{"tmpfs over /etc", &ContainerOptions{Tmpfs: []TmpfsMount{{Target: "/etc"}}}, "would cover /etc/faas"},
		{"tmpfs under /proc", &ContainerOptions{Tmpfs: []TmpfsMount{{Target: "/proc/x"}}}, "platform manages"},
		{"too many tmpfs", &ContainerOptions{Tmpfs: func() []TmpfsMount {
			var out []TmpfsMount
			for i := range ComposeTmpfsMountsMax + 1 {
				out = append(out, TmpfsMount{Target: "/m" + string(rune('a'+i))})
			}
			return out
		}()}, "the limit is"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateContainerOptions(tc.options)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestContainerOptionsCloneAndEqual(t *testing.T) {
	if (&ContainerOptions{}).Clone() != nil {
		t.Fatal("zero options clone to non-nil")
	}
	a := &ContainerOptions{CapAdd: []string{"NET_RAW"}, Tmpfs: []TmpfsMount{{Target: "/cache"}}}
	b := a.Clone()
	b.CapAdd[0] = "IPC_LOCK"
	if a.CapAdd[0] != "NET_RAW" {
		t.Fatal("clone shares CapAdd")
	}
	if EqualContainerOptions(a, b) || !EqualContainerOptions(nil, &ContainerOptions{}) {
		t.Fatal("EqualContainerOptions is wrong")
	}
}

func TestCapabilitiesGrantableAreKnown(t *testing.T) {
	for _, name := range capabilitiesGrantable {
		if _, ok := Capabilities[name]; !ok {
			t.Errorf("grantable %q is not a capability", name)
		}
	}
	for _, refused := range []string{"SYS_ADMIN", "SYS_PTRACE", "SYS_MODULE", "SYS_RAWIO", "SYS_TIME", "DAC_READ_SEARCH", "BPF"} {
		if CapabilityGrantable(refused) {
			t.Errorf("%s is grantable", refused)
		}
	}
}
