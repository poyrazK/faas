package wire

// The bounded log snapshot is an opt-in profile of the internal Vmmd.Logs
// stream. The end timestamp is RFC3339Nano and exclusive. A new client
// requires the version echo before trusting a clean EOF: older nodes ignore
// the end metadata and cannot attest to ring-generation coverage.
const (
	LogWindowEndMetadata     = "faas-log-window-end"
	LogWindowProfileMetadata = "faas-log-window-profile"
	LogWindowProfile         = "bounded-v2"
	LogWindowMaxFrames       = 4096
)

// LogWindowMaxScan bounds retained rows inspected while the worker holds
// the log writer lock, independently of the number of matching frames.
const LogWindowMaxScan = 16384
