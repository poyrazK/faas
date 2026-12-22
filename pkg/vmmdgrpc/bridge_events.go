package vmmdgrpc

// vmmd acts on its bridges' reports of the HTTP exchanges forwardd carries
// (connection-survival ADR P2, slice 5b; instancebridge events.go), as it
// does for the forwards it serves itself: it sets each bridge's HTTP cap to
// the instance's admission cap (and the registry pass keeps it current),
// counts the bridges' reported exchanges in flight against that cap beside
// its own forwards (OPEN events), runs the invoke extension hook, counts guest
// connection failures (replacing the bridge, then reporting the instance
// unreachable), and replaces a bridge whose exchange did not complete. The
// resume watcher reads these events when the bridge has them (EVENTS) and
// keeps WATCH for an older bridge.

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/extension"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

var instanceBridgeEvents = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "vmmd_instance_bridge_events_total",
	Help: "Reported-exchange events vmmd read from instance bridges (connection-survival ADR P2): resume, guest_error, guest_ok, invoke, stuck; and fence (bridge replaced) and unreachable (instance reported).",
}, []string{"event"})

func init() {
	for _, e := range []string{"resume", "guest_error", "guest_ok", "invoke", "stuck", "fence", "unreachable"} {
		instanceBridgeEvents.WithLabelValues(e)
	}
}

// bridgeEventHandler acts on one bridge event.
type bridgeEventHandler func(entry *streamBridgeEntry, ev instancebridge.Event)

func (m *streamBridgeManager) setEventHandler(h bridgeEventHandler, httpCap func(instance string) (int, bool)) {
	m.mu.Lock()
	m.onEvent, m.httpCap = h, httpCap
	m.mu.Unlock()
}

func (m *streamBridgeManager) eventHandler() bridgeEventHandler {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.onEvent
}

// handleBridgeEvent is the Server's bridgeEventHandler.
func (s *Server) handleBridgeEvent(entry *streamBridgeEntry, ev instancebridge.Event) {
	ctx := context.Background()
	switch ev.Kind {
	case instancebridge.EventResume:
		instanceBridgeEvents.WithLabelValues("resume").Inc()
		s.resumeForBridge(entry.instance)
	case instancebridge.EventGuestError:
		instanceBridgeEvents.WithLabelValues("guest_error").Inc()
		v := s.streamBridges.noteGuestEntry(entry, true)
		s.log.Warn("vmmd: instance bridge could not reach the guest for a forwardd exchange",
			"instance", entry.instance, "streak", v.streak, "bridge_streak", ev.Streak)
		if v.fenceBridge {
			instanceBridgeEvents.WithLabelValues("fence").Inc()
			s.log.Warn("vmmd: replacing stream bridge after repeated guest connection failures",
				"instance", entry.instance, "failures", v.streak)
			s.streamBridges.invalidateEntry(ctx, entry)
		}
		if v.reportInstance {
			instanceBridgeEvents.WithLabelValues("unreachable").Inc()
			s.reportTrafficUnreachable(ctx, entry.instance)
		}
	case instancebridge.EventGuestOK:
		instanceBridgeEvents.WithLabelValues("guest_ok").Inc()
		s.streamBridges.noteGuestEntry(entry, false)
	case instancebridge.EventInvoke:
		instanceBridgeEvents.WithLabelValues("invoke").Inc()
		meta := ev.Invoke
		s.triggerInvokeHook(entry.instance, func() map[string]string { return meta })
	case instancebridge.EventOpen:
		s.streamBridges.setReportedOpen(entry, ev.Open)
	case instancebridge.EventStuck:
		instanceBridgeEvents.WithLabelValues("stuck").Inc()
		instanceBridgeEvents.WithLabelValues("fence").Inc()
		s.log.Warn("vmmd: bridge completion uncertain for a forwardd exchange; fencing child", "instance", entry.instance)
		s.streamBridges.invalidateEntry(ctx, entry)
	}
}

// triggerInvokeHook runs the instance's invoke extension hook in the
// background, when the backoff allows it and metadata (built only then)
// names an invocation. A slow or absent extension never adds latency to the
// request, and with invoke_hook_backoff on an instance without one gets no
// events for a while (ADR-20261025150000).
func (s *Server) triggerInvokeHook(instance string, metadata func() map[string]string) {
	hooker, ok := s.vmm.(extensionHookVMM)
	if !ok || !s.invokeHookAllowed(instance, time.Now()) {
		return
	}
	meta := metadata()
	if len(meta) == 0 {
		return
	}
	go func() {
		hookCtx, cancel := context.WithTimeout(context.Background(), extension.DefaultTimeout)
		defer cancel()
		err := hooker.TriggerExtensionHook(hookCtx, instance, string(extension.PhaseInvoke), meta)
		s.recordInvokeHook(instance, err, time.Now())
		if err != nil {
			s.log.Debug("invocation extension hook unavailable", "instance", instance, "err", err)
		}
	}()
}

// noteGuestEntry is noteGuestTransport for an exchange vmmd learned of from
// the bridge.
func (m *streamBridgeManager) noteGuestEntry(entry *streamBridgeEntry, failed bool) guestTransportVerdict {
	return m.noteGuestTransport(&streamBridgeLease{entry: entry}, failed)
}

// invalidateEntry is invalidate for a bridge vmmd learned of from its events.
func (m *streamBridgeManager) invalidateEntry(ctx context.Context, entry *streamBridgeEntry) {
	m.invalidate(ctx, &streamBridgeLease{entry: entry})
}

// bridgeHTTPCap is the HTTP cap a bridge enforces on forwardd's exchanges:
// the instance's admission cap, or none (0) when admission is not enforced.
// known is false while vmmd has no admission state for the instance (it is
// not live yet): the bridge must not be published with that answer.
func (s *Server) bridgeHTTPCap(instance string) (limit int, known bool) {
	provider, ok := s.vmm.(interface {
		HTTPAdmissionStatus(string) (fcvm.HTTPAdmissionStatus, bool)
	})
	if !ok {
		return 0, true
	}
	state, present := provider.HTTPAdmissionStatus(instance)
	if !present {
		return 0, false
	}
	if !state.Enabled {
		return 0, true
	}
	return state.Limit, true
}

// refreshHTTPCap sets entry's bridge's HTTP cap to the instance's current
// one when it differs from what vmmd last set, or was set before the
// instance's admission was known. It fails while the cap is unknown.
func (m *streamBridgeManager) refreshHTTPCap(ctx context.Context, entry *streamBridgeEntry) error {
	m.mu.Lock()
	httpCap, sent, set := m.httpCap, entry.httpCap, entry.capSet
	m.mu.Unlock()
	if httpCap == nil {
		return nil
	}
	n, known := httpCap(entry.instance)
	if !known {
		return errors.New("instance HTTP admission not known yet")
	}
	if set && n == sent {
		return nil
	}
	if err := setBridgeHTTPCap(ctx, entry, n); err != nil {
		return err
	}
	m.mu.Lock()
	entry.httpCap, entry.capSet = n, true
	m.mu.Unlock()
	return nil
}

// setReportedOpen records entry's bridge's reported exchanges in flight.
func (m *streamBridgeManager) setReportedOpen(entry *streamBridgeEntry, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.closed {
		return
	}
	entry.openKnown = true
	m.addReportedOpenLocked(entry.instance, n-entry.open)
	entry.open = n
}

// dropReportedOpen stops counting a closing entry's reported exchanges.
func (m *streamBridgeManager) dropReportedOpen(entry *streamBridgeEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.addReportedOpenLocked(entry.instance, -entry.open)
	entry.open = 0
}

func (m *streamBridgeManager) addReportedOpenLocked(instance string, delta int) {
	if delta == 0 {
		return
	}
	if m.reportedOpen == nil {
		m.reportedOpen = map[string]int{}
	}
	if n := m.reportedOpen[instance] + delta; n > 0 {
		m.reportedOpen[instance] = n
	} else {
		delete(m.reportedOpen, instance)
	}
}

// bridgeReportedOpen is the reported exchanges (forwardd's) instance's
// bridges carry, as their last OPEN events said.
func (m *streamBridgeManager) bridgeReportedOpen(instance string) int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reportedOpen[instance]
}

// bridgeReportedOpenKnown is bridgeReportedOpen, with known false when a
// reporting bridge of instance has not said (one from before OPEN, or one
// whose watcher has not connected yet).
func (m *streamBridgeManager) bridgeReportedOpenKnown(instance string) (n int, known bool) {
	if m == nil {
		return 0, true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, entry := range m.entries {
		if entry.instance == instance && entry.reports && !entry.closed && !entry.openKnown {
			return 0, false
		}
	}
	return m.reportedOpen[instance], true
}

// watchBridge watches entry's bridge: events when it has them, with its
// HTTP cap set first, else resumes only (WATCH). A throwaway connection sets
// the cap; an older bridge refuses it, which also says it has no events.
func (m *streamBridgeManager) watchBridge(ctx context.Context, entry *streamBridgeEntry, resume func(string)) error {
	handle := m.eventHandler()
	if handle == nil {
		return watchResumes(ctx, entry, resume)
	}
	m.mu.Lock()
	httpCap := m.httpCap
	m.mu.Unlock()
	capLimit, known := 0, true
	if httpCap != nil {
		capLimit, known = httpCap(entry.instance)
	}
	err := setBridgeHTTPCap(ctx, entry, capLimit)
	if errors.Is(err, instancebridge.ErrUnsupported) {
		return watchResumes(ctx, entry, resume)
	}
	if err != nil {
		return err
	}
	m.mu.Lock()
	entry.reports = true
	// An unknown cap (the instance is not live yet) is set again by the
	// registry pass before the bridge is published.
	entry.httpCap, entry.capSet = capLimit, known
	m.mu.Unlock()
	return watchEvents(ctx, entry, handle)
}

func setBridgeHTTPCap(ctx context.Context, entry *streamBridgeEntry, n int) error {
	conn, err := dialBridgeControlConn(ctx, entry)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	hctx, cancel := context.WithTimeout(ctx, bridgeControlDialTimeout)
	defer cancel()
	client, err := instancebridge.NewControlClient(hctx, conn, entry.instance)
	if err != nil {
		return err
	}
	return client.SetHTTPCap(hctx, n)
}

// watchEvents hands each event of entry's bridge to handle until the
// connection or ctx ends.
func watchEvents(ctx context.Context, entry *streamBridgeEntry, handle bridgeEventHandler) error {
	conn, err := dialBridgeControlConn(ctx, entry)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	hctx, hcancel := context.WithTimeout(ctx, bridgeControlDialTimeout)
	w, err := instancebridge.NewOpenEventWatcher(hctx, conn, entry.instance)
	hcancel()
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = w.Close() }()
	for {
		ev, err := w.Next()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		handle(entry, ev)
	}
}

// bridgeInflight asks instance's reporting bridges for the instance's only
// work when it is a forwardd exchange (instancebridge INFLIGHT). Only
// bridges that took their HTTP cap are asked: an older one would refuse and
// close the control connection.
func (m *streamBridgeManager) bridgeInflight(ctx context.Context, instance string) (inflightForward, bool) {
	if m == nil {
		return inflightForward{}, false
	}
	var found []inflightForward
	for _, t := range m.gateTargets(instance) {
		if t.client == nil || !t.reports {
			continue
		}
		tp, deadline, ok, err := t.client.Inflight(ctx)
		if err == nil && ok {
			found = append(found, inflightForward{traceparent: tp, deadline: deadline})
		}
	}
	if len(found) != 1 {
		return inflightForward{}, false
	}
	return found[0], true
}
