// Package dbvmtest holds what the database VM metal tests share across
// packages (ADR-1027): the kernel and VMM they boot. The defaults are the
// paths a database node uses; scripts/test-database-metal.sh sets them to the
// release it qualifies.
package dbvmtest

import (
	"cmp"
	"os"
)

// KernelPath is the guest kernel the metal tests boot.
func KernelPath() string {
	return cmp.Or(os.Getenv("FAAS_DBVM_KERNEL"), "/srv/fc/kernel/1.17.0")
}

// FirecrackerPath is the VMM the metal tests run.
func FirecrackerPath() string {
	return cmp.Or(os.Getenv("FAAS_DBVM_FIRECRACKER"), "/usr/local/bin/firecracker")
}

// JailerPath is the jailer the metal tests run it under.
func JailerPath() string {
	return cmp.Or(os.Getenv("FAAS_DBVM_JAILER"), "/usr/local/bin/jailer")
}
