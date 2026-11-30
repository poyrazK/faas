// adr: 20261107122928 — amendment 9: why an instance the idle ladder
// measures was awake, tagged on each resource minute.
package api

// Awake reasons. vmmd samples one with each guest resource slot and tags the
// minute with the most common; app health reports them for apps that rarely
// sleep.
const (
	// AwakeReasonRequests: a request was in flight, or one ended less than
	// the instance's L1 delay ago.
	AwakeReasonRequests = "requests"
	// AwakeReasonCPU: idle, but the app's own CPU kept the activity guard
	// from pausing it.
	AwakeReasonCPU = "cpu"
	// AwakeReasonNet: idle, but the app's own traffic kept the guard from
	// pausing it.
	AwakeReasonNet = "net"
	// AwakeReasonPausable: idle and paused, or about to be.
	AwakeReasonPausable = "pausable"
	// AwakeReasonNotPaused: idle, but its declared pause (when_idle, never)
	// keeps it running.
	AwakeReasonNotPaused = "not_paused"
)

// ValidAwakeReason reports whether r is an awake reason, or empty (not
// measured).
func ValidAwakeReason(r string) bool {
	switch r {
	case "", AwakeReasonRequests, AwakeReasonCPU, AwakeReasonNet, AwakeReasonPausable, AwakeReasonNotPaused:
		return true
	}
	return false
}
