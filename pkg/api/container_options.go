package api

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// ContainerOptions are the Compose service keys its guest applies to the
// main app process (ADR-20261213183620): sysctls, capabilities, the size of
// /dev/shm and tmpfs mounts. Nil or zero means the guest defaults.
type ContainerOptions struct {
	// Sysctls are written under /proc/sys before the app starts, sorted by
	// name, each once; SysctlAllowed names the keys that may appear.
	Sysctls []Sysctl `json:"sysctls,omitempty"`
	// CapAdd are capability names without CAP_, sorted, each grantable
	// (CapabilityGrantable). CapDrop are known names, or just "ALL".
	CapAdd  []string `json:"cap_add,omitempty"`
	CapDrop []string `json:"cap_drop,omitempty"`
	// ShmSizeBytes resizes /dev/shm; zero keeps the kernel default.
	ShmSizeBytes int64 `json:"shm_size_bytes,omitempty"`
	// Tmpfs are mounted before the app starts, sorted by target.
	Tmpfs []TmpfsMount `json:"tmpfs,omitempty"`
}

// Sysctl is one kernel parameter in its dotted form, net.core.somaxconn.
type Sysctl struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// TmpfsMount is one Compose tmpfs mount. SizeBytes zero is the kernel
// default; the guest lowers a size above half its RAM. Mode zero is 01777.
type TmpfsMount struct {
	Target    string `json:"target"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	Mode      uint32 `json:"mode,omitempty"`
	NoExec    bool   `json:"noexec,omitempty"`
}

// TmpfsDefaultMode is Docker's tmpfs mode: world-writable with the sticky bit.
const TmpfsDefaultMode = 0o1777

// EffectiveMode returns Mode, or TmpfsDefaultMode when it is zero.
func (m TmpfsMount) EffectiveMode() uint32 {
	if m.Mode == 0 {
		return TmpfsDefaultMode
	}
	return m.Mode
}

// IsZero reports whether o changes nothing.
func (o *ContainerOptions) IsZero() bool {
	return o == nil || (len(o.Sysctls) == 0 && len(o.CapAdd) == 0 && len(o.CapDrop) == 0 && o.ShmSizeBytes == 0 && len(o.Tmpfs) == 0)
}

// Clone deep-copies o; nil and zero options become nil.
func (o *ContainerOptions) Clone() *ContainerOptions {
	if o.IsZero() {
		return nil
	}
	return &ContainerOptions{
		Sysctls: slices.Clone(o.Sysctls), CapAdd: slices.Clone(o.CapAdd), CapDrop: slices.Clone(o.CapDrop),
		ShmSizeBytes: o.ShmSizeBytes, Tmpfs: slices.Clone(o.Tmpfs),
	}
}

// EqualContainerOptions reports whether a and b apply the same options; nil
// equals zero.
func EqualContainerOptions(a, b *ContainerOptions) bool {
	if a.IsZero() || b.IsZero() {
		return a.IsZero() == b.IsZero()
	}
	return slices.Equal(a.Sysctls, b.Sysctls) && slices.Equal(a.CapAdd, b.CapAdd) && slices.Equal(a.CapDrop, b.CapDrop) &&
		a.ShmSizeBytes == b.ShmSizeBytes && slices.Equal(a.Tmpfs, b.Tmpfs)
}

// sysctlAllowedExact and sysctlAllowedPrefixes are the sysctls a service may
// set: Docker's namespaced set plus the vm keys Redis and Elasticsearch need.
// Others steer the guest kernel the resume hook and guest-init rely on.
var (
	sysctlAllowedExact = []string{
		"kernel.msgmax", "kernel.msgmnb", "kernel.msgmni", "kernel.sem",
		"kernel.shm_rmid_forced", "kernel.shmall", "kernel.shmmax", "kernel.shmmni",
		"vm.max_map_count", "vm.overcommit_memory",
	}
	sysctlAllowedPrefixes = []string{"fs.mqueue.", "net."}
)

// SysctlAllowed reports whether a service may set name.
func SysctlAllowed(name string) bool {
	if slices.Contains(sysctlAllowedExact, name) {
		return true
	}
	for _, prefix := range sysctlAllowedPrefixes {
		if strings.HasPrefix(name, prefix) && len(name) > len(prefix) {
			return true
		}
	}
	return false
}

// sysctlNameValid accepts the dotted form: lower-case letters, digits, '_'
// and '-' in parts separated by single dots ('/' is the alternative
// separator Docker also accepts; the scan converts it).
func sysctlNameValid(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for part := range strings.SplitSeq(name, ".") {
		if part == "" {
			return false
		}
		for _, r := range part {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			default:
				return false
			}
		}
	}
	return true
}

// Capabilities are Linux capability numbers by name, without CAP_.
var Capabilities = map[string]int{
	"CHOWN": 0, "DAC_OVERRIDE": 1, "DAC_READ_SEARCH": 2, "FOWNER": 3, "FSETID": 4, "KILL": 5,
	"SETGID": 6, "SETUID": 7, "SETPCAP": 8, "LINUX_IMMUTABLE": 9, "NET_BIND_SERVICE": 10,
	"NET_BROADCAST": 11, "NET_ADMIN": 12, "NET_RAW": 13, "IPC_LOCK": 14, "IPC_OWNER": 15,
	"SYS_MODULE": 16, "SYS_RAWIO": 17, "SYS_CHROOT": 18, "SYS_PTRACE": 19, "SYS_PACCT": 20,
	"SYS_ADMIN": 21, "SYS_BOOT": 22, "SYS_NICE": 23, "SYS_RESOURCE": 24, "SYS_TIME": 25,
	"SYS_TTY_CONFIG": 26, "MKNOD": 27, "LEASE": 28, "AUDIT_WRITE": 29, "AUDIT_CONTROL": 30,
	"SETFCAP": 31, "MAC_OVERRIDE": 32, "MAC_ADMIN": 33, "SYSLOG": 34, "WAKE_ALARM": 35,
	"BLOCK_SUSPEND": 36, "AUDIT_READ": 37, "PERFMON": 38, "BPF": 39, "CHECKPOINT_RESTORE": 40,
}

// capabilitiesGrantable are what cap_add may grant a non-root app: Docker's
// default set plus the network, memory-lock and scheduling capabilities
// images ask for. The rest reach guest-init, its memory or kernel state.
var capabilitiesGrantable = []string{
	"AUDIT_WRITE", "BLOCK_SUSPEND", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "IPC_LOCK",
	"IPC_OWNER", "KILL", "LEASE", "MKNOD", "NET_ADMIN", "NET_BIND_SERVICE", "NET_BROADCAST",
	"NET_RAW", "SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT", "SYS_NICE",
	"SYS_RESOURCE", "WAKE_ALARM",
}

// CapabilityName returns name in canonical form (upper case, no CAP_) and
// whether it is a Linux capability. "ALL" is returned as is and reported
// unknown; callers that accept it check for it.
func CapabilityName(name string) (string, bool) {
	canonical := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(name)), "CAP_")
	_, ok := Capabilities[canonical]
	return canonical, ok
}

// CapabilityGrantable reports whether cap_add may grant the canonical name.
func CapabilityGrantable(name string) bool {
	return slices.Contains(capabilitiesGrantable, name)
}

// containerOptionsReserved are paths a tmpfs may not cover, besides those a
// config file may not be written to: mounting over one of their parents
// would hide them. /var/run and /var/lock are symlinks into /run in most
// images; guest-init also resolves symlinks before it mounts.
var containerOptionsReserved = []string{"/run/guest-init", "/var/run", "/var/lock"}

// TmpfsTargetProblem says why target cannot hold a tmpfs, or "" when it can:
// an absolute clean path that is neither a platform path nor a parent of one.
func TmpfsTargetProblem(target string) string {
	if problem := ConfigFileTargetProblem(target); problem != "" {
		return strings.Replace(problem, "a clean path to a file", "a clean directory path", 1)
	}
	for _, reserved := range append(slices.Clone(configFileReserved), containerOptionsReserved...) {
		if reserved == target || strings.HasPrefix(reserved, target+"/") || strings.HasPrefix(target, reserved+"/") {
			return fmt.Sprintf("target %q would cover %s, which the platform manages; choose another path", target, reserved)
		}
	}
	return ""
}

// TmpfsTargetReserved reports whether target clashes with a platform path,
// which Compose itself would accept.
func TmpfsTargetReserved(target string) bool {
	clean := path.Clean(target)
	if !strings.HasPrefix(clean, "/") {
		return false
	}
	if clean == "/" || ConfigFileTargetReserved(clean) {
		return true
	}
	for _, reserved := range append(slices.Clone(configFileReserved), containerOptionsReserved...) {
		if strings.HasPrefix(reserved, clean+"/") {
			return true
		}
	}
	return false
}

// ValidateContainerOptions checks o against the allowlists and
// pkg/api/limits.go. Nil is valid.
func ValidateContainerOptions(o *ContainerOptions) error {
	if o == nil {
		return nil
	}
	if len(o.Sysctls) > ComposeSysctlsMax {
		return fmt.Errorf("sysctls has %d entries; the limit is %d", len(o.Sysctls), ComposeSysctlsMax)
	}
	for i, s := range o.Sysctls {
		if !sysctlNameValid(s.Name) || !SysctlAllowed(s.Name) {
			return fmt.Errorf("sysctl %q cannot be set", s.Name)
		}
		if i > 0 && o.Sysctls[i-1].Name >= s.Name {
			return fmt.Errorf("sysctls must be sorted by name, each once")
		}
		if strings.TrimSpace(s.Value) == "" {
			return fmt.Errorf("sysctl %q has no value", s.Name)
		}
		if len(s.Value) > ComposeSysctlValueMaxLen || strings.ContainsAny(s.Value, "\x00\n\r") {
			return fmt.Errorf("sysctl %q value must be one line of at most %d bytes", s.Name, ComposeSysctlValueMaxLen)
		}
	}
	for i, name := range o.CapAdd {
		if !CapabilityGrantable(name) {
			return fmt.Errorf("cap_add %q cannot be granted", name)
		}
		if i > 0 && o.CapAdd[i-1] >= name {
			return fmt.Errorf("cap_add must be sorted, each once")
		}
	}
	for i, name := range o.CapDrop {
		if name == "ALL" {
			if len(o.CapDrop) != 1 {
				return fmt.Errorf("cap_drop ALL stands alone")
			}
			continue
		}
		if _, ok := Capabilities[name]; !ok {
			return fmt.Errorf("cap_drop %q is not a capability", name)
		}
		if i > 0 && o.CapDrop[i-1] >= name {
			return fmt.Errorf("cap_drop must be sorted, each once")
		}
	}
	if o.ShmSizeBytes < 0 {
		return fmt.Errorf("shm_size must not be negative")
	}
	if len(o.Tmpfs) > ComposeTmpfsMountsMax {
		return fmt.Errorf("tmpfs has %d mounts; the limit is %d", len(o.Tmpfs), ComposeTmpfsMountsMax)
	}
	for i, m := range o.Tmpfs {
		if problem := TmpfsTargetProblem(m.Target); problem != "" {
			return fmt.Errorf("tmpfs: %s", problem)
		}
		if i > 0 && o.Tmpfs[i-1].Target >= m.Target {
			return fmt.Errorf("tmpfs must be sorted by target, each once")
		}
		if m.SizeBytes < 0 {
			return fmt.Errorf("tmpfs %q size must not be negative", m.Target)
		}
		if m.Mode > 0o7777 {
			return fmt.Errorf("tmpfs %q mode %#o must be permission bits", m.Target, m.Mode)
		}
	}
	return nil
}
