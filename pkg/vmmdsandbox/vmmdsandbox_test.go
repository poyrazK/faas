package vmmdsandbox

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/daemonunitspec"
)

// The settings that change which syscalls vmmd may make, and so which code
// paths run, must reach the transient service: RestrictSUIDSGID is the one
// that refuses openat2.
func TestPropertiesCarryTheProductionFilters(t *testing.T) {
	unit, err := daemonunitspec.UnitByName("vmmd")
	if err != nil {
		t.Fatal(err)
	}
	props := Properties(unit.Render(), []string{"/scratch"})
	for _, want := range []string{"RestrictSUIDSGID=yes", "SystemCallArchitectures=native", "LockPersonality=yes",
		"RestrictRealtime=yes", "NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes",
		"ProtectKernelLogs=yes", "SystemCallErrorNumber=EPERM"} {
		if !slices.Contains(props, want) {
			t.Errorf("properties %v lack %s", props, want)
		}
	}
	var rw []string
	for _, p := range props {
		if v, ok := strings.CutPrefix(p, "ReadWritePaths="); ok {
			rw = strings.Fields(v)
		}
	}
	for _, want := range []string{"-/srv/fc", "-/run/faas", "/scratch"} {
		if !slices.Contains(rw, want) {
			t.Errorf("ReadWritePaths %v lack %s", rw, want)
		}
	}
}

func TestPropertiesReadOnlyTheServiceSection(t *testing.T) {
	rendered := "[Unit]\nRestrictSUIDSGID=no\n\n[Service]\nExecStart=/bin/vmmd\nReadWritePaths=/a -/b\nRestrictSUIDSGID=yes\nMemoryMax=6G\n\n[Install]\nProtectSystem=full\n"
	got := Properties([]byte(rendered), []string{"/w"})
	want := []string{"ReadWritePaths=-/a -/b /w", "RestrictSUIDSGID=yes"}
	if !slices.Equal(got, want) {
		t.Fatalf("Properties = %q, want %q", got, want)
	}
}

func TestRunTestsSkipsInsideTheSandbox(t *testing.T) {
	t.Setenv(innerEnv, "1")
	if !Inside() {
		t.Fatal("Inside() = false with the inner marker set")
	}
	skipped := false
	t.Run("inner", func(t *testing.T) {
		t.Cleanup(func() { skipped = t.Skipped() })
		RunTests(t, "TestNothing")
	})
	if !skipped {
		t.Fatal("RunTests inside the sandbox did not skip")
	}
}
