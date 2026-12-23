package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/logdrain"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

const appLogDrainReconcileInterval = 30 * time.Second
const appLogDrainHealthFlushInterval = 15 * time.Second
const appLogDrainAnalyticsRetention = 31 * 24 * time.Hour
const appLogDrainAnalyticsPruneInterval = time.Hour
const appLogDrainSecretSealLabel = "APP_LOG_DRAIN_AUTH_HEADER"

const (
	appLogDrainHealthUnknown  = "unknown"
	appLogDrainHealthHealthy  = "healthy"
	appLogDrainHealthDegraded = "degraded"
	appLogDrainHealthInactive = "inactive"

	// appLogDrainRequestTimeout matches logdrain's default per-request
	// timeout, which only applies when the sender builds its own client.
	appLogDrainRequestTimeout = 5 * time.Second

	// appLogDrainRetryWindow is how long a record keeps retrying while the
	// customer's endpoint is unavailable before it is dead-lettered. The
	// durable outbox holds later records meanwhile (production-us hunt #9,
	// H9-109: the old 0.3 s budget lost every record of a brief outage).
	appLogDrainRetryWindow = 10 * time.Minute
)

type appLogDrainStore interface {
	ListEnabledAppLogDrains(context.Context) ([]state.AppLogDrain, error)
}

type appLogDrainHealthStore interface {
	UpsertAppLogDrainHealth(context.Context, state.AppLogDrainHealth) error
}

type appLogDrainAnalyticsPruner interface {
	PruneAppLogDrainDeliveryAnalytics(context.Context, time.Time) error
}

type appLogDrainHealthLookupStore interface {
	AppLogDrainHealthByDrainID(context.Context, string) (state.AppLogDrainHealth, error)
}

type appLogDrainLookupStore interface {
	AppLogDrainByID(context.Context, string) (state.AppLogDrain, error)
}

// These optional lookup seams let runtime log records recover immutable
// deployment provenance without widening the schedd log-stream protocol.
// The production state store implements all three; small test stores can keep
// implementing only appLogDrainStore and records will retain their legacy
// fields.
type appLogDrainInstanceLookupStore interface {
	InstanceByID(context.Context, string) (state.Instance, error)
}

type appLogDrainDeploymentLookupStore interface {
	DeploymentByID(context.Context, string) (state.Deployment, error)
}

type appLogDrainNodeLookupStore interface {
	ComputeNodeByID(context.Context, string) (state.ComputeNode, error)
}

type appLogDrainProvenance struct {
	DeploymentID        string
	NodeID              string
	Region              string
	CommitSHA           string
	DeploymentTag       string
	DeploymentCreatedAt string
	ImageDigest         string
	Environment         string
}

// appLogDrainAppLookupStore resolves the app slug a datadog drain reports as
// its Datadog service tag (ADR-752) and an otlp drain as service.name.
type appLogDrainAppLookupStore interface {
	AppByID(context.Context, string) (state.App, error)
}

type appLogDrainManager struct {
	store    appLogDrainStore
	resolver logStreamerResolver
	unseal   func([]byte) (string, error)
	// openHeader, when set, opens a drain's header by reference through
	// secretd instead of unseal (ADR-20261110210000 slice 3f).
	openHeader logDrainHeaderOpener
	metrics    *gateway.Metrics
	log        *slog.Logger
	spoolRoot  string
	// spoolBudget bounds the pending bytes of every drain queue on the node.
	spoolBudget *logdrain.SpoolBudget
	// httpClient delivers to customer-supplied drain URLs. It must carry
	// the §11 dial-time egress guard; see newAppLogDrainHTTPClient.
	httpClient *http.Client
	// owns reports whether this gateway delivers a drain. Every
	// gatewayd-internal reconciles every enabled drain, so without it each
	// node streamed and delivered the same lines (production-us hunt #9:
	// two compute nodes, every line delivered twice). Nil keeps the
	// single-box behaviour of delivering every drain.
	owns func(context.Context, state.AppLogDrain) (bool, error)
	// capabilityAllowed stops delivering the drains of an account whose
	// log-drains capability is off (ADR-20261023115741); its running
	// workers retire at the next reconcile. Nil delivers every drain.
	capabilityAllowed func(capability, accountID string) bool
	// edgeEgress meters each delivered line's bytes as the app's egress
	// (ADR-20261104132753): a drain sends them from Gregale's network on the
	// app's behalf. Nil meters nothing.
	edgeEgress func(appID string, n int64)

	mu         sync.Mutex
	shutdownMu sync.Mutex
	stopping   bool
	workers    map[string]*appLogDrainWorker
	active     map[string]int
	healthMu   sync.Mutex
	health     map[string]state.AppLogDrainHealth
	// handingOff names drains whose worker is flushing its spool after the
	// drain moved to another node: their health is the new owner's to write.
	handingOff              map[string]struct{}
	lastAnalyticsPrune      time.Time
	spoolLease              *flock.Flock
	standardNode            *localNodeID
	standardSessionID       string
	standardSession         state.ApplicationStandardLogConsumerSession
	standardInventories     []state.ApplicationStandardLogInventory
	standardInventoryCursor int
	standardHealthCursor    int
	standardFenced          bool
}

type appLogDrainWorker struct {
	spec             state.AppLogDrain
	cancel           context.CancelFunc
	standardObserver *appLogDrainStandardObserver
	standardHealth   *appLogDrainStandardHealthObserver
	done             chan struct{}
	stopping         bool
	// queue is the drain's durable outbox; its bytes leave the node spool
	// budget once the worker has stopped.
	queue *logdrain.Queue
	// stopStream ends the source stream (and AI log export) without stopping
	// the sender, so a worker handing its drain to another node still
	// delivers what it already spooled. handingOff marks that state.
	stopStream context.CancelFunc
	handingOff bool
}

func newAppLogDrainManager(store appLogDrainStore, resolver logStreamerResolver, unseal func([]byte) (string, error), metrics *gateway.Metrics, log *slog.Logger) *appLogDrainManager {
	if log == nil {
		log = slog.Default()
	}
	return &appLogDrainManager{
		store: store, resolver: resolver, unseal: unseal, metrics: metrics, log: log,
		spoolRoot:   envOrGateway("FAAS_LOG_DRAIN_SPOOL_ROOT", logdrain.DefaultSpoolRoot),
		spoolBudget: logdrain.NewSpoolBudget(appLogDrainSpoolBudgetBytes(envOrGateway("FAAS_LOG_DRAIN_SPOOL_BUDGET_BYTES", ""))),
		httpClient:  newAppLogDrainHTTPClient(),
		workers:     make(map[string]*appLogDrainWorker),
		active:      make(map[string]int),
		health:      make(map[string]state.AppLogDrainHealth),
	}
}

// newAppLogDrainOwnership makes the gateway on an app's owner node the only
// deliverer of that app's drains. The owner is apps.node_id, the same row
// scheddRouter.ScheddForApp follows to open the log stream. When ownership
// moves, the old owner stops at its next reconcile and the new one starts at
// its own, so a handoff can briefly overlap or gap by one reconcile interval.
func newAppLogDrainOwnership(store appLogDrainOwnerStore, nodeName string) func(context.Context, state.AppLogDrain) (bool, error) {
	var (
		mu     sync.Mutex
		nodeID string
	)
	return func(ctx context.Context, drain state.AppLogDrain) (bool, error) {
		mu.Lock()
		local := nodeID
		mu.Unlock()
		if local == "" {
			node, err := store.ComputeNodeByName(ctx, nodeName)
			if err != nil {
				return false, fmt.Errorf("resolve local compute node %q: %w", nodeName, err)
			}
			local = node.ID
			mu.Lock()
			nodeID = local
			mu.Unlock()
		}
		app, err := store.AppByID(ctx, drain.AppID)
		if err != nil {
			return false, err
		}
		return app.NodeID == local, nil
	}
}

type appLogDrainOwnerStore interface {
	ComputeNodeByName(context.Context, string) (state.ComputeNode, error)
	AppByID(context.Context, string) (state.App, error)
}

func (m *appLogDrainManager) Run(ctx context.Context) {
	if !m.waitForLogSpoolLease(ctx, time.Second) {
		return
	}
	defer func() { _ = m.spoolLease.Unlock() }()
	defer m.stopAllLogWorkersJoined(ctx)
	m.reconcile(ctx)
	m.flushHealth(ctx)
	if m.standardLogConsumerFenced() {
		return
	}
	ticker := time.NewTicker(appLogDrainHealthFlushInterval)
	defer ticker.Stop()
	reconcileTicker := time.NewTicker(appLogDrainReconcileInterval)
	defer reconcileTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			m.stopAllLogWorkersJoined(ctx)
			flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			m.flushHealth(flushCtx)
			cancel()
			return
		case <-reconcileTicker.C:
			m.reconcile(ctx)
		case <-ticker.C:
			m.flushHealth(ctx)
			if m.standardLogConsumerFenced() {
				return
			}
		}
	}
}

func (m *appLogDrainManager) reconcile(ctx context.Context) {
	snapshot, err := m.loadLogConsumerSnapshot(ctx)
	if err != nil {
		m.log.WarnContext(ctx, "list enabled app log drains", slog.String("err", err.Error()))
		return
	}
	desired := make(map[string]state.AppLogDrain, len(snapshot.Drains))
	undecided := make(map[string]struct{})
	// movedAway are enabled drains another node now owns: this node's worker
	// flushes its spool there rather than dropping it.
	movedAway := make(map[string]struct{})
	for _, row := range snapshot.Drains {
		if m.capabilityAllowed != nil && !m.capabilityAllowed(capabilityLogDrains, row.AccountID) {
			continue
		}
		if m.owns != nil {
			owned, err := m.owns(ctx, row)
			if err != nil {
				// Keep whatever this gateway is already doing until the
				// owner resolves; never start a second deliverer on doubt.
				m.log.WarnContext(ctx, "resolve app log drain owner", slog.String("drain_id", row.ID), slog.String("app_id", row.AppID), slog.String("err", err.Error()))
				undecided[row.ID] = struct{}{}
			} else if !owned {
				movedAway[row.ID] = struct{}{}
				continue
			}
		}
		desired[row.ID] = row
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return
	}
	m.standardInventories = snapshot.Inventories
	for id := range undecided {
		if _, running := m.workers[id]; !running {
			delete(desired, id)
		}
	}
	for id, worker := range m.workers {
		spec, ok := desired[id]
		if worker.handingOff {
			// Flushing its spool for the new owner; it retires itself.
			if worker.stopping && m.retireLogDrainWorkerLocked(worker) {
				delete(m.workers, id)
			}
			continue
		}
		if !worker.stopping && ok && sameAppLogDrainSpec(worker.spec, spec) {
			continue
		}
		if _, moved := movedAway[id]; moved && !ok && !worker.stopping && worker.stopStream != nil {
			m.handOffLogDrainWorkerLocked(ctx, worker)
			continue
		}
		if m.retireLogDrainWorkerLocked(worker) {
			delete(m.workers, id)
		}
		if !ok {
			// No longer this node's drain (the app moved, or the drain was
			// disabled or deleted): stop writing its health, or this node's
			// frozen "inactive" row keeps overwriting the new owner's.
			m.forgetHealth(id)
		}
	}
	for _, spec := range desired {
		if _, exists := m.workers[spec.ID]; exists {
			continue
		}
		worker, err := m.startWorkerLocked(ctx, spec)
		if err != nil {
			m.markHealthStartFailure(spec, err)
			m.log.WarnContext(ctx, "start app log drain", slog.String("drain_id", spec.ID), slog.String("app_id", spec.AppID), slog.String("err", err.Error()))
			continue
		}
		m.workers[spec.ID] = worker
	}
	keep := make(map[string]struct{}, len(m.workers)+len(desired)+len(undecided))
	for id := range m.workers {
		keep[id] = struct{}{}
	}
	for id := range desired {
		keep[id] = struct{}{}
	}
	for id := range undecided {
		keep[id] = struct{}{}
	}
	m.pruneSpoolsLocked(ctx, keep, time.Now())
}

func (m *appLogDrainManager) startWorkerLocked(parent context.Context, spec state.AppLogDrain) (*appLogDrainWorker, error) {
	authHeader := ""
	if len(spec.AuthHeaderSealed) > 0 {
		var err error
		switch {
		case m.openHeader != nil:
			// ADR-20261110210000 slice 3f: by reference through secretd;
			// the sealed bytes on the row are not opened here.
			authHeader, err = m.openHeader(parent, spec.AppID, spec.ID)
		case m.unseal != nil:
			authHeader, err = m.unseal(spec.AuthHeaderSealed)
		default:
			return nil, errors.New("host age identities are unavailable")
		}
		if err != nil {
			return nil, err
		}
	}
	m.ensureHealth(parent, spec)
	durableQueue, err := logdrain.NewQueue(logdrain.QueueConfig{
		Root: m.spoolRoot, DrainID: spec.ID, Budget: m.spoolBudget,
	})
	if err != nil {
		return nil, err
	}
	standardObserver := m.newStandardLogObserver(spec)
	standardHealth := m.newStandardLogHealthObserver(spec)
	sender, err := logdrain.New(logdrain.Config{
		Kind:         logdrain.Kind(spec.Kind),
		TargetURL:    spec.TargetURL,
		AuthHeader:   authHeader,
		Service:      m.drainServiceName(parent, spec),
		DurableQueue: durableQueue,
		// ADR-20261104085150: one drain delivers at most this many line
		// bytes a second; the rest is dropped and counted.
		BytesPerSecond: api.LogDrainBytesPerSecond,
		BurstBytes:     api.LogDrainBurstBytes,
		RetryWindow:    appLogDrainRetryWindow,
		HTTPClient:     m.httpClient,
		OnDropped: func(record logdrain.Record) {
			standardHealth.rejected(record)
			m.metrics.IncLogDrainDropped(spec.AppID, string(spec.Kind))
			m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
				health.DroppedTotal++
				if health.Active {
					health.Status = appLogDrainHealthDegraded
				}
				health.LastError = "delivery queue dropped records"
			})
		},
		OnDelivered: func(record logdrain.Record) {
			if m.edgeEgress != nil {
				m.edgeEgress(spec.AppID, int64(len(record.Line)))
			}
			standardObserver.delivered(record)
			standardHealth.delivered(record)
			m.metrics.ObserveLogDrainDelivered(spec.AppID, string(spec.Kind))
			at := time.Now().UTC()
			m.metrics.SetLogDrainLastSuccess(spec.AppID, string(spec.Kind), at)
			m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
				health.DeliveredTotal++
				health.LastSuccessAt = at
				// A later 2xx clears a transient endpoint failure, but it
				// cannot repair records already lost to a full queue, source-ring
				// gap, or retry exhaustion. Keep those durable loss signals
				// degraded.
				if health.Active && health.DroppedTotal == 0 && health.GapsTotal == 0 && health.DeadLetterTotal == 0 {
					health.Status = appLogDrainHealthHealthy
					health.LastError = ""
				}
			})
		},
		OnFailed: func(_ logdrain.Record, err error) {
			standardHealth.failed("delivery_failed", false)
			m.metrics.ObserveLogDrainFailed(spec.AppID, string(spec.Kind))
			at := time.Now().UTC()
			m.metrics.SetLogDrainLastFailure(spec.AppID, string(spec.Kind), at)
			m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
				health.FailedTotal++
				health.LastFailureAt = at
				if health.Active {
					health.Status = appLogDrainHealthDegraded
				}
				health.LastError = appLogDrainErrorSummary(err)
			})
			m.log.Warn("customer log drain delivery failed",
				slog.String("drain_id", spec.ID),
				slog.String("app_id", spec.AppID),
				slog.String("kind", string(spec.Kind)),
				slog.String("err", appLogDrainErrorSummary(err)),
			)
		},
		OnQueueDepth: func(depth, capacity int) {
			m.metrics.SetLogDrainQueue(spec.AppID, string(spec.Kind), depth, capacity)
			m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
				health.QueueDepth = depth
				health.QueueCapacity = capacity
			})
		},
		OnRetry: func(_ logdrain.Record, _ int) {
			standardHealth.failed("retrying", false)
			m.metrics.ObserveLogDrainRetry(spec.AppID, string(spec.Kind))
			m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
				health.RetriesTotal++
				// A record can now retry for minutes; health must not read
				// healthy while delivery is stalled behind it.
				if health.Active {
					health.Status = appLogDrainHealthDegraded
				}
				health.LastError = "endpoint unavailable; retrying delivery"
			})
		},
		OnDeliveredLatency: func(_ logdrain.Record, latency time.Duration) {
			m.metrics.ObserveLogDrainDeliveryLatency(spec.AppID, string(spec.Kind), latency)
			m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
				health.DeliveryLatencyNanosTotal += latency.Nanoseconds()
				health.DeliveryLatencySamples++
			})
		},
		OnDurableQueue: func(stats logdrain.QueueStats) {
			if stats.DeadLetterTotal > 0 {
				standardHealth.failed("records_lost", true)
			}
			m.metrics.SetLogDrainDurableQueue(spec.AppID, string(spec.Kind), stats.PendingRecords, stats.PendingBytes, stats.CapacityBytes, stats.DeadLetterTotal, stats.OldestPendingAt)
			m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
				health.PendingRecords = stats.PendingRecords
				health.PendingBytes = stats.PendingBytes
				health.PendingBytesCapacity = stats.CapacityBytes
				health.DeadLetterTotal = stats.DeadLetterTotal
				health.OldestPendingAt = stats.OldestPendingAt
				if health.Active && stats.DeadLetterTotal > 0 {
					health.Status = appLogDrainHealthDegraded
				}
			})
		},
		OnDeadLetter: func(_ logdrain.Record, _ error) {
			standardHealth.failed("records_lost", true)
			m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
				if health.Active {
					health.Status = appLogDrainHealthDegraded
				}
			})
		},
		OnQueueStorageError: func(err error) {
			standardHealth.failed("queue_fault", false)
			m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
				if health.Active {
					health.Status = appLogDrainHealthDegraded
				}
				health.LastError = appLogDrainErrorSummary(err)
			})
			m.log.Warn("customer log drain durable queue failure",
				slog.String("drain_id", spec.ID), slog.String("app_id", spec.AppID),
				slog.String("err", appLogDrainErrorSummary(err)))
		},
	})
	if err != nil {
		durableQueue.Release()
		return nil, err
	}
	m.metrics.InitializeLogDrain(spec.AppID, string(spec.Kind))
	workerCtx, cancel := context.WithCancel(parent)
	worker := &appLogDrainWorker{spec: spec, cancel: cancel, standardObserver: standardObserver, standardHealth: standardHealth, queue: durableQueue}
	m.setActiveLocked(spec, 1)
	m.runLogDrainWorker(workerCtx, worker, sender)
	return worker, nil
}

func (m *appLogDrainManager) streamWorker(ctx context.Context, spec state.AppLogDrain, sender *logdrain.Sender, standardHealth *appLogDrainStandardHealthObserver) {
	lastSeq := sender.LastSequences()
	// A node with no delivery cursors for this drain (it just took the drain
	// over from another node) resumes shortly before the drain's last
	// delivery instead of replaying every instance's whole retained ring,
	// which sent each line again (Observe audit 2026-11-21, finding 13). The
	// previous owner flushes what it had spooled.
	since := spec.CreatedAt
	if len(lastSeq) == 0 {
		if resume := m.drainResumeAfter(spec.ID); resume.After(since) {
			since = resume
		}
	}
	provenanceCache := make(map[string]appLogDrainProvenance)
	backoff := time.Second
	streamEstablished := false
	// refused is set when the durable queue refused a record: the next
	// stream would replay into the same full queue, so keep backing off
	// instead of reconnecting every second.
	refused := false
	for {
		if ctx.Err() != nil {
			return
		}
		streamer, err := m.resolver.ScheddForApp(ctx, spec.AppID)
		if err == nil && streamer == nil {
			err = errors.New("log stream resolver returned nil streamer")
		}
		if err == nil {
			// Replay each instance's retained ring (seq 1) and skip what the
			// durable cursor already delivered. Cursor 0 meant "new lines
			// only", so every reconnect (gateway restart, drain edit, schedd
			// restart, stream error) silently lost the lines written while
			// the drain was detached. Lines older than the drain are not
			// forwarded.
			stream, streamErr := streamer.StreamAppLogs(ctx, spec.AppID, 1, since, true, "", "", "")
			if streamErr == nil {
				if streamEstablished {
					m.metrics.ObserveLogDrainStreamReconnect(spec.AppID, string(spec.Kind))
					m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) { health.StreamReconnectsTotal++ })
				}
				streamEstablished = true
				if !refused {
					backoff = time.Second
				}
				for {
					frame, recvErr := stream.Recv()
					if ctx.Err() != nil {
						return
					}
					if recvErr != nil {
						standardHealth.failed("stream_unavailable", false)
						if errors.Is(recvErr, io.EOF) || ctx.Err() == nil {
							m.log.DebugContext(ctx, "customer log drain stream ended", slog.String("drain_id", spec.ID), slog.String("app_id", spec.AppID), slog.String("err", recvErr.Error()))
						}
						break
					}
					if frame.IsGap {
						standardHealth.failed("source_gap", true)
						m.observeLogDrainGap(spec)
						continue
					}
					if frame.InstanceID == "" || frame.Seq <= lastSeq[frame.InstanceID] {
						continue
					}
					if last := lastSeq[frame.InstanceID]; last > 0 && frame.Seq > last+1 {
						// The ring evicted lines this drain never delivered.
						m.observeLogDrainGap(spec)
					}
					provenance := m.provenanceForFrame(ctx, frame, provenanceCache)
					deploymentID := frame.DeploymentID
					if deploymentID == "" {
						deploymentID = provenance.DeploymentID
					}
					if !sender.Enqueue(logdrain.Record{
						AppID: spec.AppID, AccountID: spec.AccountID, TenantID: spec.AccountID,
						DeploymentID: deploymentID, InstanceID: frame.InstanceID,
						NodeID: provenance.NodeID, Region: provenance.Region,
						CommitSHA: provenance.CommitSHA, DeploymentTag: provenance.DeploymentTag,
						DeploymentCreatedAt: provenance.DeploymentCreatedAt, ImageDigest: provenance.ImageDigest,
						Environment: provenance.Environment,
						Sequence:    uint64(frame.Seq), Stream: frame.Stream, Level: frame.Level, Line: frame.Line, WrittenAt: frame.WrittenAt,
					}) {
						// Keep the source cursor unchanged and reconnect rather than
						// consuming later frames. A later stream replays this record
						// from the ring once capacity or the filesystem has recovered.
						refused = true
						break
					}
					refused = false
					lastSeq[frame.InstanceID] = frame.Seq
				}
			} else {
				err = streamErr
			}
		}
		if err != nil && ctx.Err() == nil {
			standardHealth.failed("stream_unavailable", false)
			m.log.WarnContext(ctx, "customer log drain stream unavailable", slog.String("drain_id", spec.ID), slog.String("app_id", spec.AppID), slog.String("err", err.Error()))
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// observeLogDrainGap records lines the drain could not deliver because the
// source no longer had them.
func (m *appLogDrainManager) observeLogDrainGap(spec state.AppLogDrain) {
	m.metrics.IncLogDrainGap(spec.AppID, string(spec.Kind))
	m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
		health.GapsTotal++
		if health.Active {
			health.Status = appLogDrainHealthDegraded
		}
		health.LastError = "source log gap observed"
	})
}

// provenanceForFrame resolves immutable deployment identity once per instance
// and reuses it for the lifetime of one drain worker. Runtime log frames are
// instance-scoped rather than request-scoped, so request and trace IDs remain
// optional Record fields for sources that can provide them; they are not
// fabricated here.
func (m *appLogDrainManager) provenanceForFrame(ctx context.Context, frame scheddgrpc.LogFrame, cache map[string]appLogDrainProvenance) appLogDrainProvenance {
	if frame.InstanceID == "" {
		return appLogDrainProvenance{DeploymentID: frame.DeploymentID}
	}
	if cached, ok := cache[frame.InstanceID]; ok {
		if frame.DeploymentID == "" || cached.DeploymentID == "" || cached.DeploymentID == frame.DeploymentID {
			if cached.DeploymentID == "" {
				cached.DeploymentID = frame.DeploymentID
			}
			return cached
		}
	}
	resolved := appLogDrainProvenance{DeploymentID: frame.DeploymentID}
	if lookup, ok := m.store.(appLogDrainInstanceLookupStore); ok {
		if instance, err := lookup.InstanceByID(ctx, frame.InstanceID); err == nil {
			resolved.NodeID = instance.NodeID
			if resolved.DeploymentID == "" {
				resolved.DeploymentID = instance.DeploymentID
			}
		}
	}
	if resolved.DeploymentID != "" {
		if lookup, ok := m.store.(appLogDrainDeploymentLookupStore); ok {
			if deployment, err := lookup.DeploymentByID(ctx, resolved.DeploymentID); err == nil {
				resolved.CommitSHA = deployment.CommitSHA
				resolved.DeploymentTag = deployment.Tag
				resolved.ImageDigest = deployment.ImageDigest
				resolved.Environment = deployment.Scope
				if !deployment.CreatedAt.IsZero() {
					resolved.DeploymentCreatedAt = deployment.CreatedAt.UTC().Format(time.RFC3339Nano)
				}
			}
		}
	}
	if resolved.NodeID != "" {
		if lookup, ok := m.store.(appLogDrainNodeLookupStore); ok {
			if node, err := lookup.ComputeNodeByID(ctx, resolved.NodeID); err == nil && node.Region != nil {
				resolved.Region = *node.Region
			}
		}
	}
	cache[frame.InstanceID] = resolved
	return resolved
}

// drainServiceName is the app slug for datadog drains (the service tag) and
// otlp drains (the service.name resource attribute); http_json does not use
// it. A failed lookup falls back to the app ID so logs still arrive.
func (m *appLogDrainManager) drainServiceName(ctx context.Context, spec state.AppLogDrain) string {
	if spec.Kind != state.AppLogDrainKindDatadog && spec.Kind != state.AppLogDrainKindOTLP {
		return ""
	}
	if lookup, ok := m.store.(appLogDrainAppLookupStore); ok {
		if app, err := lookup.AppByID(ctx, spec.AppID); err == nil && app.Slug != "" {
			return app.Slug
		}
	}
	return spec.AppID
}

func (m *appLogDrainManager) stopAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, worker := range m.workers {
		m.retireLogDrainWorkerLocked(worker)
		delete(m.workers, id)
	}
}

func (m *appLogDrainManager) setActiveLocked(spec state.AppLogDrain, delta int) {
	key := spec.AppID + "\x00" + string(spec.Kind)
	m.active[key] += delta
	if m.active[key] <= 0 {
		delete(m.active, key)
	}
	m.metrics.SetLogDrainActive(spec.AppID, string(spec.Kind), m.active[key] > 0)
	active := m.active[key] > 0
	m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
		health.Active = active
		if !active {
			health.Status = appLogDrainHealthInactive
		}
	})
}

func (m *appLogDrainManager) ensureHealth(ctx context.Context, spec state.AppLogDrain) {
	var loaded state.AppLogDrainHealth
	loadedOK := false
	if lookup, ok := m.store.(appLogDrainHealthLookupStore); ok {
		var err error
		loaded, err = lookup.AppLogDrainHealthByDrainID(ctx, spec.ID)
		loadedOK = err == nil
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			m.log.WarnContext(ctx, "load app log drain health", slog.String("drain_id", spec.ID), slog.String("err", err.Error()))
		}
	}
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	health, ok := m.health[spec.ID]
	if !ok && loadedOK {
		health = loaded
		ok = true
	}
	if !ok {
		health = state.AppLogDrainHealth{DrainID: spec.ID, Status: appLogDrainHealthUnknown}
	}
	health.Active = true
	if health.Status == appLogDrainHealthInactive {
		health.Status = appLogDrainHealthUnknown
	}
	health.UpdatedAt = time.Now().UTC()
	m.health[spec.ID] = health
}

func (m *appLogDrainManager) markHealthStartFailure(spec state.AppLogDrain, err error) {
	m.updateHealth(spec.ID, func(health *state.AppLogDrainHealth) {
		health.Active = false
		health.Status = appLogDrainHealthDegraded
		health.LastError = appLogDrainErrorSummary(err)
	})
}

func (m *appLogDrainManager) updateHealth(drainID string, update func(*state.AppLogDrainHealth)) {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	if _, handing := m.handingOff[drainID]; handing {
		return
	}
	health := m.health[drainID]
	if health.DrainID == "" {
		health.DrainID = drainID
		health.Status = appLogDrainHealthUnknown
	}
	update(&health)
	health.UpdatedAt = time.Now().UTC()
	m.health[drainID] = health
}

func (m *appLogDrainManager) flushHealth(ctx context.Context) {
	m.flushStandardLogDeliveries(ctx)
	m.flushStandardLogInventories(ctx)
	m.flushStandardLogHealth(ctx)
	store, ok := m.store.(appLogDrainHealthStore)
	if !ok {
		return
	}
	m.healthMu.Lock()
	snapshots := make([]state.AppLogDrainHealth, 0, len(m.health))
	for _, health := range m.health {
		snapshots = append(snapshots, health)
	}
	m.healthMu.Unlock()
	for _, health := range snapshots {
		if err := store.UpsertAppLogDrainHealth(ctx, health); err != nil {
			if lookup, ok := m.store.(appLogDrainLookupStore); ok {
				_, lookupErr := lookup.AppLogDrainByID(ctx, health.DrainID)
				if errors.Is(lookupErr, state.ErrNotFound) {
					m.forgetHealth(health.DrainID)
					continue
				}
			}
			m.log.WarnContext(ctx, "persist app log drain health", slog.String("drain_id", health.DrainID), slog.String("err", err.Error()))
		}
	}
	if pruner, ok := m.store.(appLogDrainAnalyticsPruner); ok {
		now := time.Now().UTC()
		m.healthMu.Lock()
		shouldPrune := m.lastAnalyticsPrune.IsZero() || now.Sub(m.lastAnalyticsPrune) >= appLogDrainAnalyticsPruneInterval
		if shouldPrune {
			m.lastAnalyticsPrune = now
		}
		m.healthMu.Unlock()
		if shouldPrune {
			if err := pruner.PruneAppLogDrainDeliveryAnalytics(ctx, now.Add(-appLogDrainAnalyticsRetention)); err != nil {
				m.log.WarnContext(ctx, "prune app log drain analytics", slog.String("err", err.Error()))
			}
		}
	}
}

func (m *appLogDrainManager) forgetHealth(drainID string) {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	delete(m.health, drainID)
}

func appLogDrainErrorSummary(err error) string {
	if err == nil {
		return "delivery failed"
	}
	message := err.Error()
	switch {
	case strings.Contains(message, "endpoint returned status"):
		return "endpoint returned an unsuccessful HTTP status"
	case strings.Contains(message, "post:"):
		return "endpoint request failed"
	case strings.Contains(message, "build request"):
		return "endpoint request could not be built"
	default:
		return "delivery failed"
	}
}

func sameAppLogDrainSpec(a, b state.AppLogDrain) bool {
	return a.ID == b.ID && a.AppID == b.AppID && a.AccountID == b.AccountID && a.Kind == b.Kind && a.TargetURL == b.TargetURL && a.Enabled == b.Enabled && bytes.Equal(a.AuthHeaderSealed, b.AuthHeaderSealed) && sameAppLogDrainStandardBinding(a.StandardBinding, b.StandardBinding)
}

// newAppLogDrainHTTPClient builds the client that posts customer logs to a
// customer-supplied URL from the node itself. apid only checks the URL's
// addresses when the drain is saved (and accepts a host that does not resolve
// yet), so the dial-time guard is the load-bearing SSRF check here, exactly
// as for app webhooks, alert webhooks and realtime callbacks: without it a
// drain host re-pointed at 127.0.0.1 or 169.254.169.254, or a 30x redirect
// there, reached node-local services and the cloud metadata server — with
// the drain's customer-chosen auth header attached. Redirects are not
// followed; a drain endpoint must answer at its configured URL.
func newAppLogDrainHTTPClient() *http.Client {
	client := oci.NewEgressHTTPClient()
	// Dev/test-only escape hatch, gated on FAAS_EGRESS_ALLOW_LOOPBACK=1.
	if loopback := oci.NewEgressHTTPClientAllowLoopback(); loopback != nil {
		client = loopback
	}
	client.Timeout = appLogDrainRequestTimeout
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client
}

// newAppLogDrainUnsealer opens drain authentication headers with the edge
// readers (edgeReaders); nil leaves drains with a header undeliverable.
func newAppLogDrainUnsealer(identities []*agekey.Identity) func([]byte) (string, error) {
	if len(identities) == 0 {
		return nil
	}
	return func(sealed []byte) (string, error) {
		namespace, plaintext, err := secretbox.OpenBytesMulti(identities, sealed)
		if err != nil {
			return "", err
		}
		if namespace != appLogDrainSecretSealLabel {
			return "", errors.New("sealed log drain credential namespace mismatch")
		}
		if len(plaintext) > 4096 {
			return "", errors.New("sealed log drain credential exceeds size limit")
		}
		return string(plaintext), nil
	}
}

// appLogDrainHandoffOverlap is how far before the drain's last delivery a new
// owner resumes, so lines in flight at the handover are sent at least once.
const appLogDrainHandoffOverlap = 30 * time.Second

// appLogDrainHandoffFlush bounds how long a node keeps delivering a moved
// drain's spool; what is left after it stays on disk until the orphan sweep.
const appLogDrainHandoffFlush = 2 * time.Minute

// drainResumeAfter is when a drain new to this node resumes its source
// stream: appLogDrainHandoffOverlap before its last successful delivery, or
// zero when it never delivered.
func (m *appLogDrainManager) drainResumeAfter(drainID string) time.Time {
	m.healthMu.Lock()
	defer m.healthMu.Unlock()
	last := m.health[drainID].LastSuccessAt
	if last.IsZero() {
		return time.Time{}
	}
	return last.Add(-appLogDrainHandoffOverlap)
}

// handOffLogDrainWorkerLocked stops a moved drain's source stream and keeps
// its sender delivering the spooled records until the queue is empty or
// appLogDrainHandoffFlush passes. Before, losing ownership cancelled the
// worker at once and the spooled lines were never sent. Its health stops
// being written: the new owner's row is authoritative. m.mu is held.
func (m *appLogDrainManager) handOffLogDrainWorkerLocked(ctx context.Context, w *appLogDrainWorker) {
	w.handingOff = true
	w.stopStream()
	m.setActiveLocked(w.spec, -1)
	m.healthMu.Lock()
	if m.handingOff == nil {
		m.handingOff = make(map[string]struct{})
	}
	m.handingOff[w.spec.ID] = struct{}{}
	delete(m.health, w.spec.ID)
	m.healthMu.Unlock()
	m.log.InfoContext(ctx, "app log drain moved to another node; flushing its spool",
		slog.String("drain_id", w.spec.ID), slog.String("app_id", w.spec.AppID))
	go func() {
		deadline := time.NewTimer(appLogDrainHandoffFlush)
		defer deadline.Stop()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
	wait:
		for w.queue != nil && w.queue.Stats().PendingRecords > 0 {
			select {
			case <-deadline.C:
				break wait
			case <-tick.C:
			case <-ctx.Done():
				break wait
			}
		}
		m.mu.Lock()
		w.stopping = true
		w.cancel()
		m.mu.Unlock()
		if w.done != nil {
			<-w.done
		}
		m.healthMu.Lock()
		delete(m.handingOff, w.spec.ID)
		delete(m.health, w.spec.ID)
		m.healthMu.Unlock()
	}()
}
