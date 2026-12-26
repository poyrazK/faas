package scheddgrpc

import "time"

// SetAgentRunHandoverGrace shortens how long a run waits for the next agentd.
func (s *Server) SetAgentRunHandoverGrace(d time.Duration) { s.heldRuns.grace = d }
