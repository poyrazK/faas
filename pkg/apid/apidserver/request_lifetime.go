package apidserver

import (
	"context"
	"net/http"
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

// graceFromShutdown ends ordinary requests and long polls
// restartRequestGrace after server's Shutdown begins. A plain stop uses it
// with endStreams: wire.HTTPDrain keeps serving for up to a second before it
// calls Shutdown, and a grace counted from the stop could be over before a
// request that arrives in that second has run.
func (l *requestLifetime) graceFromShutdown(server *http.Server) {
	server.RegisterOnShutdown(func() { time.AfterFunc(restartRequestGrace, l.endRequests) })
}

// end ends SSE streams at once, so their clients reconnect to the next
// process, and everything else restartRequestGrace later. A hand-off's old
// generation uses it near the end of its drain, long after its Shutdown began.
func (l *requestLifetime) end() {
	l.endStreams()
	time.AfterFunc(restartRequestGrace, l.endRequests)
}
