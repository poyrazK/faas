package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/bridgecompletion"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

// reportExchanges applies vmmd's per-request duties to the exchanges forwardd
// carries (instancebridge events.go): the HTTP cap, the in-flight trace, and
// the invoke, guest-outcome and stuck reports. Requests without
// instancebridge.ReportHeader, vmmd's own, pass straight through. It runs
// inside countRequests, so the request is already counted in flight.
func reportExchanges(next http.Handler, counters *instancebridge.Counters) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(instancebridge.ReportHeader) != "1" {
			next.ServeHTTP(w, r)
			return
		}
		headers := requestHeaderPairs(r)
		traceparent, deadline := instancebridge.RequestTrace(headers, time.Now())
		end, err := counters.BeginReported(traceparent, deadline)
		if err != nil {
			refuseBusy(w, err)
			return
		}
		defer end()
		counters.ReportInvoke(instancebridge.InvocationMetadata(r.Method, r.URL.RequestURI(), headers))

		done := make(chan struct{})
		defer close(done)
		go watchStuck(r.Context(), done, counters.ReportStuck)

		next.ServeHTTP(w, r)
		switch {
		case w.Header().Get(bridgecompletion.GuestErrorHeader) != "":
			counters.ReportGuest(true)
		case r.Context().Err() == nil:
			// The guest answered (any status): the guest connection works.
			counters.ReportGuest(false)
		}
	})
}

// stuckAfter is instancebridge.StuckAfter; tests shorten it.
var stuckAfter = instancebridge.StuckAfter

// watchStuck reports the exchange stuck if its handler is still running
// instancebridge.StuckAfter after its client went away.
func watchStuck(ctx context.Context, done <-chan struct{}, report func()) {
	select {
	case <-done:
		return
	case <-ctx.Done():
	}
	t := time.NewTimer(stuckAfter)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		report()
	}
}

// refuseBusy answers an exchange past the HTTP cap with a 429 that tells
// forwardd the cap, which it answers as vmmd's admission does.
func refuseBusy(w http.ResponseWriter, err error) {
	var busy *instancebridge.BusyError
	if errors.As(err, &busy) {
		w.Header().Set(instancebridge.BusyHeader, strconv.Itoa(busy.Limit)+" "+strconv.Itoa(busy.Observed))
	}
	http.Error(w, "Too many requests: the app is at its concurrency limit", http.StatusTooManyRequests)
}

// requestHeaderPairs lists the request's headers as name, value pairs, with
// the bridge's private headers left out.
func requestHeaderPairs(r *http.Request) [][2]string {
	out := make([][2]string, 0, len(r.Header))
	for name, values := range r.Header {
		if isBridgeRequestHeader(name) {
			continue
		}
		for _, v := range values {
			out = append(out, [2]string{name, v})
		}
	}
	return out
}
