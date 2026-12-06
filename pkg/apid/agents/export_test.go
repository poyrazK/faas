package agents

import "time"

// RunSandboxActionCallbacks is the action delivery loop, for its test.
var RunSandboxActionCallbacks = (*Handler).runSandboxActionCallbacks

// SetSandboxActionInterval sets the delivery loop's poll and returns the
// restore.
func SetSandboxActionInterval(d time.Duration) func() {
	old := sandboxActionInterval
	sandboxActionInterval = d
	return func() { sandboxActionInterval = old }
}
