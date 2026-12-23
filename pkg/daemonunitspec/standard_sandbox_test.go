package daemonunitspec

// spec: §11

import (
	"os"
	"slices"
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
	assertSandboxLinesEqual(t, path, string(raw), UnitSchedd())
}

// boundingSetExceptions names the non-root daemons whose bounding set is
// allowed to be wider than their ambient set, and why.
var boundingSetExceptions = map[string]string{
	"gatewayd-public":      "CAP_NET_BIND_SERVICE stays grantable; the unit itself raises nothing",
	"gatewayd-public-edge": "the edge role's drop-in raises CAP_NET_BIND_SERVICE for :80",
	"imaged":               "the e2e harness starts imaged as root inside this bounding set",
}

// TestNonRootUnitsBoundCapabilitiesAndHideKernelLog holds every daemon that
// does not run as root to two rules: it cannot read the kernel log, and its
// bounding set is exactly what it is granted. A non-root unit with
// NoNewPrivileges holds only its ambient capabilities, so a wider bounding
// set changes nothing today and only widens what a later mistake hands out.
//
// vmmd is the only unit allowed to run as root (spec §11), so it is the only
// one this test may skip: a unit that leaves User= out is root and fails here.
func TestNonRootUnitsBoundCapabilitiesAndHideKernelLog(t *testing.T) {
	entries := append(append([]Entry(nil), Registry...), OptionalRegistry...)
	if len(entries) == 0 {
		t.Fatal("the daemon registry is empty")
	}
	var root []string
	for _, e := range entries {
		u := e.Unit()
		if u.User == "" || u.User == "root" {
			root = append(root, e.Name)
			continue
		}
		t.Run(e.Name, func(t *testing.T) {
			var bounding, ambient []string
			hasBounding, hidesKernelLog := false, false
			for _, line := range strings.Split(string(u.Render()), "\n") {
				switch {
				case line == "ProtectKernelLogs=yes":
					hidesKernelLog = true
				case strings.HasPrefix(line, "CapabilityBoundingSet="):
					hasBounding = true
					bounding = capabilitySet(strings.TrimPrefix(line, "CapabilityBoundingSet="))
				case strings.HasPrefix(line, "AmbientCapabilities="):
					ambient = capabilitySet(strings.TrimPrefix(line, "AmbientCapabilities="))
				}
			}
			if !hidesKernelLog {
				t.Errorf("faas-%s.service: missing %q", e.Name, "ProtectKernelLogs=yes")
			}
			if !u.NoNewPrivileges {
				t.Errorf("faas-%s.service: NoNewPrivileges is off, so the bounding set is no longer the limit this test assumes", e.Name)
			}
			if !hasBounding {
				t.Fatalf("faas-%s.service: no CapabilityBoundingSet= line; an unset bounding set is the full set", e.Name)
			}
			// systemd drops an ambient capability the bounding set lacks,
			// without an error, so this holds for the exceptions too.
			for _, c := range ambient {
				if !slices.Contains(bounding, c) {
					t.Errorf("faas-%s.service: ambient %s is outside the bounding set %v and would be dropped", e.Name, c, bounding)
				}
			}
			if _, ok := boundingSetExceptions[e.Name]; ok {
				return
			}
			if !slices.Equal(bounding, ambient) {
				t.Errorf("faas-%s.service: bounding set %v, ambient set %v; make them equal or add the daemon to boundingSetExceptions with the reason", e.Name, bounding, ambient)
			}
		})
	}
	if !slices.Equal(root, []string{"vmmd"}) {
		t.Errorf("units running as root (User= unset or root): %v, want only vmmd", root)
	}
}

// capabilitySet returns the capabilities named in a directive body,
// upper-cased and sorted, so two spellings of one set compare equal.
func capabilitySet(body string) []string {
	set := strings.Fields(strings.ToUpper(body))
	slices.Sort(set)
	return slices.Compact(set)
}

// TestRealtimedRoleCopyCarriesGeneratedSandbox covers the realtimed unit the
// generator does not write: the gatewayd-internal role ships a hand-kept copy,
// and it is the copy nodes run.
func TestRealtimedRoleCopyCarriesGeneratedSandbox(t *testing.T) {
	const path = "../../deploy/ansible/roles/gatewayd_internal_service/files/faas-realtimed.service"
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read role copy of the realtimed unit: %v", err)
	}
	assertSandboxLinesEqual(t, path, string(raw), UnitRealtimed())
}

// assertSandboxLinesEqual fails unless a hand-kept unit file carries the same
// sandbox directives as the generated unit, in the same order. Presence alone
// is not enough: systemd lets a later assignment win, so one extra line
// (`PrivateDevices=no`) would undo a directive that is still there.
func assertSandboxLinesEqual(t *testing.T, path, handKept string, generated daemonunit.Unit) {
	t.Helper()
	want := sandboxLines(string(generated.Render()))
	if len(want) < 15 {
		t.Fatalf("generated unit renders %d sandbox lines, want at least 15: %v", len(want), want)
	}
	got := sandboxLines(handKept)
	if !slices.Equal(got, want) {
		t.Errorf("%s: sandbox directives differ from the generated unit\n got: %v\nwant: %v", path, got, want)
	}
}

func sandboxLines(unit string) []string {
	var out []string
	for _, line := range strings.Split(unit, "\n") {
		if name, _, ok := strings.Cut(line, "="); ok && isSandboxDirective(name) {
			out = append(out, line)
		}
	}
	return out
}

func isSandboxDirective(name string) bool {
	switch name {
	case "CapabilityBoundingSet", "AmbientCapabilities", "NoNewPrivileges",
		"PrivateTmp", "PrivateDevices", "LockPersonality":
		return true
	}
	return strings.HasPrefix(name, "Protect") || strings.HasPrefix(name, "Restrict") ||
		strings.HasPrefix(name, "SystemCall")
}
