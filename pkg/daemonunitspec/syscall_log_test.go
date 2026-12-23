package daemonunitspec

import (
	"slices"
	"testing"
)

// TestUnitsLogOrFilterSyscalls holds every unit to one of three states
// (ADR-20261218100939). A non-root daemon either enforces a SystemCallFilter
// or logs every call outside @system-service. It never does neither, and
// never both: a call the filter refuses is not logged, so the log line would
// read as "clean" while proving nothing. vmmd logs nothing: a seccomp filter
// is inherited, so one on vmmd would run in every jailer and Firecracker
// process.
func TestUnitsLogOrFilterSyscalls(t *testing.T) {
	entries := append(append([]Entry(nil), Registry...), OptionalRegistry...)
	if len(entries) == 0 {
		t.Fatal("the daemon registry is empty")
	}
	logging := 0
	for _, e := range entries {
		u := e.Unit()
		root := u.User == "" || u.User == "root"
		filters, logs := len(u.SystemCallFilter) > 0, len(u.SystemCallLog) > 0
		switch {
		case root && logs:
			t.Errorf("faas-%s.service runs as root and sets SystemCallLog=%v; its child processes would inherit the filter", e.Name, u.SystemCallLog)
		case root:
		case filters && logs:
			t.Errorf("faas-%s.service sets both SystemCallFilter and SystemCallLog; a refused call is not logged, so drop the log line", e.Name)
		case filters:
		case !slices.Equal(u.SystemCallLog, syscallLogOutsideServiceSet()):
			t.Errorf("faas-%s.service: SystemCallLog=%v, want %v or an enforcing SystemCallFilter", e.Name, u.SystemCallLog, syscallLogOutsideServiceSet())
		default:
			logging++
		}
	}
	if logging == 0 {
		t.Error("no unit carries the log-only set; if every daemon now enforces a filter, delete syscallLogOutsideServiceSet and this branch")
	}
}
