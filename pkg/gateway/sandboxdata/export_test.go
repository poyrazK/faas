package sandboxdata

import "time"

// SetTCPTimingForTest shortens h's tunnel ping interval, peer timeout and
// close-reply wait.
func SetTCPTimingForTest(h *Handler, ping, peer, closeReply time.Duration) {
	h.tcpTiming = tcpTiming{ping: ping, peer: peer, closeReply: closeReply}
}
