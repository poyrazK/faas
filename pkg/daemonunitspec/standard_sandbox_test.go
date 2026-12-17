package daemonunitspec

// spec: §11

import (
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
