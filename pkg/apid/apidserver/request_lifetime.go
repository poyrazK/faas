package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/reqbudget"
)

// restartRequestGrace bounds how long ordinary requests may keep running once
// apid stops. On a plain restart faas-apid.socket queues new connections
// until the next process accepts them, so this is also the most a slow
// request can add to that pause.
const restartRequestGrace = time.Second

// requestLifetime owns the context apid's HTTP requests run under
// (docs/adr/1736-zero-downtime-daemon-restarts.md).
//
// Streams and ordinary requests end separately. One shared context used to
// end both the moment apid stopped, so each request in flight lost its
// database calls and failed: during rc.423's rollout (2026-12-26) a /readyz
// answered 503 that way and failed the release's availability gate.
type requestLifetime struct {
	base        context.Context
	endStreams  context.CancelFunc
	endRequests context.CancelFunc
}

func newRequestLifetime(parent context.Context) *requestLifetime {
	requests, endRequests := context.WithCancel(context.WithoutCancel(parent))
	streams, endStreams := context.WithCancel(requests)
	return &requestLifetime{
		base:        reqbudget.WithStreamEnd(requests, streams),
		endStreams:  endStreams,
		endRequests: endRequests,
	}
}

// end ends SSE streams at once, so their clients reconnect to the next
// process, and everything else (ordinary requests and long polls)
// restartRequestGrace later.
func (l *requestLifetime) end() {
	l.endStreams()
	time.AfterFunc(restartRequestGrace, l.endRequests)
}
