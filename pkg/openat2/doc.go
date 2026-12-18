// Package openat2 opens paths with openat2(2) resolve restrictions and keeps
// working where the syscall itself is unavailable.
//
// systemd's RestrictSUIDSGID=yes (and DynamicUser=yes, which implies it)
// installs a seccomp filter that answers every openat2 call with ENOSYS: the
// filter cannot inspect the mode inside struct open_how, so it refuses the
// whole syscall and expects callers to fall back to openat(2). Almost every
// Gregale unit sets it, faas-vmmd.service included, so on a production node
// the fallback here is the path that runs, not a compatibility corner.
//
// Open tries openat2 first and, after the first ENOSYS, walks the path one
// component at a time from descriptors it already holds. The walk implements
// exactly the restrictions the tree uses (RESOLVE_NO_SYMLINKS, which every
// caller sets, plus RESOLVE_NO_MAGICLINKS, RESOLVE_BENEATH and
// RESOLVE_NO_XDEV) and refuses anything else with ENOSYS rather than resolve
// it more loosely than the kernel would.
//
// The package builds only on Linux; doc.go keeps it a valid package elsewhere.
//
// adr: 20261022184951 — native runtime snapshots live in a tree only vmmd writes.
package openat2
