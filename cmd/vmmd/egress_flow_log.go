package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/netns"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// listEgressFlowsFunc is the per-netns set listing seam; production uses
// netns.ListEgressFlowsInNetns for allowed flows and
// netns.ListEgressDropsInNetns for blocked attempts.
type listEgressFlowsFunc func(context.Context, string) ([]netns.EgressFlow, error)

// egressFlowLogger turns each instance's egress_flows and egress_blocked nft
// sets into egress flow log rows (ADR-371). A row is written the first poll
// a (destination, port) pair is present; the pair is written again only
// after it expired from the set, i.e. after 10 minutes without a new flow
// (or blocked attempt) to it. Rows from egress_blocked are marked blocked.
type egressFlowLogger struct {
	store     state.EgressFlowLogStore
	list      listEgressFlowsFunc
	listDrops listEgressFlowsFunc
	nodeName  string
	ops       *wire.OpsMetrics
	log       *slog.Logger
	seen      map[string]map[netns.EgressFlow]struct{}
	seenDrops map[string]map[netns.EgressFlow]struct{}
	// finals carries each torn-down instance's last set listing to the
	// logger goroutine (Drain); only that goroutine touches the other fields.
	finals chan egressFinal
	// goneSince holds when an instance with state left the live map: its seen
	// state is kept for egressSeenGrace so a final that is still in flight
	// dedupes against it. retired holds the instances a final was written
	// for, which later ticks skip.
	goneSince map[string]time.Time
	retired   map[string]time.Time
}

const (
	// egressSeenGrace is how long a gone instance's seen state outlives its
	// live entry. Teardown removes the instance from the live map first, so
	// the final listing can arrive after a tick saw it gone.
	egressSeenGrace = time.Minute
	// egressRetiredFor is how long a finalised instance stays skipped.
	egressRetiredFor = 10 * time.Minute
	// egressFinalQueue bounds the queued final listings. A full queue drops
	// the listing: the log is evidence, not accounting, and teardown must not
	// wait for it.
	egressFinalQueue = 64
)

// egressFinal is one instance's last listing of its egress sets, read at
// teardown while its namespace still existed.
type egressFinal struct {
	instance     string
	meta         fcvm.LiveEgressInstance
	flows, drops []netns.EgressFlow
}

func newEgressFlowLogger(store state.EgressFlowLogStore, list, listDrops listEgressFlowsFunc, nodeName string, ops *wire.OpsMetrics, log *slog.Logger) *egressFlowLogger {
	if list == nil {
		list = netns.ListEgressFlowsInNetns
	}
	if listDrops == nil {
		listDrops = netns.ListEgressDropsInNetns
	}
	if log == nil {
		log = slog.Default()
	}
	return &egressFlowLogger{store: store, list: list, listDrops: listDrops, nodeName: nodeName, ops: ops, log: log,
		seen:      make(map[string]map[netns.EgressFlow]struct{}),
		seenDrops: make(map[string]map[netns.EgressFlow]struct{}),
		finals:    make(chan egressFinal, egressFinalQueue),
		goneSince: make(map[string]time.Time),
		retired:   make(map[string]time.Time)}
}

// egressBlockedRowsPerInstance caps the blocked rows one instance adds per
// poll. Pairs over the cap are not marked seen, so they are logged on later
// polls while they stay in the set; a scan cannot turn one poll into a huge
// insert.
const egressBlockedRowsPerInstance = 256

// egressSetPoll is one set's pending rows and the state to remember once
// they are stored.
type egressSetPoll struct {
	records []state.EgressFlowRecord
	// next is the seen state after a successful insert: pairs still in the
	// set that were logged before or are logged now.
	next map[string]map[netns.EgressFlow]struct{}
	// kept is the seen state after a failed insert: only pairs still in the
	// set that were logged before, so the new ones are retried next poll.
	kept map[string]map[netns.EgressFlow]struct{}
}

func (l *egressFlowLogger) tick(ctx context.Context, now time.Time, live map[string]fcvm.LiveEgressInstance) {
	allowed := egressSetPoll{next: map[string]map[netns.EgressFlow]struct{}{}, kept: map[string]map[netns.EgressFlow]struct{}{}}
	blocked := egressSetPoll{next: map[string]map[netns.EgressFlow]struct{}{}, kept: map[string]map[netns.EgressFlow]struct{}{}}
	for instance, meta := range live {
		if ctx.Err() != nil {
			return
		}
		if meta.Netns == "" {
			continue
		}
		if _, done := l.retired[instance]; done {
			continue // its final listing is already written
		}
		l.collect(ctx, now, instance, meta, false, &allowed)
		l.collect(ctx, now, instance, meta, true, &blocked)
	}
	keep := l.trackGone(now, live)
	// Allowed flows and blocked attempts are separate inserts: a failed
	// blocked batch must not cost the allowed flows abuse reports trace.
	l.seen = l.persist(ctx, "flow", l.seen, allowed, keep)
	l.seenDrops = l.persist(ctx, "drop", l.seenDrops, blocked, keep)
	l.prune(now)
}

// trackGone notes when instances with state left the live map and returns
// whether an instance's seen state is still kept: live, or gone for less than
// egressSeenGrace.
func (l *egressFlowLogger) trackGone(now time.Time, live map[string]fcvm.LiveEgressInstance) func(string) bool {
	for _, seen := range []map[string]map[netns.EgressFlow]struct{}{l.seen, l.seenDrops} {
		for instance := range seen {
			if _, ok := live[instance]; ok {
				delete(l.goneSince, instance)
			} else if _, ok := l.goneSince[instance]; !ok {
				l.goneSince[instance] = now
			}
		}
	}
	return func(instance string) bool {
		if _, ok := live[instance]; ok {
			return true
		}
		since, ok := l.goneSince[instance]
		return ok && now.Sub(since) < egressSeenGrace
	}
}

// prune forgets bookkeeping for instances that no longer hold state.
func (l *egressFlowLogger) prune(now time.Time) {
	for instance := range l.goneSince {
		_, a := l.seen[instance]
		_, b := l.seenDrops[instance]
		if !a && !b {
			delete(l.goneSince, instance)
		}
	}
	for instance, at := range l.retired {
		if now.Sub(at) > egressRetiredFor {
			delete(l.retired, instance)
		}
	}
}

// persist inserts one set's rows and returns the seen state to keep. Seen
// advances only when the insert succeeds; on failure the new pairs stay
// unseen and are retried next poll while they remain in the set.
func (l *egressFlowLogger) persist(ctx context.Context, what string, seen map[string]map[netns.EgressFlow]struct{},
	poll egressSetPoll, keep func(string) bool) map[string]map[netns.EgressFlow]struct{} {
	nextState := poll.next
	if !l.insert(ctx, what, poll.records) {
		nextState = poll.kept
	}
	// Instances whose listing failed keep their previous state, as do gone
	// instances during their grace; the rest are forgotten.
	for instance, prev := range seen {
		if !keep(instance) {
			continue
		}
		if _, ok := nextState[instance]; !ok {
			nextState[instance] = prev
		}
	}
	return nextState
}

// insert stores rows in one statement, reporting whether it succeeded. A
// failure is logged; the caller decides whether to retry.
func (l *egressFlowLogger) insert(ctx context.Context, what string, records []state.EgressFlowRecord) bool {
	if len(records) == 0 {
		return true
	}
	if err := l.store.InsertEgressFlows(ctx, records); err != nil {
		l.log.Warn("egress flow log: insert failed", "set", what, "rows", len(records), "err", err)
		return false
	}
	if l.ops != nil {
		l.ops.EgressFlowLogRows().Add(float64(len(records)))
	}
	return true
}

// collect lists one instance's allowed or blocked set and adds a record for
// every pair not logged before (at most egressBlockedRowsPerInstance for
// blocked attempts). A failed listing leaves the instance out of poll, so it
// keeps its previous state.
func (l *egressFlowLogger) collect(ctx context.Context, now time.Time, instance string, meta fcvm.LiveEgressInstance,
	blocked bool, poll *egressSetPoll) {
	list, what := l.list, "flow"
	if blocked {
		list, what = l.listDrops, "drop"
	}
	flows, err := list(ctx, meta.Netns)
	if err != nil {
		l.log.Warn("egress flow log: list failed", "set", what, "instance", instance, "netns", meta.Netns, "err", err)
		return
	}
	l.diff(now, instance, meta, flows, blocked, poll)
}

// diff adds a record to poll for every listed pair not logged before for the
// instance and records the resulting seen state.
func (l *egressFlowLogger) diff(now time.Time, instance string, meta fcvm.LiveEgressInstance, flows []netns.EgressFlow,
	blocked bool, poll *egressSetPoll) {
	seen := l.seen
	if blocked {
		seen = l.seenDrops
	}
	prev := seen[instance]
	next := make(map[netns.EgressFlow]struct{}, len(flows))
	kept := make(map[netns.EgressFlow]struct{}, len(prev))
	added := 0
	for _, f := range flows {
		if _, ok := prev[f]; ok {
			next[f] = struct{}{}
			kept[f] = struct{}{}
			continue
		}
		if blocked && added >= egressBlockedRowsPerInstance {
			continue
		}
		added++
		next[f] = struct{}{}
		poll.records = append(poll.records, state.EgressFlowRecord{
			ObservedAt: now, NodeName: l.nodeName, AccountID: meta.AccountID, AppID: meta.AppID,
			InstanceID: instance, RemoteIP: f.Addr, RemotePort: f.Port, Protocol: f.Protocol, Blocked: blocked,
			SourceIP: meta.StaticEgressIP,
		})
	}
	poll.next[instance] = next
	poll.kept[instance] = kept
}

// Drain is fcvm.EgressDrainFunc: it reads an instance's egress sets one last
// time at teardown, with the guest dead and its namespace still in place, and
// queues the listing for the logger goroutine. It runs on the teardown path,
// so it does no database work and never blocks: a failed listing (the
// namespace is already gone) or a full queue drops the final listing, and the
// regular poll's rows stay.
func (l *egressFlowLogger) Drain(ctx context.Context, instance string, meta fcvm.LiveEgressInstance) {
	f := egressFinal{instance: instance, meta: meta}
	var flowErr, dropErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); f.flows, flowErr = l.list(ctx, meta.Netns) }()
	go func() { defer wg.Done(); f.drops, dropErr = l.listDrops(ctx, meta.Netns) }()
	wg.Wait()
	if flowErr != nil || dropErr != nil {
		l.log.Debug("egress flow log: final list incomplete", "instance", instance, "netns", meta.Netns,
			"flow_err", flowErr, "drop_err", dropErr)
	}
	if len(f.flows) == 0 && len(f.drops) == 0 {
		return
	}
	select {
	case l.finals <- f:
	default:
		l.log.Warn("egress flow log: final drain queue full; dropped", "instance", instance)
	}
}

// final writes the pairs of an instance's last listing that its polls had not
// logged, then forgets the instance. It is not retried: the instance is gone.
func (l *egressFlowLogger) final(ctx context.Context, now time.Time, f egressFinal) {
	l.retired[f.instance] = now
	allowed := egressSetPoll{next: map[string]map[netns.EgressFlow]struct{}{}, kept: map[string]map[netns.EgressFlow]struct{}{}}
	blocked := egressSetPoll{next: map[string]map[netns.EgressFlow]struct{}{}, kept: map[string]map[netns.EgressFlow]struct{}{}}
	l.diff(now, f.instance, f.meta, f.flows, false, &allowed)
	l.diff(now, f.instance, f.meta, f.drops, true, &blocked)
	l.insert(ctx, "final flow", allowed.records)
	l.insert(ctx, "final drop", blocked.records)
	delete(l.seen, f.instance)
	delete(l.seenDrops, f.instance)
	delete(l.goneSince, f.instance)
}

// startEgressFlowLog wires the egress flow logger and starts it on the
// counter poll's cadence. A nil store (vmmd without a database) disables it.
// The teardown drain is set here, synchronously, because Manager setters are
// not safe against concurrent teardowns.
func startEgressFlowLog(ctx context.Context, mgr *fcvm.Manager, store state.EgressFlowLogStore, nodeName string,
	list, listDrops listEgressFlowsFunc, ops *wire.OpsMetrics, interval time.Duration, log *slog.Logger) {
	if mgr == nil || store == nil {
		return
	}
	logger := newEgressFlowLogger(store, list, listDrops, nodeName, ops, log)
	mgr.SetEgressDrain(logger.Drain)
	go logger.run(ctx, mgr, interval)
}

func (l *egressFlowLogger) run(ctx context.Context, mgr *fcvm.Manager, interval time.Duration) {
	if interval <= 0 {
		interval = EgressPollInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			l.tick(ctx, now.UTC(), mgr.SnapshotLiveEgress())
		case f := <-l.finals:
			l.final(ctx, time.Now().UTC(), f)
		}
	}
}
