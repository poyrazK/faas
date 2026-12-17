package daemonunitspec

// spec: §11

import (
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/daemonunit"
)

// standardSandboxLines is the restriction set a daemon with no capability,
// no device and no namespace of its own runs under. Each entry is a whole
// line of the rendered unit, so an empty capability set (`Directive=`) is
// told apart from a directive that was left out.
var standardSandboxLines = []string{
	"CapabilityBoundingSet=",
	"AmbientCapabilities=",
	"NoNewPrivileges=yes",
	"ProtectSystem=strict",
	"ProtectHome=yes",
	"PrivateTmp=yes",
	"PrivateDevices=yes",
	"ProtectKernelTunables=yes",
	"ProtectKernelModules=yes",
	"ProtectKernelLogs=yes",
	"ProtectControlGroups=yes",
	"SystemCallArchitectures=native",
	"LockPersonality=yes",
	"RestrictNamespaces=yes",
	"RestrictRealtime=yes",
	"RestrictSUIDSGID=yes",
	"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6",
	"ProtectHostname=yes",
	"ProtectClock=yes",
	"ProtectProc=invisible",
}

// TestStandardSandboxSet pins the set on the daemons that carry it in full.
// A daemon that needs an exception (a capability, a device, netlink) does not
// belong in this table; it states its own set in its spec.
func TestStandardSandboxSet(t *testing.T) {
	tests := []struct {
		name string
		unit func() daemonunit.Unit
	}{
		{name: "builderd", unit: UnitBuilderd},
		{name: "outboundd", unit: UnitOutboundd},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			present := make(map[string]bool)
			for _, line := range strings.Split(string(tc.unit().Render()), "\n") {
				present[line] = true
			}
			for _, want := range standardSandboxLines {
				if !present[want] {
					t.Errorf("faas-%s.service: missing %q", tc.name, want)
				}
			}
		})
	}
}

// scheddSandboxLines is schedd's set: the standard one plus CAP_NET_ADMIN and
// netlink for conntrack, and no private /tmp because of /run/faas.
var scheddSandboxLines = []string{
	"CapabilityBoundingSet=CAP_NET_ADMIN",
	"AmbientCapabilities=CAP_NET_ADMIN",
	"NoNewPrivileges=yes",
	"ProtectSystem=strict",
	"ProtectHome=yes",
	"PrivateTmp=no",
	"PrivateDevices=yes",
	"ProtectKernelTunables=yes",
	"ProtectKernelModules=yes",
	"ProtectKernelLogs=yes",
	"ProtectControlGroups=yes",
	"SystemCallArchitectures=native",
	"LockPersonality=yes",
	"RestrictNamespaces=yes",
	"RestrictRealtime=yes",
	"RestrictSUIDSGID=yes",
	"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK",
	"ProtectHostname=yes",
	"ProtectClock=yes",
	"ProtectProc=invisible",
}

// TestTailoredSandboxSets pins the daemons that carry the standard set with
// stated exceptions. `absent` lists directive names that must not be rendered
// at all: each one would break the daemon, as its spec explains.
func TestTailoredSandboxSets(t *testing.T) {
	tests := []struct {
		name   string
		unit   func() daemonunit.Unit
		want   []string
		absent []string
	}{
		{
			// CAP_NET_ADMIN and netlink for conntrack; /run/faas rules out
			// a private /tmp.
			name: "schedd",
			unit: UnitSchedd,
			want: scheddSandboxLines,
		},
		{
			// Restores setuid bits on staged base files and reads a
			// vmmd-made mount under /dev/shm.
			name: "imaged",
			unit: UnitImaged,
			want: []string{
				"AmbientCapabilities=CAP_CHOWN CAP_DAC_OVERRIDE CAP_FOWNER",
				"NoNewPrivileges=yes",
				"ProtectSystem=strict",
				"ProtectHome=yes",
				"PrivateTmp=yes",
				"ProtectKernelTunables=yes",
				"ProtectKernelModules=yes",
				"ProtectKernelLogs=yes",
				"ProtectControlGroups=yes",
				"SystemCallArchitectures=native",
				"LockPersonality=yes",
				"RestrictNamespaces=yes",
				"RestrictRealtime=yes",
				"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK",
				"ProtectHostname=yes",
				"ProtectClock=yes",
				"ProtectProc=invisible",
			},
			absent: []string{"RestrictSUIDSGID", "PrivateDevices"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lines := strings.Split(string(tc.unit().Render()), "\n")
			present := make(map[string]bool)
			for _, line := range lines {
				present[line] = true
			}
			for _, want := range tc.want {
				if !present[want] {
					t.Errorf("faas-%s.service: missing %q", tc.name, want)
				}
			}
			for _, name := range tc.absent {
				for _, line := range lines {
					if strings.HasPrefix(line, name+"=") {
						t.Errorf("faas-%s.service: %q must not be set", tc.name, line)
					}
				}
			}
		})
	}
}

// TestComputeScheddUnitCarriesScheddSandbox covers the one schedd unit the
// generator does not write: the compute-only role ships a hand-kept copy
// (no local PostgreSQL ordering), and it is the copy tenant nodes run.
func TestComputeScheddUnitCarriesScheddSandbox(t *testing.T) {
	const path = "../../deploy/ansible/roles/compute_only_service/files/faas-schedd.service"
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read compute-only schedd unit: %v", err)
	}
	present := make(map[string]bool)
	for _, line := range strings.Split(string(raw), "\n") {
		present[line] = true
	}
	for _, want := range scheddSandboxLines {
		if !present[want] {
			t.Errorf("%s: missing %q", path, want)
		}
	}
}
