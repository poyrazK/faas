package daemonunitspec

// syscallLogOutsideServiceSet is stage 1 of the fleet syscall filter
// (ADR-20261218100939): a call outside systemd's @system-service set is
// written to the audit log and still runs. Stage 2 turns the same set into an
// enforcing SystemCallFilter once production shows which calls each daemon
// and its helper programs make.
//
// Two kinds of unit carry no log filter. vmmd: seccomp filters are inherited,
// so every jailer and Firecracker process would run under it. The public edge
// listeners: they already enforce a filter (ADR-20261103163954 §4), and a
// refused call is not logged.
func syscallLogOutsideServiceSet() []string {
	return []string{"~@system-service"}
}
