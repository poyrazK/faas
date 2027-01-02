package agentd

import (
	"errors"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Metrics is agentd's Prometheus surface for runs and deliveries
// (ADR-20261027090010 §12 additions). Labels are bounded: run states, start
// stages, gRPC codes, destinations, delivery states and attempt results.
// Nothing a guest reports becomes a label.
type Metrics struct {
	runs             *prometheus.CounterVec
	requeues         *prometheus.CounterVec
	restarts         *prometheus.CounterVec
	startSeconds     *prometheus.HistogramVec
	workspaceSeconds prometheus.Histogram
	runSeconds       prometheus.Histogram
	queueDepth       prometheus.Gauge
	queueOldest      prometheus.Gauge
	deliveries       *prometheus.CounterVec
	deliveryAttempts *prometheus.CounterVec
	attemptSeconds   *prometheus.HistogramVec
	memory           *prometheus.CounterVec
	sampleGap        prometheus.Histogram
	// sandboxBilled and sandboxPaused are a session VM's measured usage
	// (ADR-20261027090013 step 11).
	sandboxBilled prometheus.Counter
	sandboxPaused prometheus.Counter
	// deadlineCredit is approval-wait credit sent to vmmd
	// (ADR-20261027090016 amendment 3).
	deadlineCredit prometheus.Counter
	// handovers counts runs that changed agentd (ADR-20261225190100).
	handovers *prometheus.CounterVec
	// Persistent session pauses and resumes (ADR-20261122132055, Metrics).
	sandboxPause prometheus.Histogram
	// sandboxDeltaDepth is each pause capture's place in its memory delta
	// chain, 0 for a whole image (memory delta amendment).
	sandboxDeltaDepth  prometheus.Histogram
	sandboxResume      *prometheus.HistogramVec
	sandboxResumedCold *prometheus.CounterVec
	// Workspace volume backups taken while sessions run
	// (ADR-20261122132055 §4, Metrics).
	volumeBackupSeconds prometheus.Histogram
	volumeBackupBytes   prometheus.Histogram
	// Forks (ADR-20261122132055 §3, Metrics).
	forkSeconds *prometheus.HistogramVec
	// sandboxStart is a fresh sandbox session's start, by stage, source and
	// boot method (ADR-20261128180407 amendment 1).
	sandboxStart      *prometheus.HistogramVec
	forks             *prometheus.CounterVec
	volumeChunks      *prometheus.CounterVec
	volumeCollections *prometheus.CounterVec
	// browserChallenges counts CAPTCHAs a person was asked to solve, by
	// provider (ADR-20261202083459 §3).
	browserChallenges *prometheus.CounterVec
	// desktopHelp counts desktop help requests a person was asked about,
	// by reason (ADR-20261124075005 amendment 27 §1).
	desktopHelp *prometheus.CounterVec
	// browserHelp counts browser help requests a person was asked about, by
	// reason (ADR-20261202083459 amendment 1).
	browserHelp *prometheus.CounterVec
	// desktopRunActions counts the tool calls computer-use runs made, by
	// result (ADR-20261215080439 §4).
	desktopRunActions *prometheus.CounterVec
	// Checkpoints (ADR-20261209094558).
	checkpoints *prometheus.CounterVec
	// ADR-20261209094558 amendment 1: resumes refused, and paused writers
	// waiting for their owner to accept an older named volume version.
	resumeRefusals *prometheus.CounterVec
	sessionsBehind prometheus.Gauge
	// ADR-20261218142233 §8: how checkpoint starts found their capture.
	checkpointStarts *prometheus.CounterVec
	captureCopies    *prometheus.CounterVec
}

// Outcomes of sandbox_forks_total: a fork restored on its capture's node, or
// on another from the shared store, or cold-booted; refused on the
// capture's node (it then waits for the upload); or failed because its
// source ended before the capture.
const (
	forkNode     = "node"
	forkRemote   = "remote"
	forkCold     = "cold"
	forkRefused  = "refused_node"
	forkOrphaned = "orphaned"
	// checkpointStartWarm: a checkpoint start restored on a node that
	// lately started the same checkpoint, not the capture's (§8).
	checkpointStartWarm = "warm"
	// checkpointStartDiskOnly: a start asked for the checkpoint's disk
	// without its memory (§5), so it cold-boots on purpose.
	checkpointStartDiskOnly = "disk_only"
)

// forkCountBucket bounds sandbox_fork_seconds' label: how many forks one
// capture serves.
func forkCountBucket(n int) string {
	switch {
	case n <= 1:
		return "1"
	case n <= 4:
		return "2-4"
	default:
		return "5+"
	}
}

// Sources of sandbox_session_resume_seconds: the capture restored on its
// own node or another, or the session cold-booted without it.
const (
	resumeNode   = "node"
	resumeRemote = "remote"
	resumeCold   = "cold"
)

// Measures of agent_run_memory_gb_seconds_total (ADR-20261027090011).
const (
	measurePrivate         = "private"          // sampled private memory
	measureUnpausedPrivate = "unpaused_private" // the part while the VM ran
	measureBillable        = "billable"         // unpaused, at the floor and per-VM overhead
	measureConfigured      = "configured"       // ram_mb + 8 MB over the measured time, today's rule
)

// Start stages of agent_run_start_seconds.
const (
	stageQueue = "queue" // queued until a replica claims it
	stageInput = "input" // the checkout prepared on the input drive
	stagePlace = "place" // schedd's admission on the agent pool
	stageBoot  = "boot"  // vmmd's boot, as schedd reports it
)

// NewMetrics registers agentd's metrics on reg.
func NewMetrics(reg prometheus.Registerer) (*Metrics, error) {
	if reg == nil {
		return nil, errors.New("agentd: nil prometheus registerer")
	}
	m := &Metrics{
		runs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_runs_total",
			Help: "Agent runs this replica finished, by terminal state (succeeded, failed, timed_out, out_of_memory, cancelled).",
		}, []string{"outcome"}),
		restarts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_run_restarts_total",
			Help: "Agent runs started again after their machine was lost, by how it was lost (ADR-20261224110000).",
		}, []string{"reason"}),
		requeues: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_run_requeues_total",
			Help: "Claimed agent runs queued again before reaching a VM, by the gRPC code of the cause.",
		}, []string{"cause"}),
		startSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "agent_run_start_seconds",
			Help:    "Time an agent run spent in one start stage (queue, input, place, boot).",
			Buckets: []float64{.05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60, 120, 300, 900},
		}, []string{"stage"}),
		workspaceSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "agent_run_workspace_store_seconds",
			Help:    "Time agentd took to store one finished run's workspace. A conversation's reply does not wait for it, its next turn does.",
			Buckets: []float64{.05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60},
		}),
		runSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "agent_run_duration_seconds",
			Help:    "Time from an agent run's placement on the agent pool to its terminal state.",
			Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 600, 900, 1800, 3600},
		}),
		queueDepth: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "agent_run_queue_depth",
			Help: "Queued agent runs across every account, as this replica last read them.",
		}),
		queueOldest: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "agent_run_queue_oldest_seconds",
			Help: "How long the oldest queued agent run has waited, as this replica last read it; 0 when none is queued.",
		}),
		deliveries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_deliveries_total",
			Help: "Agent run deliveries that ended, by destination and final state.",
		}, []string{"destination", "outcome"}),
		deliveryAttempts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_delivery_attempts_total",
			Help: "Agent run delivery attempts, by destination and result (delivered, retry, rejected, unknown).",
		}, []string{"destination", "result"}),
		attemptSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "agent_delivery_attempt_seconds",
			Help:    "Duration of one agent run delivery attempt, by destination.",
			Buckets: []float64{.05, .1, .25, .5, 1, 2.5, 5, 10, 20, 40},
		}, []string{"destination"}),
		memory: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_run_memory_gb_seconds_total",
			Help: "Agent run VM memory vmmd measured, in GB-seconds, by measure: private, unpaused_private, billable (the ADR-20261027090011 rule) or configured (ram_mb + 8 MB). Not billed.",
		}, []string{"measure"}),
		sampleGap: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "agent_run_sample_gap_ratio",
			Help:    "Share of an agent run's memory samples vmmd could not read (ADR-20261027090011).",
			Buckets: []float64{0, .01, .05, .1, .2, .5, 1},
		}),
		sandboxBilled: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "sandbox_session_billed_gb_seconds_total",
			Help: "Sandbox session VM memory vmmd measured under the ADR-20261027090011 rule, in GB-seconds: unpaused, unfrozen seconds at max(private, the floor) + 8 MB. Not billed yet.",
		}),
		sandboxPaused: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "sandbox_session_paused_seconds_total",
			Help: "Seconds sandbox session VMs spent quiet-paused or frozen, which are not billed (ADR-20261027090013 §5).",
		}),
		handovers: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "agent_run_handovers_total",
			Help: "Agent runs a stopping agentd left for the next one, by result: left, adopted, or lost.",
		}, []string{"result"}),
		deadlineCredit: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "agent_run_deadline_credit_seconds_total",
			Help: "Seconds agent run deadlines grew by while a person decided an approval (ADR-20261027090016 amendment 3).",
		}),
		sandboxPause: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "sandbox_session_pause_seconds",
			Help:    "Time vmmd took to capture a persistent sandbox session and end its VM (ADR-20261122132055 §2).",
			Buckets: []float64{.25, .5, 1, 2, 5, 10, 30, 60, 120},
		}),
		sandboxDeltaDepth: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "sandbox_capture_delta_depth",
			Help:    "Place of each persistent sandbox pause capture in its memory delta chain, 0 for a whole image (ADR-20261122132055 memory delta amendment).",
			Buckets: []float64{0, 1, 2, 3, 4, 5, 6, 7, 8},
		}),
		sandboxResume: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "sandbox_session_resume_seconds",
			Help:    "Time from a paused sandbox session's claim to its VM up, by source: node (its capture on its own node), remote (another node) or cold (no capture restored).",
			Buckets: []float64{.25, .5, 1, 2, 5, 10, 30, 60, 120},
		}, []string{"source"}),
		volumeBackupSeconds: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "sandbox_volume_backup_seconds",
			Help:    "Time vmmd took to back up a running persistent sandbox session's workspace volume (ADR-20261122132055 §4).",
			Buckets: []float64{.1, .25, .5, 1, 2, 5, 10, 30, 60, 120, 300},
		}),
		volumeBackupBytes: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "sandbox_volume_backup_bytes",
			Help:    "Compressed bytes one workspace volume backup added to the store: the chunks it had not held (ADR-20261122132055 §4).",
			Buckets: prometheus.ExponentialBuckets(4096, 4, 12),
		}),
		sandboxResumedCold: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sandbox_resumed_cold_total",
			Help: "Paused sandbox sessions that resumed by cold boot, losing their memory state, by reason: no_capture, restore_failed or older_volume_accepted (the owner accepted a named volume's older version, ADR-20261209094558 amendment 1) (ADR-20261122132055 §2).",
		}, []string{"reason"}),
	}
	m.forkSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "sandbox_fork_seconds",
		Help:    "Time from agentd asking for a running sandbox session's fork capture to vmmd recording it, by how many forks it serves (1, 2-4, 5+) (ADR-20261122132055 §3).",
		Buckets: []float64{.25, .5, 1, 2, 5, 10, 30, 60},
	}, []string{"count_bucket"})
	m.volumeChunks = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_volume_chunks_deleted_total",
		Help: "Stored sandbox volume chunks deleted because no backup names them (ADR-20261227150000 §3).",
	}, nil)
	m.volumeCollections = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_volume_chunk_collections_total",
		Help: "Collections of one account's unused sandbox volume chunks by outcome: ok or error (ADR-20261227150000 §3).",
	}, []string{"outcome"})
	m.forks = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_forks_total",
		Help: "Sandbox fork starts by outcome: node (restored on its capture's node), remote (from the shared store), cold (cold-booted), refused_node (refused on the capture's node, waits for the upload) or orphaned (its source ended before the capture) (ADR-20261122132055 §3).",
	}, []string{"outcome"})
	m.sandboxStart = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "sandbox_session_start_seconds",
		Help:    "Time a fresh sandbox session spent in one start stage (queue: create to claim; place: claim to placement; relay: placement to booted less vmm; vmm: vmmd's prepare and boot; total: create to ready), by source (preset, base, image, template, browser, fork, checkpoint) and method (restore, cold).",
		Buckets: []float64{.05, .1, .25, .35, .5, .75, 1, 1.5, 2, 3, 5, 10, 30, 60, 120},
	}, []string{"stage", "source", "method"})
	m.browserChallenges = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_browser_challenges_total",
		Help: "CAPTCHAs sandbox browser sessions reached that a person was asked to solve, by provider (at most one per session per notify interval). ADR-20261202083459.",
	}, []string{"provider"})
	m.desktopHelp = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_desktop_help_requests_total",
		Help: "Help requests sandbox desktop agents made that a person was asked about, by reason (at most one per session per notify interval). ADR-20261124075005 amendment 27.",
	}, []string{"reason"})
	m.browserHelp = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_browser_help_requests_total",
		Help: "Help requests sandbox browser agents made that a person was asked about, by reason (at most one per session per notify interval). ADR-20261202083459 amendment 1.",
	}, []string{"reason"})
	m.desktopRunActions = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_desktop_run_actions_total",
		Help: "Tool calls hosted computer-use runs made on sandbox desktops, by result: ok, error (the model was told why), not_executed (an earlier call in the turn failed) or help (the run waits for a person). ADR-20261215080439.",
	}, []string{"result"})
	for _, r := range []string{desktopRunOK, desktopRunErr, desktopRunNotRun, desktopRunHelp} {
		m.desktopRunActions.WithLabelValues(r)
	}
	for _, b := range []string{"1", "2-4", "5+"} {
		m.forkSeconds.WithLabelValues(b)
	}
	for _, o := range []string{forkNode, forkRemote, forkCold, forkRefused, forkOrphaned} {
		m.forks.WithLabelValues(o)
	}
	m.checkpoints = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_checkpoints_total",
		Help: "Sandbox checkpoints by outcome: captured (vmmd captured the source), refused (vmmd refused for good, e.g. session_env_set) or orphaned (the source ended or the checkpoint timed out) (ADR-20261209094558).",
	}, []string{"outcome"})
	for _, o := range []string{checkpointCaptured, checkpointRefusedOutcome, checkpointOrphaned} {
		m.checkpoints.WithLabelValues(o)
	}
	m.checkpointStarts = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_checkpoint_starts_total",
		Help: "Sessions started from a sandbox checkpoint by outcome: node (restored on the capture's node), warm (on a node that lately started the same checkpoint), remote (on another node, from the shared store), disk_only (booted from the disk alone, as asked) or cold (cold-booted because the memory did not restore) (ADR-20261218142233 §8).",
	}, []string{"outcome"})
	for _, o := range []string{forkNode, checkpointStartWarm, forkRemote, checkpointStartDiskOnly, forkCold} {
		m.checkpointStarts.WithLabelValues(o)
	}
	m.captureCopies = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_capture_copies_total",
		Help: "Nodes asked to copy a new tool version's capture ahead of its calls, by outcome: copied, held (it had the capture already) or failed (calls there read the shared store) (ADR-20261218142233 §8).",
	}, []string{"outcome"})
	for _, o := range []string{captureCopied, captureHeld, captureCopyFailed} {
		m.captureCopies.WithLabelValues(o)
	}
	m.resumeRefusals = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "sandbox_resume_refusals_total",
		Help: "Sandbox resumes agentd refused at the claim, leaving the session paused with the refusal as its outcome, by code (ADR-20261209094558 amendment 1). apid's refusals at the request are not counted here; sandbox_sessions_volume_behind counts the sessions waiting.",
	}, []string{"code"})
	m.resumeRefusals.WithLabelValues(api.CodeSandboxVolumeVersionBehind)
	m.sessionsBehind = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "sandbox_sessions_volume_behind",
		Help: "Paused sandbox sessions whose resume is refused until their owner accepts a named volume's older version: the pause stored no version and its node has not come back within SandboxPinnedResumeWaitSec (ADR-20261209094558 amendment 1).",
	})
	for _, source := range []string{resumeNode, resumeRemote, resumeCold} {
		m.sandboxResume.WithLabelValues(source)
	}
	for _, measure := range []string{measurePrivate, measureUnpausedPrivate, measureBillable, measureConfigured} {
		m.memory.WithLabelValues(measure)
	}
	for _, c := range []prometheus.Collector{m.runs, m.requeues, m.restarts, m.startSeconds, m.workspaceSeconds, m.runSeconds, m.queueDepth, m.queueOldest,
		m.deliveries, m.deliveryAttempts, m.attemptSeconds, m.memory, m.sampleGap, m.sandboxBilled, m.sandboxPaused, m.deadlineCredit, m.handovers,
		m.sandboxPause, m.sandboxDeltaDepth, m.sandboxResume, m.sandboxResumedCold, m.volumeBackupSeconds, m.volumeBackupBytes,
		m.forkSeconds, m.forks, m.volumeChunks, m.volumeCollections, m.sandboxStart, m.browserChallenges, m.desktopHelp, m.browserHelp, m.desktopRunActions, m.checkpoints, m.resumeRefusals, m.sessionsBehind, m.checkpointStarts, m.captureCopies} {
		if err := reg.Register(c); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// stage records the time a run spent in one start stage.
func (m *Metrics) stage(name string, took time.Duration) {
	if m == nil || took < 0 {
		return
	}
	m.startSeconds.WithLabelValues(name).Observe(took.Seconds())
}

// workspaceStored observes the storing of one run's workspace.
func (m *Metrics) workspaceStored(took time.Duration) {
	if m != nil {
		m.workspaceSeconds.Observe(took.Seconds())
	}
}

// finished counts a run that reached a terminal state.
func (m *Metrics) finished(state string) {
	if m == nil {
		return
	}
	switch state {
	case agentstore.StateSucceeded, agentstore.StateFailed, agentstore.StateTimedOut, agentstore.StateOutOfMemory, agentstore.StateCancelled:
		m.runs.WithLabelValues(state).Inc()
	}
}

// ran records how long a placed run took to reach its terminal state.
func (m *Metrics) ran(took time.Duration) {
	if m == nil {
		return
	}
	m.runSeconds.Observe(took.Seconds())
}

// used adds a run's measured memory, beside what configured-RAM billing
// would count for the same time.
func (m *Metrics) used(u agentstore.Usage, ramMB int) {
	if m == nil {
		return
	}
	const mbMillisPerGBSecond = 1024 * 1000
	m.memory.WithLabelValues(measurePrivate).Add(float64(u.PrivateMBMillis) / mbMillisPerGBSecond)
	m.memory.WithLabelValues(measureUnpausedPrivate).Add(float64(u.UnpausedPrivateMBMillis) / mbMillisPerGBSecond)
	m.memory.WithLabelValues(measureBillable).Add(float64(u.BillableMBMillis) / mbMillisPerGBSecond)
	if ramMB > 0 {
		m.memory.WithLabelValues(measureConfigured).Add(float64(int64(ramMB+api.PerVMOverheadMB)*u.MeasuredMillis) / mbMillisPerGBSecond)
	}
	if u.ExpectedSamples > 0 {
		m.sampleGap.Observe(1 - float64(u.Samples)/float64(u.ExpectedSamples))
	}
}

// requeued counts a claimed run that went back to the queue.
func (m *Metrics) requeued(cause string) {
	if m == nil {
		return
	}
	m.requeues.WithLabelValues(cause).Inc()
}

// restarted counts running runs that started again after their machine was
// lost, by how it was lost.
func (m *Metrics) restarted(reason string, n int64) {
	if m == nil || n < 1 {
		return
	}
	m.restarts.WithLabelValues(reason).Add(float64(n))
}

// queue records the queue's depth and the oldest queued run's wait.
func (m *Metrics) queue(depth int, oldest time.Duration) {
	if m == nil {
		return
	}
	m.queueDepth.Set(float64(depth))
	m.queueOldest.Set(oldest.Seconds())
}

// attempted records one delivery attempt and, when it ended the delivery,
// its final state.
func (m *Metrics) attempted(destination string, result agentstore.DeliveryResult, state string, took time.Duration) {
	if m == nil {
		return
	}
	m.deliveryAttempts.WithLabelValues(destination, attemptResult(result.Outcome)).Inc()
	m.attemptSeconds.WithLabelValues(destination).Observe(took.Seconds())
	m.ended(agentstore.DeliveryEnd{Destination: destination, State: state})
}

// ended counts a delivery that reached a final state.
func (m *Metrics) ended(e agentstore.DeliveryEnd) {
	if m == nil {
		return
	}
	switch e.State {
	case api.AgentDeliveryDelivered, api.AgentDeliveryFailed, api.AgentDeliveryOutcomeUnknown, api.AgentDeliverySuperseded, api.AgentDeliveryCancelled:
		m.deliveries.WithLabelValues(e.Destination, e.State).Inc()
	}
}

func attemptResult(o agentstore.DeliveryOutcome) string {
	switch o {
	case agentstore.DeliveryDelivered:
		return "delivered"
	case agentstore.DeliveryRetry:
		return "retry"
	case agentstore.DeliveryRejected:
		return "rejected"
	default:
		return "unknown"
	}
}

// sandboxUsed counts a session's growth from one cumulative usage record to
// the next.
func (m *Metrics) sandboxUsed(prev, next agentstore.SandboxUsage) {
	if m == nil {
		return
	}
	if d := next.BillableMBMillis - prev.BillableMBMillis; d > 0 {
		m.sandboxBilled.Add(float64(d) / 1024 / 1000)
	}
	if d := next.PausedMillis - prev.PausedMillis; d > 0 {
		m.sandboxPaused.Add(float64(d) / 1000)
	}
}

// sandboxPausedIn records one pause's capture time.
func (m *Metrics) sandboxPausedIn(took time.Duration) {
	if m == nil || took < 0 {
		return
	}
	m.sandboxPause.Observe(took.Seconds())
}

// sandboxCaptureDepth records a pause capture's memory delta chain depth.
func (m *Metrics) sandboxCaptureDepth(depth int) {
	if m == nil {
		return
	}
	m.sandboxDeltaDepth.Observe(float64(depth))
}

// volumeBackedUp records one backup of a running session's volume.
func (m *Metrics) volumeBackedUp(took time.Duration, uploaded int64) {
	if m == nil {
		return
	}
	m.volumeBackupSeconds.Observe(took.Seconds())
	m.volumeBackupBytes.Observe(float64(uploaded))
}

// coldOlderVolumeAccepted is the sandbox_resumed_cold_total reason of a
// resume that dropped its capture because the owner accepted a named
// volume's older version.
const coldOlderVolumeAccepted = "older_volume_accepted"

// coldFilesystemPause is the reason of a resume from a filesystem pause,
// which boots cold as asked (ADR-20261224185300).
const coldFilesystemPause = "filesystem_pause"

// resumeRefused counts one resume agentd refused at the claim.
func (m *Metrics) resumeRefused(code string) {
	if m == nil {
		return
	}
	m.resumeRefusals.WithLabelValues(code).Inc()
}

// volumeChunksCollected records one account's chunk collection.
func (m *Metrics) volumeChunksCollected(deleted int, err error) {
	if m == nil {
		return
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	m.volumeCollections.WithLabelValues(outcome).Inc()
	m.volumeChunks.WithLabelValues().Add(float64(deleted))
}

// volumeBehind sets how many paused writers wait for an owner's acceptance.
func (m *Metrics) volumeBehind(n int64) {
	if m == nil {
		return
	}
	m.sessionsBehind.Set(float64(n))
}

// sandboxResumed records one resume by its source, and why a cold one was.
func (m *Metrics) sandboxResumed(source, coldReason string, took time.Duration) {
	if m == nil {
		return
	}
	if took >= 0 {
		m.sandboxResume.WithLabelValues(source).Observe(took.Seconds())
	}
	if source == resumeCold {
		m.sandboxResumedCold.WithLabelValues(coldReason).Inc()
	}
}

// Stages of sandbox_session_start_seconds.
const (
	sandboxStageQueue = "queue"
	sandboxStagePlace = "place"
	sandboxStageRelay = "relay"
	sandboxStageVMM   = "vmm"
	sandboxStageTotal = "total"
)

// sandboxStartTimes are one fresh session's start instants; vmm is the
// boot time vmmd reported.
type sandboxStartTimes struct {
	created, claimed, placed, booted time.Time
	vmm                              time.Duration
}

// sandboxStarted records a fresh session's start stages. A stage whose
// instants are missing or out of order (clock skew between apid's row and
// this replica) is skipped rather than recorded negative.
func (m *Metrics) sandboxStarted(source, method string, t sandboxStartTimes) {
	if m == nil {
		return
	}
	observe := func(stage string, d time.Duration) {
		if d >= 0 {
			m.sandboxStart.WithLabelValues(stage, source, method).Observe(d.Seconds())
		}
	}
	if !t.created.IsZero() {
		observe(sandboxStageQueue, t.claimed.Sub(t.created))
		observe(sandboxStageTotal, t.booted.Sub(t.created))
	}
	if !t.placed.IsZero() {
		observe(sandboxStagePlace, t.placed.Sub(t.claimed))
		observe(sandboxStageRelay, max(t.booted.Sub(t.placed)-t.vmm, 0))
	}
	observe(sandboxStageVMM, t.vmm)
}

// sandboxForked records one fork capture serving forks.
func (m *Metrics) sandboxForked(forks int, took time.Duration) {
	if m == nil || took < 0 {
		return
	}
	m.forkSeconds.WithLabelValues(forkCountBucket(forks)).Observe(took.Seconds())
}

// checkpointStarted counts one checkpoint start with outcome.
func (m *Metrics) checkpointStarted(outcome string) {
	if m == nil {
		return
	}
	m.checkpointStarts.WithLabelValues(outcome).Inc()
}

// captureCopy counts n nodes' answers to a capture copy.
func (m *Metrics) captureCopy(outcome string, n int) {
	if m == nil || n <= 0 {
		return
	}
	m.captureCopies.WithLabelValues(outcome).Add(float64(n))
}

// forkOutcome counts n fork starts with outcome.
func (m *Metrics) forkOutcome(outcome string, n int) {
	if m == nil || n <= 0 {
		return
	}
	m.forks.WithLabelValues(outcome).Add(float64(n))
}

func (m *Metrics) checkpointSaved(outcome string, n int) {
	if m == nil || n <= 0 {
		return
	}
	m.checkpoints.WithLabelValues(outcome).Add(float64(n))
}

// Results of agent_run_handovers_total.
const (
	handoverLeft    = "left"
	handoverAdopted = "adopted"
	handoverLost    = "lost"
)

func (m *Metrics) handover(result string) {
	if m == nil {
		return
	}
	m.handovers.WithLabelValues(result).Inc()
}

func (m *Metrics) creditGranted(d time.Duration) {
	if m == nil {
		return
	}
	m.deadlineCredit.Add(d.Seconds())
}
