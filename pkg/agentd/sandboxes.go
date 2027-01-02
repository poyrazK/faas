package agentd

// Sandbox sessions (ADR-20261027090013 §1, §5). A replica claims a queued
// session under a lease and holds one schedd RunSandbox stream for the
// session's life: schedd keeps the reservation and vmmd the VM as long as
// the stream lasts. The replica owns the session's state and its timers:
// it freezes the VM after SandboxIdleFreezeSec without calls, and ends the
// session after its idle timeout, at its end, or on a close request. vmmd
// reports calls on the stream; their time reaches the database only with
// each lease renewal.
//
// A persistent session (ADR-20261122132055) pauses instead of ending at its
// idle and run limits, or when apid asks: the replica sends pause, vmmd
// captures the VM and ends it, and the session is paused with no lease. A
// resume request makes it claimable again; the claim restores its capture,
// preferring the node that holds it.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// SandboxStore is the sandbox_sessions surface agentd writes;
// *agentstore.Store implements it.
type SandboxStore interface {
	ClaimSandbox(ctx context.Context, owner, token string, ttl time.Duration, maxLive func(plan string) int) (agentstore.SandboxClaim, bool, error)
	ClaimDetachedSandbox(ctx context.Context, owner, token string, ttl, grace time.Duration) (agentstore.SandboxClaim, bool, error)
	MarkSandboxPlaced(ctx context.Context, id, token, nodeID, instanceID string) error
	MarkSandboxReady(ctx context.Context, id, token, nodeID, instanceID string) error
	RenewSandbox(ctx context.Context, id, token string, ttl time.Duration, lastActivity time.Time) (agentstore.SandboxLease, error)
	SetSandboxFrozen(ctx context.Context, id, token string, frozen bool) error
	RequeueSandbox(ctx context.Context, id, token string) error
	// SandboxPrivateDomains are the names a session may call
	// (ADR-20261223130000 §2).
	SandboxPrivateDomains(ctx context.Context, id string) ([]string, error)
	FinishSandbox(ctx context.Context, id, token, state, code, message string) error
	PauseLostSandbox(ctx context.Context, id, token string, retention time.Duration) (bool, error)
	ExpireSandboxLeases(ctx context.Context) (requeued, failed, expired int64, err error)
	// CloseEndedRunSandboxSessions ends the sessions agent runs opened
	// through the capability gateway once their run is over
	// (ADR-20261027090016 amendment 4).
	CloseEndedRunSandboxSessions(ctx context.Context) (closed, asked int64, err error)
	ReserveSandboxSnapshot(ctx context.Context, r agentstore.SnapshotReservation) (agentstore.SandboxSnapshot, error)
	CompleteReservedSandboxSnapshot(ctx context.Context, id, key string, bytes int64, sha256 string, unpackedBytes *int64) error
	DeleteReservedSandboxSnapshot(ctx context.Context, id, key string) error
	SweepableSandboxSnapshots(ctx context.Context, pendingTTL time.Duration, limit int) ([]agentstore.SweepableSandboxSnapshot, error)
	RecordSandboxUsage(ctx context.Context, id, token string, u agentstore.SandboxUsage) (bool, error)
	RecordSandboxTelemetry(ctx context.Context, id, token string, r agentstore.SandboxReading) (int, error)
	RecordSandboxTaskResult(ctx context.Context, id, token string, exitCode int, output []byte) error
	RecordSandboxDomains(ctx context.Context, id, token string, plan api.Plan, entries []agentstore.SandboxDomain) (int, error)
	// The traffic log (ADR-20261228185458 §4).
	RecordSandboxTraffic(ctx context.Context, id, token string, plan api.Plan, r agentstore.SandboxTrafficReport, now time.Time) error
	PruneSandboxTraffic(ctx context.Context, limit int) (int64, error)
	// WarnSandboxExpiring publishes sandbox.expiring once per end
	// (ADR-20261224200000 §2).
	WarnSandboxExpiring(ctx context.Context, id, token, reason string, at time.Time) error
	// Persistent sessions (ADR-20261122132055).
	BeginSandboxPause(ctx context.Context, id, token string, moving bool) error
	CancelSandboxPause(ctx context.Context, id, token string, frozen bool) error
	ReturnSandboxResume(ctx context.Context, id, token string, retry bool, after time.Duration, refused *agentstore.SandboxRefusal) error
	TouchSandboxCaptures(ctx context.Context, ids []string) error
	RecordAbandonedSandboxCapture(ctx context.Context, sessionID string, c agentstore.SandboxCapture) error
	MarkSandboxPaused(ctx context.Context, id, token string, c agentstore.SandboxCapture, retention time.Duration, resume bool) error
	MarkSandboxResumed(ctx context.Context, id, token, nodeID, instanceID string, cold bool, run time.Duration) error
	ConsumedSandboxCaptures(ctx context.Context, limit int) ([]agentstore.SandboxCapture, error)
	NodeOnlySandboxCaptures(ctx context.Context, limit int) ([]agentstore.SandboxCapture, error)
	MarkSandboxCaptureRemote(ctx context.Context, sessionID, captureID string) error
	DeleteSandboxCapture(ctx context.Context, id string) error
	// Workspace volumes (ADR-20261122132055 §4).
	MarkSandboxVolumeNode(ctx context.Context, id, token, nodeID string, sizeGB int) (string, error)
	RecordSandboxVolumeBackup(ctx context.Context, id, token string, b agentstore.SandboxVolumeBackup) (bool, error)
	MarkSandboxVolumeBackupStored(ctx context.Context, backupID string) error
	SupersededSandboxVolumeBackups(ctx context.Context, limit int, uploadWindow time.Duration) ([]agentstore.SandboxVolumeRef, error)
	EndedSandboxVolumes(ctx context.Context, limit int) ([]agentstore.SandboxVolumeRef, error)
	SandboxVolumeBackupIDs(ctx context.Context, sessionID string) ([]string, error)
	MarkSandboxVolumeNodeCopyDeleted(ctx context.Context, sessionID string) error
	MarkSandboxVolumeBackupDeleted(ctx context.Context, backupID string) error
	DeleteSandboxVolume(ctx context.Context, sessionID string) error
	SandboxVolumeAttachments(ctx context.Context, sessionID string) ([]agentstore.SandboxVolumeAttachment, error)
	ClearSandboxVolumePins(ctx context.Context, sessionID string) error
	CountSandboxSessionsVolumeBehind(ctx context.Context) (int64, error)
	MarkSandboxPauseVersions(ctx context.Context, sessionID string, recorded []string) error
	RecordSandboxNamedVolumeVersion(ctx context.Context, sessionID, token string, v agentstore.SandboxNamedVolumeVersionRecord) (bool, string, error)
	ReleaseEndedSandboxNamedVolumeWriters(ctx context.Context) (int, error)
	SupersededSandboxNamedVolumeVersions(ctx context.Context, keepHours, limit int) ([]agentstore.SandboxNamedVolumeVersionRef, error)
	MarkSandboxNamedVolumeVersionDeleted(ctx context.Context, versionID string) (bool, error)
	DeletedSandboxNamedVolumeCopies(ctx context.Context, limit int) ([]agentstore.SandboxNamedVolumeCopy, error)
	ClearSandboxNamedVolumeNode(ctx context.Context, volumeID string) error
	CancelSandboxNamedVolumeRollback(ctx context.Context, job agentstore.SandboxNamedVolumeCopyJob) error
	PendingSandboxNamedVolumeCopies(ctx context.Context, limit int) ([]agentstore.SandboxNamedVolumeCopyJob, error)
	FinishSandboxNamedVolumeCopy(ctx context.Context, job agentstore.SandboxNamedVolumeCopyJob, versionID string) (bool, error)
	// Files uploaded to volumes (ADR-20261228053000 §3).
	ClaimSandboxVolumeUploads(ctx context.Context) (agentstore.SandboxVolumeUploadJob, bool, error)
	PlaceSandboxVolumeUploads(ctx context.Context, job agentstore.SandboxVolumeUploadJob, nodeIDs []string) error
	FinishSandboxVolumeUploads(ctx context.Context, job agentstore.SandboxVolumeUploadJob, r agentstore.SandboxVolumeUploadResult) (bool, error)
	RetrySandboxVolumeUploads(ctx context.Context, job agentstore.SandboxVolumeUploadJob, wait time.Duration, why string) error
	ExpiredSandboxVolumeUploads(ctx context.Context, limit int) ([]agentstore.SandboxVolumeUploadRef, error)
	PurgeSandboxVolumeUpload(ctx context.Context, id string) error
	// Private volumes of forks (ADR-20261227150000 §4).
	RecordSandboxForkVolumeVersions(ctx context.Context, id, token string, c agentstore.SandboxCapture) error
	UploadingSandboxNamedVolumeVersions(ctx context.Context, limit int) ([]agentstore.SandboxNamedVolumeUpload, error)
	StoreSandboxNamedVolumeVersion(ctx context.Context, versionID string, sizeBytes int64, dataChunks int) error
	AbandonSandboxNamedVolumeVersion(ctx context.Context, versionID string) error
	SweepSandboxForkVolumes(ctx context.Context) (failed, deleted int, err error)
	// Chunk collection (ADR-20261227150000 §3).
	SandboxVolumeAccounts(ctx context.Context) ([]string, error)
	CollectSandboxVolumeChunks(ctx context.Context, accountID string, collect func(context.Context) error) (bool, error)
	StoredSandboxVolumeManifests(ctx context.Context, accountID string) ([]agentstore.SandboxNamedVolumeVersionRef, error)
	// Forks (ADR-20261122132055 §3).
	RecordSandboxFork(ctx context.Context, id, token string, c agentstore.SandboxCapture) (int, error)
	RequeueSandboxForkElsewhere(ctx context.Context, id, token string) error
	UnuploadedSandboxForkCaptures(ctx context.Context, limit int) ([]agentstore.SandboxCapture, error)
	MarkSandboxForkCaptureUploaded(ctx context.Context, captureID string) error
	SweepSandboxForks(ctx context.Context) (consumed, failed int, err error)
	// Checkpoints (ADR-20261209094558 §1.3).
	RecordSandboxCheckpointCapture(ctx context.Context, id, token string, c agentstore.SandboxCapture, asked time.Time) (int, error)
	FailSandboxCheckpoints(ctx context.Context, id, token, code, message string, asked time.Time) (int, error)
	MarkSandboxCheckpointsReady(ctx context.Context) (int, error)
	SweepSandboxCheckpoints(ctx context.Context, captureWait, uploadWait time.Duration) (ready, failed, consumed int, err error)
	// Storage metering (ADR-20261122132055 §8).
	RecordSandboxStorageHour(ctx context.Context, hour time.Time, dedupVolumeBytes map[string]int64) (int, error)
	LastSandboxStorageSweep(ctx context.Context) (hour time.Time, ok bool, err error)
	RecordSandboxStorageSweep(ctx context.Context, hour time.Time) error
	MeteredSandboxVolumeManifests(ctx context.Context) ([]agentstore.SandboxVolumeManifestRef, error)
}

// SandboxSchedd opens RunSandbox streams; scheddpb.ScheddClient implements
// it.
type SandboxSchedd interface {
	RunSandbox(ctx context.Context, opts ...grpc.CallOption) (grpc.BidiStreamingClient[scheddpb.SandboxRunRequest, scheddpb.SandboxRunEvent], error)
	// DeleteSandboxVolume removes a session's volume from one node
	// (ADR-20261122132055 §4).
	DeleteSandboxVolume(ctx context.Context, in *scheddpb.DeleteSandboxVolumeRequest, opts ...grpc.CallOption) (*scheddpb.DeleteSandboxVolumeResponse, error)
	// WriteSandboxVolumeFiles has a node write uploaded files into a new
	// version of a named volume (ADR-20261228053000 §3).
	WriteSandboxVolumeFiles(ctx context.Context, in *scheddpb.WriteSandboxVolumeFilesRequest, opts ...grpc.CallOption) (*scheddpb.WriteSandboxVolumeFilesResponse, error)
	// PlaceSandboxVolumeWrite picks the nodes such a write may ask.
	PlaceSandboxVolumeWrite(ctx context.Context, in *scheddpb.PlaceSandboxVolumeWriteRequest, opts ...grpc.CallOption) (*scheddpb.PlaceSandboxVolumeWriteResponse, error)
	// CopySandboxCapture has the other agent nodes fetch a session capture
	// (ADR-20261218142233 §8).
	CopySandboxCapture(ctx context.Context, in *scheddpb.CopySandboxCaptureRequest, opts ...grpc.CallOption) (*scheddpb.CopySandboxCaptureResponse, error)
}

// SandboxConfig tunes a replica's sessions.
type SandboxConfig struct {
	// Concurrency bounds the sessions this replica holds at once; sessions
	// are long-lived, so they have slots of their own.
	Concurrency int
	// EphemeralDetach leaves an ephemeral session without a task for a
	// reattach when its stream ends Unavailable, as a persistent one
	// (ADR-20261122132055 amendment "adoption across a vmmd restart", step
	// 3; FAAS_SANDBOX_EPHEMERAL_DETACH). Its store must have the same
	// switch, so a claim takes it over.
	EphemeralDetach bool
	// Tick is how often a session's timers are checked.
	Tick time.Duration
	// ActionTick is how often held sessions are sent their next pending
	// browser or desktop action while actions are under way (Tick
	// otherwise); unless set, sandboxActionTick, or Tick if that is
	// shorter. An agent waits on each action before its next step, so a
	// second's tick added up to a second to every one.
	ActionTick time.Duration
	// IdleFreeze is how long a session goes without calls before its VM is
	// frozen; SandboxIdleFreezeSec unless set.
	IdleFreeze time.Duration
	// PauseTimeout bounds a pause vmmd never answers (a capture of the
	// largest shape takes minutes, not this long); SandboxPauseTimeoutSec
	// unless set.
	// A capture that lands later is still taken for 3× as long: vmmd
	// answers a pause before it reads the next frame, so no other pause is
	// asked meanwhile.
	PauseTimeout time.Duration
	// PersistentOverrun is how long a persistent session keeps running past
	// its run limit while its pauses are refused before it ends like an
	// ephemeral one at its lifetime; SandboxPersistentOverrunSec unless set.
	PersistentOverrun time.Duration
	// Workspaces is the artifact store persisted workspaces are kept in
	// (ADR-20261027090013 step 7); the sweep deletes their archives from
	// it. Without it sessions persist nothing.
	Workspaces storage.StorageBackend
	// DesktopRuns has the replica act hosted computer-use runs' turns on
	// the desktop sessions it holds (ADR-20261215080439;
	// FAAS_AGENTD_SANDBOX_DESKTOP_RUNS).
	DesktopRuns bool
	// BrowserRuns does the same on the browser sessions it holds
	// (ADR-20261223230500 §9).
	BrowserRuns bool
	// DesktopRunSteps runs a run turn's consecutive screen-changing actions
	// as one desktop_steps action and answers the turn's last action with
	// the screen (ADR-20261215080439 amendment 1;
	// FAAS_AGENTD_SANDBOX_DESKTOP_RUN_STEPS).
	DesktopRunSteps bool
	// DesktopRunWaitSteps has a wait between grouped actions run as a step
	// of the group instead of ending it (amendment 5;
	// FAAS_AGENTD_SANDBOX_DESKTOP_RUN_WAIT_STEPS). Every agent-run node's
	// vmmd must know the step first.
	DesktopRunWaitSteps bool
	// DesktopRunQuietWaits has such a wait end early, once the screen is
	// quiet, when it is the last step before the group's screenshot
	// (amendment 11; FAAS_AGENTD_SANDBOX_DESKTOP_RUN_QUIET_WAITS).
	DesktopRunQuietWaits bool
	// TrafficLog keeps web-mode sessions' connections by minute and their
	// refusals (ADR-20261228185458; FAAS_SANDBOX_TRAFFIC_LOG). A node whose vmmd
	// does not know the log reports none.
	TrafficLog bool
	// VolumeBackupEvery is how often a running persistent session's volume
	// is backed up; api.SandboxVolumeBackupSec unless set, a minute at least
	// (ADR-20261227150000 §2; FAAS_SANDBOX_VOLUME_BACKUP_SEC).
	VolumeBackupEvery time.Duration
	// CollectVolumeChunks deletes the volume chunks no backup names any
	// more (ADR-20261227150000 §3; FAAS_AGENTD_SANDBOX_VOLUME_CHUNK_GC). It
	// must be on before volumes are backed up more often than the default.
	CollectVolumeChunks bool
}

func (c SandboxConfig) withDefaults() SandboxConfig {
	if c.VolumeBackupEvery <= 0 {
		c.VolumeBackupEvery = time.Duration(api.SandboxVolumeBackupSec) * time.Second
	}
	if c.Concurrency <= 0 {
		c.Concurrency = api.AgentdSandboxConcurrencyDefault
	}
	if c.Tick <= 0 {
		c.Tick = time.Second
	}
	if c.ActionTick <= 0 {
		c.ActionTick = min(sandboxActionTick, c.Tick)
	}
	if c.IdleFreeze <= 0 {
		c.IdleFreeze = api.SandboxIdleFreezeSec * time.Second
	}
	if c.PauseTimeout <= 0 {
		c.PauseTimeout = time.Duration(api.SandboxPauseTimeoutSec) * time.Second
	}
	if c.PersistentOverrun <= 0 {
		c.PersistentOverrun = time.Duration(api.SandboxPersistentOverrunSec) * time.Second
	}
	return c
}

// Session outcomes.
const (
	sandboxOutcomeClosed    = "closed"
	sandboxOutcomeIdle      = "idle"
	sandboxOutcomeLifetime  = "lifetime"
	sandboxOutcomeRejected  = "rejected"
	sandboxOutcomeVMLost    = "vm_lost"
	sandboxOutcomeUnplanned = "plan_has_no_sessions"
	// sandboxOutcomeWorkspace: the persisted workspace the session starts
	// from is gone or could not be unpacked.
	sandboxOutcomeWorkspace = "workspace_unavailable"
	// sandboxOutcomeImage: the seller image the session boots was deleted
	// or evicted after the claim.
	sandboxOutcomeImage = "image_unavailable"
	// sandboxOutcomeEgressProxy: the session's customer egress proxy was
	// deleted, or its node could not send it through one
	// (ADR-20261202083459 §1).
	sandboxOutcomeEgressProxy = "egress_proxy_unavailable"
	// sandboxOutcomeCredentialBroker: the session's node or guest could not
	// broker its credentials (ADR-20261208174206 §6); it never runs with a
	// value inside.
	sandboxOutcomeCredentialBroker = api.CodeSandboxCredentialBrokerUnsupported
	// sandboxOutcomeDiskOnly: a disk-only start (ADR-20261218142233 §5)
	// restored its checkpoint's memory on a node from before disk_only.
	sandboxOutcomeDiskOnly = "unsupported_node"
	// sandboxOutcomeDocker: the session asked for Docker and its daemon did
	// not start (ADR-20261207161113 §1), for example in an image without a
	// Docker Engine.
	sandboxOutcomeDocker = "docker_unavailable"
	// sandboxOutcomePrivate: the guest could not start the session's
	// private access (ADR-20261223130000 §2).
	sandboxOutcomePrivate = "private_unavailable"
	// sandboxOutcomeTaskDone and sandboxOutcomeTaskFailed end a sandbox
	// task (ADR-20261116182615 §3): its command ran, or could not, or never
	// reported within its timeout.
	sandboxOutcomeTaskDone   = "task_done"
	sandboxOutcomeTaskFailed = "task_failed"
	// sandboxTaskBootSlack is the time a task may take to boot and start
	// its browser beyond the task's own timeout.
	sandboxTaskBootSlack = 90 * time.Second
	// sandboxOutcomeEgressPolicy: the session has a domain policy and the
	// node's vmmd cannot enforce one (ADR-20261117091026 §3).
	sandboxOutcomeEgressPolicy = "egress_policy_unsupported"
	// sandboxOutcomeBase: the session boots a platform base and schedd did
	// not confirm booting it (ADR-20261128180407 amendment 2).
	sandboxOutcomeBase = "base_unsupported"
	// sandboxOutcomeEvacuated: an ephemeral session's node drained or its
	// vmmd stopped (ADR-20261122132055 §7); a persistent one pauses instead.
	sandboxOutcomeEvacuated = "node_evacuated"
	// sandboxPauseRetry is how long a refused pause waits before the next
	// try (ADR-20261122132055 §1).
	sandboxPauseRetry = 5 * time.Second
	// sandboxCaptureSweepBatch bounds the consumed captures one sweep
	// deletes.
	sandboxCaptureSweepBatch = 100
	// sandboxCaptureUploadWindow is how long a capture's node may still be
	// uploading it: vmmd gives up after SandboxCaptureUploadSec and then
	// keeps its copy as an ordinary, evictable cache entry. A consumed
	// capture's objects are deleted only once the shared store holds all of
	// them or this has passed, so no late upload outlives its row.
	sandboxCaptureUploadWindow = time.Duration(api.SandboxCaptureUploadSec)*time.Second + time.Hour
)

// Sandboxes drives one replica's sandbox sessions.
type Sandboxes struct {
	store   SandboxStore
	schedd  SandboxSchedd
	cfg     Config
	scfg    SandboxConfig
	log     *slog.Logger
	metrics *Metrics
	// manifests caches the volume manifests the storage meter read.
	manifests manifestChunkCache
	now       func() time.Time
	// actions are the held sessions that take browser actions
	// (ADR-20261117065818 §2).
	actions sandboxActions
	// wakes are the held sessions' renewal nudges (sandbox_wakes.go).
	wakes sessionWakes
	// claimable wakes the claim loop when a session becomes claimable
	// (ADR-20261124075005 amendment 21).
	claimable chan struct{}
	// copies wakes the loop that fills new named volume copies.
	copies chan struct{}
	// uploads wakes the loop that has uploaded files written into volumes.
	uploads chan struct{}
	// chunksCollected is when each account's volume chunks were collected
	// last (sandbox_volume_chunks.go).
	chunksCollected map[string]time.Time
	// desktopRuns is the computer-use runs the replica works now
	// (sandbox_desktop_runs.go).
	desktopRuns desktopRuns
}

// NewSandboxes returns a replica's session driver; cfg is the replica's
// lease and poll configuration.
func (a *Agentd) NewSandboxes(store SandboxStore, schedd SandboxSchedd, scfg SandboxConfig) *Sandboxes {
	return &Sandboxes{store: store, schedd: schedd, cfg: a.cfg, scfg: scfg.withDefaults(), log: a.log, metrics: a.metrics, now: time.Now,
		actions: sandboxActions{ended: make(chan struct{}, 1)}, claimable: make(chan struct{}, 1), copies: make(chan struct{}, 1),
		uploads:         make(chan struct{}, 1),
		chunksCollected: map[string]time.Time{}}
}

// Run claims and holds sessions until ctx ends, and sweeps their expired
// leases.
func (s *Sandboxes) Run(ctx context.Context) error {
	go s.sweep(ctx)
	go s.pumpActions(ctx)
	go s.ListenRequests(ctx)
	go s.copyVolumes(ctx)
	for range volumeUploadWriters {
		go s.writeVolumeUploads(ctx)
	}
	slots := make(chan struct{}, s.scfg.Concurrency)
	var wg sync.WaitGroup
	defer wg.Wait()
	// Waited for: a collection removes its fence as it stops.
	wg.Go(func() { s.collectVolumeChunks(ctx) })
	for {
		select {
		case <-ctx.Done():
			return nil
		case slots <- struct{}{}:
		}
		claim, found, err := s.claim(ctx)
		if err != nil || !found {
			<-slots
			if err != nil && ctx.Err() == nil {
				s.log.Warn("agentd: sandbox claim failed", "err", err)
			}
			if !s.waitClaim(ctx) {
				return nil
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			s.drive(ctx, claim)
		}()
	}
}

// ClaimOnce claims one session and holds it to its end. It reports whether
// a session was claimed.
func (s *Sandboxes) ClaimOnce(ctx context.Context) (bool, error) {
	claim, found, err := s.claim(ctx)
	if err != nil || !found {
		return false, err
	}
	s.drive(ctx, claim)
	return true, nil
}

func (s *Sandboxes) claim(ctx context.Context) (agentstore.SandboxClaim, bool, error) {
	// A running persistent session whose replica went away is taken over
	// first: its VM waits on its node for a reattach (ADR-20261122132055 §7).
	claim, found, err := s.store.ClaimDetachedSandbox(ctx, s.cfg.Owner, uuid.NewString(), s.cfg.LeaseTTL,
		time.Duration(api.SandboxReattachGraceSec)*time.Second)
	if err != nil || found {
		return claim, found, err
	}
	return s.store.ClaimSandbox(ctx, s.cfg.Owner, uuid.NewString(), s.cfg.LeaseTTL, func(plan string) int {
		p := api.Plan(plan)
		if !p.Valid() {
			return 0
		}
		return api.AgentRunConcurrentPerAccount[p.PlanIndex()]
	})
}

// SweepOnce handles expired session leases once, and deletes persisted
// workspaces past their retention or asked to be deleted.
func (s *Sandboxes) SweepOnce(ctx context.Context) error {
	requeued, failed, expired, err := s.store.ExpireSandboxLeases(ctx)
	if requeued+failed+expired > 0 {
		s.log.Info("agentd: expired sandbox leases", "requeued", requeued, "failed", failed, "expired", expired)
	}
	return errors.Join(err, s.sweepRunSessions(ctx), s.sweepSnapshots(ctx), s.sweepBrowserProfiles(ctx), s.sweepBrowserRecordings(ctx), s.sweepScreenshots(ctx), s.sweepDesktopRunFiles(ctx), s.sweepExtractions(ctx), s.sweepCaptures(ctx), s.sweepDurability(ctx),
		s.sweepVolumes(ctx), s.sweepForks(ctx), s.sweepCheckpoints(ctx), s.meterStorage(ctx), s.sweepTraffic(ctx))
}

// sweepRunSessions ends the sessions that agent runs opened through the
// capability gateway and whose run has ended or was asked to cancel. A
// claimed session's holder sees the request on its next lease renewal and
// tears the VM down, as for a close apid asked for.
func (s *Sandboxes) sweepRunSessions(ctx context.Context) error {
	closed, asked, err := s.store.CloseEndedRunSandboxSessions(ctx)
	if closed+asked > 0 {
		s.log.Info("agentd: closing sessions of ended agent runs", "closed_queued", closed, "asked_to_close", asked)
	}
	return err
}

func (s *Sandboxes) sweep(ctx context.Context) {
	tick := time.NewTicker(s.cfg.SweepInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := s.SweepOnce(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("agentd: sandbox sweep failed", "err", err)
			}
		}
	}
}

// session is one held session's state; the driving goroutine and the
// event receiver share it under mu.
type session struct {
	claim agentstore.SandboxClaim
	// warmth is the checkpoint's warm nodes this start preferred and
	// whether a tool version owns it (ADR-20261218142233 §8).
	warmth agentstore.SandboxCheckpointWarmth

	mu sync.Mutex
	// ready: the VM is up and its placement recorded.
	ready  bool
	frozen bool
	// freezing: a freeze was asked and has not been answered.
	freezing     bool
	inFlight     int
	lastActivity time.Time
	lease        agentstore.SandboxLease
	// warnedEnds are the ends sandbox.expiring was last published for, by
	// reason.
	warnedEnds map[string]time.Time
	// end is the decided terminal state and outcome, once there is one.
	end *sessionEnd
	// persists maps each workspace persist's request to the snapshot
	// reserved for it, so a report names only this session's reservations.
	persists map[string]agentstore.SandboxSnapshot
	// profile is the browser profile the session holds, and profileSaves
	// its saves' requests to their reservations (ADR-20261128180713 §2).
	profile      *agentstore.SessionBrowserProfile
	profileSaves map[string]profileSave
	// recordingSegs maps each recording segment's persist request to its
	// reservation (ADR-20261201081510 §4).
	recordingSegs map[string]recordingSegment
	// usage is the last usage record counted in the metrics; records are
	// cumulative, so each adds its growth.
	usage agentstore.SandboxUsage
	// A persistent session's pause (ADR-20261122132055 §1): pausing while
	// vmmd captures, the capture's ID and when it was asked, paused once
	// vmmd captured it and the stream ends without the session ending, and
	// the earliest next try after a refusal.
	pausing      bool
	captureID    string
	pauseAsked   time.Time
	paused       bool
	pauseRetryAt time.Time
	// namedWriteGB is the size of the named volumes the session writes,
	// set at its start.
	namedWriteGB int
	// clearVolumePins: this resume of a session pinned by a named volume's
	// missing pause version clears the pins once it runs, whether its node
	// came back or the owner accepted the newest stored versions, so a later
	// loss is never taken as accepted (ADR-20261209094558 amendment 1).
	clearVolumePins bool
	// acceptedOlderVolumes: this resume dropped its capture to boot from
	// the newest stored named volume versions, as the owner accepted.
	acceptedOlderVolumes bool
	// pauseVersions are the named volumes the pause stored a version of;
	// a written one missing pins the resume to this node
	// (ADR-20261209094558 §2.5).
	pauseVersions []string
	// restoredFrom is the session's own pause capture its VM was restored
	// from, nil otherwise: its next pause names it as the memory delta base
	// while the chain is short enough (ADR-20261122132055 memory delta
	// amendment). The capture sweep keeps it while the session runs.
	restoredFrom *agentstore.SandboxCapture
	// lateCaptureID is a pause agentd stopped waiting for: vmmd may still
	// capture it, so its Paused is taken until 3× PauseTimeout after
	// lateAsked.
	lateCaptureID string
	lateAsked     time.Time
	// abandoned are pauses agentd gave up on; the stream's end records them
	// so the sweep deletes what vmmd may have written.
	abandoned []string
	// placedNode is where schedd placed the VM.
	placedNode string
	// claimedAt and placedAt time the session's start for
	// sandbox_session_start_seconds.
	claimedAt, placedAt time.Time
	// evacuate is why the session must leave its node (ADR-20261122132055
	// §7), once asked: a persistent session pauses and resumes after.
	evacuate string
	// liveMove: another node stands ready to take the session over
	// (ADR-20270101161500), so its pause may cut calls that continue there.
	liveMove bool
	// A fork capture of the running session (ADR-20261122132055 §3):
	// forking while vmmd takes it, its ID and when it was asked, and the
	// earliest next try after a refusal.
	forking     bool
	forkID      string
	forkAsked   time.Time
	forkRetryAt time.Time
	// network is the VM's network revisions (ADR-20261210094342 §3).
	network sessionNetwork
	// lateForkID is a capture agentd stopped waiting for: vmmd may still
	// answer it, and its objects are then recorded abandoned.
	lateForkID string
	// checkpointAskedAt is the database time of the renewal that reported
	// the request a checkpoint capture answers: only checkpoints apid made
	// by then take it (ADR-20261209094558 §1.2).
	checkpointAskedAt time.Time
	// versionAsked is when agentd last asked vmmd for named volume versions
	// apid requested (ADR-20261209094558 §2.3); versionPending holds until
	// a requested version is recorded. versionRequestedBy is the database
	// time of the renewal that reported the request: the version answers
	// the requests made by then.
	versionAsked       time.Time
	versionPending     bool
	versionRequestedBy time.Time
	// forkCheckpoint: the capture being taken is a checkpoint's
	// (ADR-20261209094558).
	forkCheckpoint bool
}

type sessionEnd struct{ state, code, message string }

func (ss *session) decide(state, code, message string) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.end != nil {
		return false
	}
	ss.end = &sessionEnd{state: state, code: code, message: message}
	return true
}

func (ss *session) decided() *sessionEnd {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.end
}

// errSandboxPlanNoPersistent is why a resume went back to paused: the
// account's plan has no persistent sessions any more.
var errSandboxPlanNoPersistent = status.Error(codes.FailedPrecondition, "the account's plan has no persistent sandbox sessions")

// drive holds one claimed session to its end.
func (s *Sandboxes) drive(ctx context.Context, claim agentstore.SandboxClaim) {
	plan := api.Plan(claim.Plan)
	if !plan.Valid() || api.SandboxMaxLifetimeSec[plan.PlanIndex()] == 0 || claim.Resuming && claim.Kind == agentstore.SandboxPersistent && api.SandboxPersistentMax[plan.PlanIndex()] == 0 {
		// A paused session asked to resume after a downgrade stays paused
		// with its capture and volume: failing it would let the sweeps delete
		// both. apid refuses such a resume; this covers one asked before.
		if claim.Resuming {
			s.returnResume(ctx, claim, false, errSandboxPlanNoPersistent, nil)
			return
		}
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeUnplanned, "the account's plan has no sandbox sessions"})
		return
	}
	// A resumed session's workspace is in its capture, not the archive it was
	// created from.
	if claim.WorkspaceMissing && !claim.Resuming {
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeWorkspace, "the snapshot the session starts from was deleted or expired"})
		return
	}
	// A session whose proxy was deleted never leaves from Gregale's
	// addresses in its place (ADR-20261202083459 §1).
	if claim.EgressProxyID != "" && len(claim.EgressProxySealed) == 0 {
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeEgressProxy, "the session's egress proxy was deleted"})
		return
	}
	// A resume restores its image's drive from its capture.
	if claim.ImageMissing && (!claim.Resuming || claim.Resume == nil) {
		code, detail := sandboxOutcomeImage, "the image the session boots was deleted before it started"
		if claim.TemplateBuildID != "" {
			code = api.CodeSandboxTemplateBuildUnavailable
			detail = "the pinned template build " + claim.TemplateBuildID + " could not be loaded"
		}
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, code, detail})
		return
	}
	persistent := claim.Kind == agentstore.SandboxPersistent
	vcpu := api.AgentRunVCPUMax[plan.PlanIndex()]
	// A session that asked for vCPUs gets them: a persistent one
	// (ADR-20261122132055 §5), an ephemeral one under the operator's
	// ephemeral shape (ADR-20261128180407 §3), and a fork, which restores its
	// source's machine (ADR-20261122132055 §3).
	if claim.VCPU > 0 {
		vcpu = claim.VCPU
	}
	claimed := s.now()
	streamCtx, stop := context.WithCancel(ctx)
	defer stop()
	stream, err := s.schedd.RunSandbox(streamCtx)
	if err != nil {
		s.requeue(ctx, claim, err)
		return
	}
	var sendMu sync.Mutex
	send := func(req *scheddpb.SandboxRunRequest) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return stream.Send(req)
	}
	start := &scheddpb.SandboxRunStart{
		SandboxId: claim.ID, AccountId: claim.AccountID, Plan: claim.Plan, RamMb: int32(claim.RAMMB), Vcpu: int32(vcpu),
		CpuMillicores: int32(vcpu * 1000), NetworkMode: claim.Network, WorkspaceKey: claim.WorkspaceKey,
		ImageKey: claim.ImageKey, PinnedTemplateBuild: claim.TemplateBuildID != "", StartCmd: claim.StartCmd, ReadyCmd: claim.ReadyCmd, ReadyTimeoutMs: claim.ReadyTimeout.Milliseconds(),
		Browser: claim.Browser, Task: sandboxTaskToProto(claim),
		EgressAllow: claim.EgressAllow, EgressDeny: claim.EgressDeny, WebDomainLog: claim.Network == api.SandboxNetworkWeb,
		TrafficLog: s.scfg.TrafficLog && claim.Network == api.SandboxNetworkWeb,
		Persistent: persistent, Base: sandboxBase(claim),
		EgressProxyId: claim.EgressProxyID, EgressProxySealed: claim.EgressProxySealed,
		CredentialsSealed: claim.CredentialsSealed, CredentialsSet: claim.CredentialsSet,
		Locale: sandboxLocaleToProto(claim), Device: sandboxDeviceToProto(claim),
		BrowserCaptureBodies:  claim.Browser && claim.CaptureBodies,
		BrowserPaymentFrames:  claim.Browser && claim.PaymentFrames,
		BrowserSignedRequests: claim.Browser && claim.SignedRequests,
		BrowserDialogs:        sandboxDialogs(claim),
		BrowserRequestRules:   sandboxRequestRules(claim),
		Docker:                claim.Docker,
	}
	if start.PrivateDomains, err = s.store.SandboxPrivateDomains(ctx, claim.ID); err != nil {
		s.log.Warn("agentd: sandbox start waits for its private access", "sandbox_id", claim.ID, "err", err)
		s.requeue(ctx, claim, status.Error(codes.Unavailable, err.Error()))
		return
	}
	profile, profileStart, err := s.sessionBrowserProfile(ctx, claim)
	if errors.Is(err, agentstore.ErrSandboxAppReadRequired) {
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, "browser_profile_unavailable", err.Error()})
		return
	}
	if err != nil {
		s.log.Warn("agentd: sandbox start waits for its browser profile", "sandbox_id", claim.ID, "err", err)
		s.requeue(ctx, claim, status.Error(codes.Unavailable, err.Error()))
		return
	}
	start.BrowserProfile = profileStart
	if start.BrowserRecording, err = s.sessionBrowserRecording(ctx, claim); err != nil {
		s.log.Warn("agentd: sandbox start waits for its browser recording", "sandbox_id", claim.ID, "err", err)
		s.requeue(ctx, claim, status.Error(codes.Unavailable, err.Error()))
		return
	}
	if cmd, ready, timeout, ok := desktopCommands(claim); ok {
		start.StartCmd, start.ReadyCmd, start.ReadyTimeoutMs = cmd, ready, timeout.Milliseconds()
	}
	// ADR-20261220090000 §3: schedd places the session on its static egress
	// address's nodes.
	start.StaticEgress = claim.StaticEgress
	if claim.VolumeGB > 0 {
		// The session's /workspace is its volume, backed up while a
		// persistent session runs (ADR-20261122132055 §4). A fork's starts
		// from its source's backup (§3).
		start.VolumeGb, start.VolumeBackupId = int32(claim.VolumeGB), claim.VolumeBackupID //nolint:gosec // G115: bounded by the plan's volume cap.
		start.VolumeNodeId, start.VolumeStoredBackupId = claim.VolumeNodeID, claim.VolumeStoredBackupID
		start.VolumeSourceSandboxId = claim.ForkOf
		if persistent {
			start.VolumeBackupIntervalMs = s.scfg.VolumeBackupEvery.Milliseconds()
		}
	}
	var pinnedSince time.Time
	var olderAccepted bool
	if start.NamedVolumes, pinnedSince, olderAccepted, err = s.sessionNamedVolumes(ctx, claim.ID); err != nil {
		s.log.Warn("agentd: sandbox start waits for its named volumes", "sandbox_id", claim.ID, "err", err)
		s.requeue(ctx, claim, status.Error(codes.Unavailable, err.Error()))
		return
	}
	writeGB := 0
	for _, v := range start.NamedVolumes {
		if v.GetMode() == "rw" {
			writeGB += int(v.GetSizeGb())
		}
	}
	if r := claim.Reattach; r != nil {
		// The VM runs on: take it over instead of booting one
		// (ADR-20261122132055 §7).
		start.Reattach = &scheddpb.SandboxRunReattach{NodeId: r.NodeID, Instance: r.InstanceID}
		start.WorkspaceKey, start.VolumeGb, start.VolumeBackupId, start.VolumeSourceSandboxId = "", 0, "", ""
		start.VolumeBackupIntervalMs = 0
		// The running VM keeps its named volume drives and their writer
		// state (ADR-20261209094558 §2.4).
		start.NamedVolumes = nil
	}
	var warmth agentstore.SandboxCheckpointWarmth
	if c := claim.Resume; c != nil && claim.ForkOf != "" {
		// A fork restores its source's capture. Until the shared store holds
		// it, the fork runs on the capture's node, from that node's copy
		// (ADR-20261122132055 §3, same-node forks).
		start.WorkspaceKey = ""
		start.Resume = &scheddpb.SandboxRunResume{StorageKey: c.StorageKey, VmstateStorageKey: c.VMStateStorageKey,
			FcVersion: c.FCVersion, MemBytes: c.MemBytes, NodeId: c.NodeID, Fork: true, RequireNode: localFork(claim),
			ForkedFrom: claim.ForkOf, DiskOnly: claim.DiskOnly || c.DiskOnly}
		if claim.CheckpointID != "" {
			// Nodes that started this checkpoint lately likely still cache
			// its capture (ADR-20261218142233 §8).
			warmth = s.checkpointWarmth(ctx, claim)
			if !start.Resume.RequireNode {
				start.Resume.WarmNodeIds = warmth.Nodes
			}
		}
	}
	if claim.Resuming {
		// A resumed session's workspace is in its capture; one without a
		// capture cold-boots as new (ADR-20261122132055 §2).
		start.WorkspaceKey = ""
		if c := claim.Resume; c != nil {
			// Until the shared store holds the capture, only its node can
			// restore it (ADR-20261122132055 §2).
			// A named volume its pause stored no version of is only on the
			// capture's node too (ADR-20261209094558 §2.5).
			pinned := !pinnedSince.IsZero()
			start.Resume = &scheddpb.SandboxRunResume{StorageKey: c.StorageKey, VmstateStorageKey: c.VMStateStorageKey,
				FcVersion: c.FCVersion, MemBytes: c.MemBytes, NodeId: c.NodeID, RequireNode: !c.Remote || pinned, DiskOnly: c.DiskOnly}
			if pinned && s.now().Sub(pinnedSince) > time.Duration(api.SandboxPinnedResumeWaitSec)*time.Second {
				// That node has not taken it back (drained or gone). Booting
				// from the newest version without the capture loses what the
				// session wrote since it, so only an owner who accepted that
				// gets it; any other resume is refused and the session stays
				// paused, saying why (ADR-20261209094558 amendment 1).
				if !olderAccepted {
					s.metrics.resumeRefused(api.CodeSandboxVolumeVersionBehind)
					s.log.Warn("agentd: pinned sandbox resume refused: its node has not come back and the owner has not accepted older named volume versions",
						"sandbox_id", claim.ID, "node", c.NodeID, "pinned_since", pinnedSince)
					s.returnResume(ctx, claim, false, status.Error(codes.FailedPrecondition, api.CodeSandboxVolumeVersionBehind),
						&agentstore.SandboxRefusal{Code: api.CodeSandboxVolumeVersionBehind, Message: api.SandboxVolumeVersionBehindMessage})
					return
				}
				s.log.Warn("agentd: pinned sandbox resume gave up on its node; booting from the newest named volume versions, as the owner accepted",
					"sandbox_id", claim.ID, "node", c.NodeID, "pinned_since", pinnedSince)
				start.Resume = nil
			}
		}
	}
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Start{Start: start}}); err != nil {
		s.requeue(ctx, claim, err)
		return
	}
	ss := &session{claim: claim, lease: claim.SandboxLease, lastActivity: s.now(), persists: map[string]agentstore.SandboxSnapshot{}, pauseAsked: claimed,
		namedWriteGB: writeGB, clearVolumePins: claim.Resuming && !pinnedSince.IsZero(),
		acceptedOlderVolumes: olderAccepted && claim.Resume != nil && start.Resume == nil,
		frozen:               claim.Frozen, claimedAt: claimed, profile: profile, profileSaves: map[string]profileSave{},
		recordingSegs: map[string]recordingSegment{}, warmth: warmth}
	// A running action of an earlier claim ran in a VM that is gone.
	s.endOpenActions(ctx, claim, agentstore.SandboxActionRunning)
	defer s.actions.remove(claim.ID)
	closeVM := func() {
		_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: &scheddpb.SandboxRunClose{}}})
	}
	if claim.Task != nil {
		// A vmmd that never reports the task (one from before tasks) must
		// not keep the session to its lifetime.
		deadline := time.AfterFunc(sandboxTaskTimeout(claim)+sandboxTaskBootSlack, func() {
			if ss.decide(agentstore.SandboxFailed, sandboxOutcomeTaskFailed, "the task did not finish within its timeout") {
				closeVM()
			}
		})
		defer deadline.Stop()
	}
	lost := make(chan struct{})
	go s.keepSession(streamCtx, ss, closeVM, stop, lost)
	go s.timeSession(streamCtx, ss, send, closeVM)
	recvErr := s.receive(streamCtx, stream, ss, send)
	stop()
	s.recordAbandoned(ctx, ss)
	select {
	case <-lost:
		// Another replica may hold the session now; the sweeper decides.
		return
	default:
	}
	ss.mu.Lock()
	paused := ss.paused
	ss.mu.Unlock()
	if paused {
		// The session lives on, paused; a close asked meanwhile is the
		// sweeper's to end (ADR-20261122132055 §1).
		return
	}
	if end := ss.decided(); end != nil {
		s.finish(ctx, claim, end)
		return
	}
	ss.mu.Lock()
	ready := ss.ready
	// A stream lost during a pause took the VM with it: vmmd captured it,
	// or gave up, and destroyed it; nothing is left to reattach to.
	detachable := ready && !ss.pausing && ss.lateCaptureID == ""
	ss.mu.Unlock()
	switch code := status.Code(recvErr); {
	case ctx.Err() != nil:
		// The replica is stopping; the lease lapses and the sweeper decides.
	case claim.Reattach != nil && !ready && reattachFinal(code):
		// Nothing to reattach to, or a reattach that cannot succeed (an
		// older schedd or vmmd that booted afresh, a session outside the
		// plan): each claim moves the grace, so trying again would never
		// end. A session with a volume resumes cold from it.
		s.log.Info("agentd: sandbox reattach failed", "sandbox_id", claim.ID, "cause", code.String())
		if s.pauseLost(ctx, claim) {
			return
		}
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeVMLost, "the session's VM ended unexpectedly"})
	case claim.Reattach != nil && !ready, s.detachableKind(claim) && detachable && code == codes.Unavailable:
		// The VM may run on without a stream: the lease lapses and a claim
		// reattaches to it within the grace (ADR-20261122132055 §7).
		s.log.Info("agentd: sandbox stream lost; left for a reattach", "sandbox_id", claim.ID, "cause", code.String())
	case claim.Resuming && !ready && dockerRefused(recvErr) != nil:
		// Docker did not start on the resumed VM: the session stays paused
		// with its workspace and shows why, rather than booting again on
		// every request (ADR-20261207161113 §1).
		s.returnResume(ctx, claim, false, recvErr, &agentstore.SandboxRefusal{Code: sandboxOutcomeDocker,
			Message: "Docker did not start: " + dockerRefused(recvErr).Detail})
	case claim.Resuming && !ready && privateRefused(recvErr) != nil:
		// As for Docker: it stays paused and shows why (ADR-20261223130000 §2).
		s.returnResume(ctx, claim, false, recvErr, &agentstore.SandboxRefusal{Code: sandboxOutcomePrivate,
			Message: "private access did not start: " + privateRefused(recvErr).Detail})
	case claim.Resuming && !ready:
		// A resume that never booted goes back to paused with its capture; a
		// refused one waits for the next request.
		s.returnResume(ctx, claim, code != codes.FailedPrecondition && code != codes.InvalidArgument && code != codes.DataLoss, recvErr, nil)
	case localFork(claim) && !ready:
		// The capture's node refused the fork (no room, gone, or a schedd
		// that does not pin forks): it waits for the upload and starts on
		// any node.
		s.requeueForkElsewhere(ctx, claim, recvErr)
	case ready:
		if s.pauseLost(ctx, claim) {
			return
		}
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeVMLost, "the session's VM ended unexpectedly"})
	case credentialBrokerRefused(recvErr):
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeCredentialBroker, "the node could not broker the session's credentials"})
	case egressProxyRefused(recvErr):
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeEgressProxy, "the node could not send the session through its egress proxy"})
	case dockerRefused(recvErr) != nil:
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeDocker, "Docker did not start: " + dockerRefused(recvErr).Detail})
	case privateRefused(recvErr) != nil:
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomePrivate, "private access did not start: " + privateRefused(recvErr).Detail})
	case code == codes.DataLoss:
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeWorkspace, "the session's persisted workspace could not be unpacked"})
	case code == codes.FailedPrecondition || code == codes.InvalidArgument:
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeRejected, "the session is outside the account's plan"})
	default:
		s.requeue(ctx, claim, recvErr)
	}
}

// credentialBrokerRefused reports a boot that vmmd refused because the node
// or the guest could not broker the session's credentials
// (ADR-20261208174206 §6).
func credentialBrokerRefused(err error) bool {
	p, ok := grpcerr.FromStatus(err)
	return ok && p != nil && p.Code == api.CodeSandboxCredentialBrokerUnsupported
}

// egressProxyRefused reports a boot that vmmd refused because the node
// could not use the session's customer egress proxy (ADR-20261202083459 §3).
func egressProxyRefused(err error) bool {
	p, ok := grpcerr.FromStatus(err)
	return ok && p != nil && p.Code == api.CodeSandboxEgressProxyUnavailable
}

// dockerRefused is the problem of a boot whose Docker Engine did not start
// (ADR-20261207161113 §1), or nil.
func dockerRefused(err error) *api.Problem {
	p, ok := grpcerr.FromStatus(err)
	if !ok || p == nil || p.Code != api.CodeSandboxDockerUnavailable {
		return nil
	}
	return p
}

// privateRefused is the problem of a boot whose guest could not start
// private access (ADR-20261223130000 §2), or nil.
func privateRefused(err error) *api.Problem {
	p, ok := grpcerr.FromStatus(err)
	if !ok || p == nil || p.Code != api.CodeSandboxPrivateUnavailable {
		return nil
	}
	return p
}

// receive handles schedd's events until the stream ends.
func (s *Sandboxes) receive(ctx context.Context, stream grpc.BidiStreamingClient[scheddpb.SandboxRunRequest, scheddpb.SandboxRunEvent],
	ss *session, send func(*scheddpb.SandboxRunRequest) error) error {
	var placed *scheddpb.AgentRunPlaced
	for {
		ev, err := stream.Recv()
		if err != nil {
			return err
		}
		switch {
		case ev.GetPlaced() != nil:
			placed = ev.GetPlaced()
			ss.mu.Lock()
			ss.placedNode, ss.placedAt = placed.GetNodeId(), s.now()
			ss.mu.Unlock()
			// ADR-20261117190000: the node reads the session's image and
			// snapshot through secretd grants before it boots the VM. A
			// reattach boots nothing.
			if ss.claim.Reattach == nil {
				if err := s.store.MarkSandboxPlaced(ctx, ss.claim.ID, ss.claim.LeaseToken, placed.GetNodeId(), placed.GetInstance()); err != nil {
					return err
				}
			}
			if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Proceed{Proceed: &scheddpb.AgentRunProceed{}}}); err != nil {
				return err
			}
		case ev.GetBooted() != nil:
			if placed == nil {
				return status.Error(codes.Internal, "schedd booted a session it never placed")
			}
			// A session on a platform base runs only where schedd booted
			// that base: an older schedd boots the agent base (fails closed).
			if want := sandboxBase(ss.claim); ev.GetBooted().GetBase() != want {
				if ss.decide(agentstore.SandboxFailed, sandboxOutcomeBase, "the scheduler did not boot the session's "+want+" base") {
					_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: &scheddpb.SandboxRunClose{}}})
				}
				continue
			}
			// A policy the node cannot enforce must not run (fails closed).
			if len(ss.claim.EgressAllow)+len(ss.claim.EgressDeny) > 0 && !ev.GetBooted().GetEgressPolicy() {
				if ss.decide(agentstore.SandboxFailed, sandboxOutcomeEgressPolicy, "the node cannot enforce the session's egress policy") {
					_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: &scheddpb.SandboxRunClose{}}})
				}
				continue
			}
			// A session with a customer egress proxy never runs from
			// Gregale's own addresses: an older schedd or vmmd that dropped
			// the proxy boots without saying so (fails closed).
			if ss.claim.EgressProxyID != "" && !ev.GetBooted().GetEgressProxy() {
				if ss.decide(agentstore.SandboxFailed, sandboxOutcomeEgressProxy, "the node could not send the session through its egress proxy") {
					_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: &scheddpb.SandboxRunClose{}}})
				}
				continue
			}
			// A session with credentials never runs without its broker: an
			// older schedd or vmmd that dropped them boots without saying so
			// (fails closed, ADR-20261208174206 §6). A reattached VM with a
			// network change still pending runs the credentials it last
			// applied, not the row's: the pending change applies them or
			// ends the session (ADR-20261210094342 §4).
			networkPending := ss.claim.Reattach != nil && ss.claim.NetworkAppliedRevision < ss.claim.NetworkRevision
			if len(ss.claim.CredentialsSealed) > 0 && !ev.GetBooted().GetCredentialBroker() && !networkPending {
				if ss.decide(agentstore.SandboxFailed, sandboxOutcomeCredentialBroker, "the node could not broker the session's credentials") {
					_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: &scheddpb.SandboxRunClose{}}})
				}
				continue
			}
			// A disk-only start never runs with its source's memory: an older
			// schedd or vmmd that dropped disk_only restored it (fails closed,
			// ADR-20261218142233 §5).
			if diskOnlyRestored(ss.claim, ev.GetBooted().GetMethod()) {
				if ss.decide(agentstore.SandboxFailed, sandboxOutcomeDiskOnly, "the node restored the checkpoint's memory instead of booting its disk only") {
					_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: &scheddpb.SandboxRunClose{}}})
				}
				continue
			}
			// The VM's network flags land no later than the row says ready,
			// so a change made as soon as it does is not refused as
			// unsupported. A new start writes both at once (markReady).
			b := ev.GetBooted()
			network := agentstore.SandboxNetworkBoot{Live: b.GetNetworkUpdate(), Credentials: b.GetCredentialsUpdate(), IPv6: b.GetIpv6()}
			if ss.claim.Reattach != nil || ss.claim.Resuming {
				s.networkBooted(ctx, ss, network)
			}
			switch {
			case ss.claim.Reattach != nil:
				// The session is ready where it was; only its stream is new.
				if !ev.GetBooted().GetReattached() {
					return status.Error(codes.Internal, "schedd booted a session agentd asked to reattach")
				}
			case ss.claim.Resuming:
				if err := s.markResumed(ctx, ss, placed, ev.GetBooted().GetMethod()); err != nil {
					return err
				}
			default:
				if err := s.markReady(ctx, ss, placed.GetNodeId(), placed.GetInstance(), network); err != nil {
					return err
				}
				if ss.claim.ForkOf != "" && ss.claim.CheckpointID == "" {
					s.metrics.forkOutcome(forkStartOutcome(ss.claim, placed.GetNodeId(), ev.GetBooted().GetMethod()), 1)
				}
				if ss.claim.CheckpointID != "" {
					outcome := checkpointStartOutcome(ss.claim, ss.warmth, placed.GetNodeId(), ev.GetBooted().GetMethod())
					s.metrics.checkpointStarted(outcome)
					if outcome == forkCold {
						// vmmd's journal on the node has the reason, under the instance.
						s.log.Warn("agentd: checkpoint start cold-booted instead of restoring", "sandbox_id", ss.claim.ID,
							"checkpoint_id", ss.claim.CheckpointID, "node", placed.GetNodeId(), "instance", placed.GetInstance())
					}
				}
				source := sandboxStartSource(ss.claim)
				if ss.warmth.Tool {
					source = "tool"
				}
				s.metrics.sandboxStarted(source, sandboxStartMethod(ev.GetBooted().GetMethod()), s.startTimes(ss, ev.GetBooted().GetBootMs()))
			}
			if ss.claim.Reattach == nil {
				if err := s.markVolumeNode(ctx, ss, placed.GetNodeId()); err != nil {
					return err
				}
			}
			ss.mu.Lock()
			ss.ready, ss.lastActivity = true, s.now()
			ss.mu.Unlock()
			s.log.Info("agentd: sandbox ready", "sandbox_id", ss.claim.ID, "node", placed.GetNodeId(),
				"method", ev.GetBooted().GetMethod(), "boot_ms", ev.GetBooted().GetBootMs())
			if ev.GetBooted().GetActions() && takesActions(ss.claim) {
				s.actions.add(ss, send, s.now())
			}
		case ev.GetActivity() != nil:
			a := ev.GetActivity()
			ss.mu.Lock()
			ss.inFlight = int(a.GetCallsInFlight())
			if ended := time.UnixMilli(a.GetLastCallEndedUnixMs()); a.GetLastCallEndedUnixMs() > 0 && ended.After(ss.lastActivity) {
				ss.lastActivity = ended
			}
			if ss.inFlight > 0 {
				ss.lastActivity = s.now()
			}
			ss.mu.Unlock()
		case ev.GetFrozen() != nil:
			if err := s.store.SetSandboxFrozen(ctx, ss.claim.ID, ss.claim.LeaseToken, true); err != nil {
				return err
			}
			ss.mu.Lock()
			ss.frozen, ss.freezing = true, false
			ss.mu.Unlock()
		case ev.GetFreezeRefused() != nil:
			ss.mu.Lock()
			ss.freezing = false
			// A refused freeze waits out another idle period.
			ss.lastActivity = s.now()
			ss.mu.Unlock()
		case ev.GetThawed() != nil:
			if err := s.store.SetSandboxFrozen(ctx, ss.claim.ID, ss.claim.LeaseToken, false); err != nil {
				return err
			}
			ss.mu.Lock()
			ss.frozen, ss.lastActivity = false, s.now()
			ss.mu.Unlock()
		case ev.GetPersistRequested() != nil:
			switch ev.GetPersistRequested().GetKind() {
			case persistKindBrowserProfile:
				go s.grantProfileSave(ctx, ss, ev.GetPersistRequested().GetRequestId(), send)
			case persistKindBrowserRecording:
				go s.grantRecordingSegment(ctx, ss, ev.GetPersistRequested(), send)
			default:
				go s.grantPersist(ctx, ss, ev.GetPersistRequested().GetRequestId(), send)
			}
		case ev.GetPersistDone() != nil:
			go func(done *scheddpb.SandboxRunPersistDone) {
				if !s.recordProfileSave(ctx, ss, done, send) && !s.recordRecordingSegment(ctx, ss, done, send) {
					s.recordPersist(ctx, ss, done, send)
				}
			}(ev.GetPersistDone())
		case ev.GetUsage() != nil:
			s.recordUsage(ctx, ss, ev.GetUsage())
		case ev.GetTaskDone() != nil:
			if err := s.finishTask(ctx, ss, ev.GetTaskDone(), send); err != nil {
				return err
			}
		case ev.GetActionDone() != nil:
			s.actionDone(ctx, ss, ev.GetActionDone())
		case ev.GetWebDomains() != nil:
			s.recordDomains(ctx, ss, ev.GetWebDomains())
		case ev.GetTraffic() != nil:
			s.recordTraffic(ctx, ss, ev.GetTraffic())
		case ev.GetPaused() != nil:
			if err := s.markPaused(ctx, ss, ev.GetPaused()); err != nil {
				return err
			}
		case ev.GetPauseRefused() != nil:
			s.pauseRefused(ctx, ss, ev.GetPauseRefused().GetReason())
		case ev.GetForked() != nil:
			if err := s.markForked(ctx, ss, ev.GetForked()); err != nil {
				return err
			}
		case ev.GetForkRefused() != nil:
			s.forkRefused(ctx, ss, ev.GetForkRefused().GetReason())
		case ev.GetEvacuate() != nil:
			s.evacuate(ss, ev.GetEvacuate(), send)
		case ev.GetVolumeBackup() != nil:
			s.recordVolumeBackup(ctx, ss, ev.GetVolumeBackup())
		case ev.GetNetworkApplied() != nil:
			s.networkApplied(ctx, ss, ev.GetNetworkApplied(), send)
		}
	}
}

// keepSession renews the lease every third of its TTL with the last call
// seen, and closes the session when apid asked. A lost lease ends the
// stream, which destroys the VM.
func (s *Sandboxes) keepSession(ctx context.Context, ss *session, closeVM, stop func(), lost chan<- struct{}) {
	tick := time.NewTicker(s.cfg.LeaseTTL / 3)
	defer tick.Stop()
	// A request apid records on the session renews at once.
	nudged, release := s.wakes.add(ss.claim.ID)
	defer release()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-nudged:
		}
		ss.mu.Lock()
		last := ss.lastActivity
		ss.mu.Unlock()
		lease, err := s.store.RenewSandbox(ctx, ss.claim.ID, ss.claim.LeaseToken, s.cfg.LeaseTTL, last)
		if errors.Is(err, agentstore.ErrLeaseLost) {
			close(lost)
			stop()
			return
		}
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("agentd: sandbox lease renewal failed", "sandbox_id", ss.claim.ID, "err", err)
			}
			continue
		}
		ss.mu.Lock()
		ss.lease = lease
		ss.mu.Unlock()
		if code, msg := closeOutcome(lease); lease.CloseRequested && ss.decide(agentstore.SandboxClosed, code, msg) {
			closeVM()
		}
	}
}

// closeOutcome is the outcome a requested close records: apid's reason when
// it closed the session for its key or budget (ADR-20261209153953 amendment
// 1), an ordinary close otherwise.
func closeOutcome(lease agentstore.SandboxLease) (string, string) {
	if lease.CloseCode != "" {
		return lease.CloseCode, lease.CloseMessage
	}
	return sandboxOutcomeClosed, ""
}

// timeSession checks the session's timers every tick: its end, its idle
// timeout and the idle freeze.
func (s *Sandboxes) timeSession(ctx context.Context, ss *session, send func(*scheddpb.SandboxRunRequest) error, closeVM func()) {
	tick := time.NewTicker(s.scfg.Tick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := s.now()
		ss.mu.Lock()
		idle := now.Sub(ss.lastActivity)
		if ss.inFlight > 0 {
			idle = 0
		}
		ready, frozen, freezing, lease := ss.ready, ss.frozen, ss.freezing, ss.lease
		pausing := ss.pausing || ss.paused
		freeze := ready && !frozen && !freezing && !pausing && idle >= s.scfg.IdleFreeze
		ss.mu.Unlock()
		if s.forkDue(ss, now) {
			s.fork(ctx, ss, send)
		} else if s.checkpointDue(ss, now) {
			s.checkpoint(ctx, ss, send)
		}
		if s.volumeVersionDue(ss, now) {
			s.askVolumeVersion(ss, now, send)
		}
		s.syncNetwork(ctx, ss, send, closeVM)
		sendFreeze := func() {
			ss.mu.Lock()
			ss.freezing = true
			ss.mu.Unlock()
			_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Freeze{Freeze: &scheddpb.SandboxRunFreeze{}}})
		}
		if ss.ephemeral() && s.moveTick(ctx, ss, now, pausing, send) {
			continue
		}
		if ss.claim.Kind == agentstore.SandboxPersistent {
			if pausing {
				// A vmmd from before pauses never answers one; the VM runs on.
				ss.mu.Lock()
				stuck := ss.pausing && now.Sub(ss.pauseAsked) > s.pauseTimeout(ss)
				ss.mu.Unlock()
				if stuck {
					s.pauseTimedOut(ctx, ss)
				}
				continue
			}
			if s.overran(ss, now) {
				if ss.decide(agentstore.SandboxExpired, sandboxOutcomeLifetime, "the session ran past its run limit and could not be paused") {
					closeVM()
				}
				continue
			}
			if why := s.pauseDue(ss, now, idle); why != "" {
				s.pause(ctx, ss, why, send)
				continue
			}
			if freeze {
				sendFreeze()
			}
			continue
		}
		if ready {
			s.warnExpiring(ctx, ss, now, idle, lease)
		}
		switch {
		case !now.Before(lease.ExpiresAt):
			if ss.decide(agentstore.SandboxExpired, sandboxOutcomeLifetime, "the session reached its lifetime") {
				closeVM()
			}
		case ready && lease.IdleTimeout > 0 && idle >= lease.IdleTimeout:
			if ss.decide(agentstore.SandboxExpired, sandboxOutcomeIdle, "the session had no calls for its idle timeout") {
				closeVM()
			}
		case freeze:
			sendFreeze()
		}
	}
}

// warnExpiring publishes sandbox.expiring once an ephemeral session's end is
// near (ADR-20261224200000 §2): its lifetime, and its idle timeout when that
// comes first. A call or a longer lifetime moves the end, which is then
// warned about again.
func (s *Sandboxes) warnExpiring(ctx context.Context, ss *session, now time.Time, idle time.Duration, lease agentstore.SandboxLease) {
	for _, e := range expiringEnds(now, idle, lease) {
		ss.mu.Lock()
		// The idle end is recomputed from a clock each tick, so the same end
		// is one within a second of it.
		known := ss.end != nil || e.at.Sub(ss.warnedEnds[e.reason]).Abs() < time.Second
		ss.mu.Unlock()
		if known {
			continue
		}
		if err := s.store.WarnSandboxExpiring(ctx, ss.claim.ID, ss.claim.LeaseToken, e.reason, e.at); err != nil {
			// The next tick tries again; the session's end does not wait for it.
			s.log.Warn("agentd: warn of a sandbox's end", "sandbox_id", ss.claim.ID, "err", err)
			return
		}
		ss.mu.Lock()
		if ss.warnedEnds == nil {
			ss.warnedEnds = map[string]time.Time{}
		}
		ss.warnedEnds[e.reason] = e.at
		ss.mu.Unlock()
	}
}

// expiringEnd is one end a session is near, and its outcome.
type expiringEnd struct {
	at     time.Time
	reason string
}

// expiringEnds are the session's ends that are due a warning. A near idle end
// does not hide the lifetime's: each call moves the first, never the second.
// An idle end past the lifetime cannot happen.
func expiringEnds(now time.Time, idle time.Duration, lease agentstore.SandboxLease) []expiringEnd {
	const warn = api.SandboxExpiringWarnSec * time.Second
	var out []expiringEnd
	near := func(at time.Time, ahead time.Duration, reason string) {
		if left := at.Sub(now); left > 0 && left <= ahead {
			out = append(out, expiringEnd{at, reason})
		}
	}
	near(lease.ExpiresAt, warn, sandboxOutcomeLifetime)
	if t := lease.IdleTimeout; t > 0 && now.Add(t-idle).Before(lease.ExpiresAt) {
		near(now.Add(t-idle), min(warn, t/2), sandboxOutcomeIdle)
	}
	return out
}

// pauseTimeout is how long agentd waits for a pause: longer for a session
// that writes named volumes, whose pause versions upload before vmmd
// reports it (ADR-20261209094558 §2.5).
func (s *Sandboxes) pauseTimeout(ss *session) time.Duration {
	return s.scfg.PauseTimeout + time.Duration(ss.namedWriteGB*api.SandboxNamedVolumePauseSecPerGB)*time.Second
}

// overran reports a running persistent session PersistentOverrun past its
// run limit with no capture outstanding: every pause was refused,
// so it ends rather than run and bill on.
func (s *Sandboxes) overran(ss *session, now time.Time) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.lateCaptureID != "" && now.Sub(ss.lateAsked) > 3*s.pauseTimeout(ss) {
		s.log.Warn("agentd: gave up on a late sandbox capture", "sandbox_id", ss.claim.ID, "capture_id", ss.lateCaptureID)
		ss.abandoned = append(ss.abandoned, ss.lateCaptureID)
		ss.lateCaptureID = ""
	}
	return ss.ready && !ss.pausing && ss.lateCaptureID == "" && !now.Before(ss.lease.ExpiresAt.Add(s.scfg.PersistentOverrun))
}

// pauseDue reports why a running persistent session pauses now, or "": apid
// asked, it reached its run limit, or it had no calls for the plan's idle
// pause (ADR-20261122132055 §1). A refused pause waits sandboxPauseRetry.
func (s *Sandboxes) pauseDue(ss *session, now time.Time, idle time.Duration) string {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !ss.ready || ss.end != nil || ss.forking || now.Before(ss.pauseRetryAt) || ss.lateCaptureID != "" {
		return ""
	}
	plan := api.Plan(ss.claim.Plan)
	switch {
	case ss.evacuate != "":
		return ss.evacuate
	case ss.lease.PauseRequested:
		return "requested"
	case !now.Before(ss.lease.ExpiresAt):
		return "run_limit"
	case plan.Valid() && idle >= time.Duration(api.SandboxPersistentIdlePauseSec[plan.PlanIndex()])*time.Second:
		return "idle"
	}
	return ""
}

// pause moves the session to pausing and asks vmmd to capture it.
func (s *Sandboxes) pause(ctx context.Context, ss *session, why string, send func(*scheddpb.SandboxRunRequest) error) {
	if err := s.store.BeginSandboxPause(ctx, ss.claim.ID, ss.claim.LeaseToken, ss.ephemeral()); err != nil {
		s.log.Warn("agentd: begin sandbox pause failed", "sandbox_id", ss.claim.ID, "err", err)
		ss.mu.Lock()
		ss.pauseRetryAt = s.now().Add(sandboxPauseRetry)
		ss.mu.Unlock()
		return
	}
	captureID := uuid.NewString()
	ss.mu.Lock()
	ss.pausing, ss.captureID, ss.pauseAsked, ss.pauseVersions = true, captureID, s.now(), nil
	base, cut := deltaBaseKey(ss.restoredFrom), ss.lease.PauseCutsCalls
	// A fork waiting for this capture asked for the session's memory, so the
	// pause keeps it (ADR-20261224185300).
	moving := ss.liveMove
	diskOnly := ss.lease.PauseRequested && ss.lease.PauseDiskOnly && !ss.lease.ForkRequested
	ss.mu.Unlock()
	s.log.Info("agentd: pausing sandbox", "sandbox_id", ss.claim.ID, "why", why, "cut_calls", cut, "capture_id", captureID, "disk_only", diskOnly)
	pause := &scheddpb.SandboxRunPause{CaptureId: captureID, DeltaBaseKey: base, CutCalls: cut, DiskOnly: diskOnly, CutResumableCalls: moving}
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Pause{Pause: pause}}); err != nil {
		s.pauseRefused(ctx, ss, "send failed")
	}
}

// deltaBaseKey is the mem key a pause names as its memory delta base: the
// capture the VM was restored from, unless the chain under it is already
// SandboxCaptureDeltaChainMax deep (ADR-20261122132055 memory delta
// amendment). vmmd uses it only with its switch on and for a small Diff.
func deltaBaseKey(restored *agentstore.SandboxCapture) string {
	if restored == nil || restored.DiskOnly || restored.DeltaDepth >= api.SandboxCaptureDeltaChainMax {
		return ""
	}
	return restored.StorageKey
}

// markPaused records vmmd's capture: the session is paused and holds no
// lease; the stream ends after this.
func (s *Sandboxes) markPaused(ctx context.Context, ss *session, p *scheddpb.SandboxRunPaused) error {
	ss.mu.Lock()
	captureID, node, asked, evacuated := ss.captureID, ss.placedNode, ss.pauseAsked, ss.evacuate != ""
	held := p.GetHeldNodeId()
	if held != "" {
		// A live move: another node holds the capture and the volume backup
		// it names, and resumes the session (ADR-20270101161500).
		node = held
	}
	restored := ss.restoredFrom
	late := captureID == "" && ss.lateCaptureID != ""
	if late {
		captureID, asked = ss.lateCaptureID, ss.lateAsked
	}
	ss.mu.Unlock()
	if captureID == "" {
		return status.Error(codes.Internal, "vmmd paused a session agentd did not pause")
	}
	if late {
		// The pause agentd stopped waiting for landed after all: the row went
		// back to ready, so it pauses again to take the capture.
		if err := s.store.BeginSandboxPause(context.WithoutCancel(ctx), ss.claim.ID, ss.claim.LeaseToken, ss.ephemeral()); err != nil {
			return err
		}
	}
	plan := api.Plan(ss.claim.Plan)
	retention := time.Duration(api.SandboxPausedRetentionDays[plan.PlanIndex()]) * 24 * time.Hour
	capture := agentstore.SandboxCapture{ID: captureID, NodeID: node, StorageKey: p.GetStorageKey(), VMStateStorageKey: p.GetVmstateStorageKey(),
		FCVersion: p.GetFcVersion(), MemBytes: p.GetMemBytes(), VMStateBytes: p.GetVmstateBytes(), HasBacking: p.GetHasBacking(),
		VolumeBackupID: p.GetVolumeBackupId(), DiskOnly: p.GetDiskOnly(), Moved: held != ""}
	if b := p.GetDeltaBaseKey(); b != "" {
		// vmmd uploads the memory as a delta only against the base this
		// replica named; anything else is a broken vmmd.
		if restored == nil || b != restored.StorageKey {
			return status.Error(codes.Internal, "vmmd used a memory delta base agentd did not name")
		}
		capture.DeltaBase, capture.DeltaDepth = restored.ID, restored.DeltaDepth+1
	}
	if id := p.GetVolumeBackupId(); id != "" {
		// The capture's volume backup is the session's newest; it uploads
		// after the pause (ADR-20261122132055 §4).
		if _, err := s.store.RecordSandboxVolumeBackup(context.WithoutCancel(ctx), ss.claim.ID, ss.claim.LeaseToken, agentstore.SandboxVolumeBackup{
			ID: id, NodeID: node, Reason: agentstore.SandboxVolumeBackupPause, Uploading: true}); err != nil {
			return err
		}
	}
	// The hand-over put the volume on the next node too: its row names that
	// copy from now on, and the one left behind goes once the pause is
	// recorded.
	var leftNode string
	if held != "" && p.GetVolumeBackupId() != "" && ss.claim.VolumeGB > 0 {
		var err error
		if leftNode, err = s.store.MarkSandboxVolumeNode(context.WithoutCancel(ctx), ss.claim.ID, ss.claim.LeaseToken, held, ss.claim.VolumeGB); err != nil {
			return err
		}
	}
	// A written named volume the pause stored no version of stays only on
	// this node: the resume runs here (ADR-20261209094558 §2.5).
	ss.mu.Lock()
	versions := ss.pauseVersions
	ss.mu.Unlock()
	if err := s.store.MarkSandboxPauseVersions(context.WithoutCancel(ctx), ss.claim.ID, versions); err != nil {
		return err
	}
	// An evacuated session resumes as soon as it can: on another node once
	// its capture is uploaded, or on this one after vmmd's restart (§7).
	if err := s.store.MarkSandboxPaused(context.WithoutCancel(ctx), ss.claim.ID, ss.claim.LeaseToken, capture, retention, evacuated); err != nil {
		return err
	}
	if leftNode != "" {
		go s.deleteNodeVolume(context.WithoutCancel(ctx), leftNode, ss.claim.AccountID, ss.claim.ID)
	}
	s.actions.remove(ss.claim.ID)
	ss.mu.Lock()
	ss.paused, ss.pausing, ss.lateCaptureID = true, false, ""
	ss.mu.Unlock()
	if evacuated && held != "" {
		// Its room on that node is kept for it: claim it now, not at the poll.
		s.claimWake()
	}
	s.metrics.sandboxPausedIn(s.now().Sub(asked))
	s.metrics.sandboxCaptureDepth(capture.DeltaDepth)
	s.log.Info("agentd: sandbox paused", "sandbox_id", ss.claim.ID, "node", node, "capture_id", captureID,
		"disk_only", capture.DiskOnly, "mem_bytes", p.GetMemBytes(), "pause_ms", p.GetPauseMs())
	return nil
}

// pauseRefused returns a session vmmd did not pause to ready; the next try
// waits sandboxPauseRetry.
func (s *Sandboxes) pauseRefused(ctx context.Context, ss *session, reason string) {
	ss.mu.Lock()
	frozen, pausing := ss.frozen, ss.pausing
	if !pausing {
		// vmmd's answer to the pause agentd stopped waiting for.
		ss.lateCaptureID = ""
		ss.pauseRetryAt = s.now().Add(sandboxPauseRetry)
	}
	ss.mu.Unlock()
	if !pausing {
		s.log.Info("agentd: late sandbox pause refused", "sandbox_id", ss.claim.ID, "reason", reason)
		return
	}
	if err := s.store.CancelSandboxPause(ctx, ss.claim.ID, ss.claim.LeaseToken, frozen); err != nil {
		s.log.Warn("agentd: cancel sandbox pause failed", "sandbox_id", ss.claim.ID, "err", err)
	}
	ss.mu.Lock()
	ss.pausing, ss.captureID = false, ""
	ss.pauseRetryAt = s.now().Add(sandboxPauseRetry)
	ss.mu.Unlock()
	s.log.Info("agentd: sandbox pause refused", "sandbox_id", ss.claim.ID, "reason", reason)
}

// recordAbandoned records, once the stream has ended, every pause of the
// session vmmd never answered to agentd: the one in flight, a late one
// still awaited, and those given up. vmmd may have written their captures,
// so each becomes a used capture the sweep deletes.
func (s *Sandboxes) recordAbandoned(ctx context.Context, ss *session) {
	ss.mu.Lock()
	ids := ss.abandoned
	if !ss.paused {
		if ss.captureID != "" {
			ids = append(ids, ss.captureID)
		}
		if ss.lateCaptureID != "" {
			ids = append(ids, ss.lateCaptureID)
		}
	}
	node := ss.placedNode
	ss.mu.Unlock()
	if node == "" {
		node = "unknown"
	}
	for _, id := range ids {
		mem := state.SnapshotCaptureMemKey(storagekey.SandboxSessionSnapshotNamespace(ss.claim.AccountID), "", id)
		c := agentstore.SandboxCapture{ID: id, NodeID: node, StorageKey: mem, VMStateStorageKey: state.SnapshotVMStateKey(state.Snapshot{StorageKey: mem})}
		if err := s.store.RecordAbandonedSandboxCapture(context.WithoutCancel(ctx), ss.claim.ID, c); err != nil {
			s.log.Warn("agentd: record an abandoned sandbox capture failed", "sandbox_id", ss.claim.ID, "capture_id", id, "err", err)
		}
	}
}

// pauseTimedOut stops waiting for a pause vmmd has not answered: the VM runs
// on, and the capture, should vmmd still finish it, is taken late.
func (s *Sandboxes) pauseTimedOut(ctx context.Context, ss *session) {
	// Recorded first, so a Paused that lands meanwhile is still taken.
	ss.mu.Lock()
	ss.lateCaptureID, ss.lateAsked = ss.captureID, ss.pauseAsked
	ss.mu.Unlock()
	s.pauseRefused(ctx, ss, "timeout")
}

// markResumed records a resumed session on its new VM: restored from its
// capture, or cold-booted when there was none or it could not be restored.
func (s *Sandboxes) markResumed(ctx context.Context, ss *session, placed *scheddpb.AgentRunPlaced, method string) error {
	plan := api.Plan(ss.claim.Plan)
	run := time.Duration(api.SandboxPersistentRunMaxSec[plan.PlanIndex()]) * time.Second
	restored := ss.claim.Resume != nil && method == vmmdWakeRestore
	if ss.ephemeral() && !restored {
		// Booted without what it held it is another session, not this one.
		ss.decide(agentstore.SandboxFailed, sandboxOutcomeEvacuated, "the session's node stopped serving sessions and the session could not be moved")
		return status.Error(codes.Aborted, "a moved session booted without its capture")
	}
	if err := s.store.MarkSandboxResumed(ctx, ss.claim.ID, ss.claim.LeaseToken, placed.GetNodeId(), placed.GetInstance(), !restored, run); err != nil {
		return err
	}
	if ss.clearVolumePins {
		// The writer runs again on current copies: a later loss needs a new
		// acceptance.
		if err := s.store.ClearSandboxVolumePins(ctx, ss.claim.ID); err != nil {
			s.log.Warn("agentd: clear sandbox volume pins failed", "sandbox_id", ss.claim.ID, "err", err)
		}
	}
	ss.mu.Lock()
	if !ss.ephemeral() {
		ss.lease.ExpiresAt = s.now().Add(run)
	}
	if restored && ss.claim.ForkOf == "" {
		ss.restoredFrom = ss.claim.Resume
	}
	asked := ss.pauseAsked
	ss.mu.Unlock()
	source, reason := resumeCold, "no_capture"
	switch {
	case restored && placed.GetNodeId() == ss.claim.Resume.NodeID:
		source, reason = resumeNode, ""
	case restored:
		source, reason = resumeRemote, ""
	case ss.acceptedOlderVolumes:
		reason = coldOlderVolumeAccepted
	case ss.claim.Resume != nil && ss.claim.Resume.DiskOnly:
		reason = coldFilesystemPause
	case ss.claim.Resume != nil:
		reason = "restore_failed"
	}
	s.metrics.sandboxResumed(source, reason, s.now().Sub(asked))
	s.log.Info("agentd: sandbox resumed", "sandbox_id", ss.claim.ID, "node", placed.GetNodeId(), "source", source, "method", method)
	return nil
}

// vmmdWakeRestore is the booted method of a restored VM, as schedd relays
// vmmd's WakeMethod name.
const vmmdWakeRestore = "WAKE_RESTORE"

// startTimes are a fresh session's start instants, booted now.
func (s *Sandboxes) startTimes(ss *session, bootMs int64) sandboxStartTimes {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return sandboxStartTimes{created: ss.claim.CreatedAt, claimed: ss.claimedAt, placed: ss.placedAt,
		booted: s.now(), vmm: time.Duration(bootMs) * time.Millisecond}
}

// sandboxBase is the platform base a session boots in place of the agent
// base: "ubuntu" for an Ubuntu preset session (ADR-20261128180407
// amendment 2), "desktop" for a desktop (ADR-20261124075005 amendment 2),
// empty otherwise. An Ubuntu session admitted through the image path records
// preset "image" and boots its image instead.
func sandboxBase(c agentstore.SandboxClaim) string {
	if (c.Preset == api.SandboxPresetUbuntu || c.Preset == api.SandboxPresetDesktop) && c.ImageKey == "" {
		return c.Preset
	}
	return ""
}

// sandboxStartSource is the source label of a fresh session's start.
func sandboxStartSource(c agentstore.SandboxClaim) string {
	switch {
	case c.CheckpointID != "":
		return "checkpoint"
	case c.ForkOf != "":
		return "fork"
	case c.Browser:
		return "browser"
	case c.StartCmd != "":
		return "template"
	case c.ImageKey != "":
		return "image"
	case sandboxBase(c) != "":
		return "base"
	}
	return "preset"
}

// sandboxStartMethod is the method label: restore from a snapshot or cold.
func sandboxStartMethod(method string) string {
	if method == vmmdWakeRestore {
		return "restore"
	}
	return "cold"
}

// sweepCaptures deletes the objects of consumed pause captures, then their
// rows (ADR-20261122132055 §2: a capture restores once). A capture whose
// node may still be uploading it waits: an upload that landed after the
// delete would leave objects no row names. A moved capture has two nodes that
// may upload it, so finding it stored does not end its wait
// (ADR-20270101161500).
func (s *Sandboxes) sweepCaptures(ctx context.Context) error {
	if s.scfg.Workspaces == nil {
		return nil
	}
	captures, err := s.store.ConsumedSandboxCaptures(ctx, sandboxCaptureSweepBatch)
	if err != nil {
		return err
	}
	var errs []error
	// waiting are captures still uploading; the next sweeps look past them.
	var waiting []string
	defer func() {
		if err := s.store.TouchSandboxCaptures(ctx, waiting); err != nil {
			s.log.Warn("agentd: touch sandbox captures failed", "err", err)
		}
	}()
	for _, c := range captures {
		snap := state.Snapshot{StorageKey: c.StorageKey}
		if s.now().Sub(c.CreatedAt) < sandboxCaptureUploadWindow {
			if c.Moved {
				waiting = append(waiting, c.ID)
				continue
			}
			held, err := s.storeHoldsAll(ctx, captureObjectKeys(c))
			if err != nil {
				errs = append(errs, fmt.Errorf("check capture %s: %w", c.ID, err))
				continue
			}
			if !held {
				waiting = append(waiting, c.ID)
				continue
			}
		}
		var failed bool
		for _, key := range []string{c.StorageKey, c.VMStateStorageKey, state.SnapshotDriveKey(snap), state.SnapshotBackingKey(snap)} {
			if key == "" {
				continue
			}
			if err := s.scfg.Workspaces.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) {
				errs = append(errs, fmt.Errorf("delete capture %s object %s: %w", c.ID, key, err))
				failed = true
			}
		}
		if failed {
			continue
		}
		if err := s.store.DeleteSandboxCapture(ctx, c.ID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// captureObjectKeys are the objects vmmd wrote for a capture: memory,
// vmstate, private drive and the backing identity, or the drive alone for a
// filesystem pause's (ADR-20261224185300).
func captureObjectKeys(c agentstore.SandboxCapture) []string {
	snap := state.Snapshot{StorageKey: c.StorageKey}
	if c.DiskOnly {
		return []string{state.SnapshotDriveKey(snap)}
	}
	keys := []string{c.StorageKey, c.VMStateStorageKey, state.SnapshotDriveKey(snap)}
	if c.HasBacking {
		keys = append(keys, state.SnapshotBackingKey(snap))
	}
	return keys
}

// sweepDurability marks a paused session's durability remote once the
// shared store holds its whole capture (ADR-20261122132055 §2): vmmd writes a
// capture to its node first and uploads it after the pause.
func (s *Sandboxes) sweepDurability(ctx context.Context) error {
	if s.scfg.Workspaces == nil {
		return nil
	}
	captures, err := s.store.NodeOnlySandboxCaptures(ctx, sandboxCaptureSweepBatch)
	if err != nil {
		return err
	}
	var errs []error
	// waiting are captures not uploaded yet; the next sweeps look past them.
	var waiting []string
	defer func() {
		if err := s.store.TouchSandboxCaptures(ctx, waiting); err != nil {
			s.log.Warn("agentd: touch sandbox captures failed", "err", err)
		}
	}()
	for _, c := range captures {
		// A delta capture rebuilds from its bases, so they count too.
		keys := append(captureObjectKeys(c), c.DeltaChainKeys...)
		if c.HasVolume {
			// Another node restores the capture only with the session's
			// volume as the capture left it (ADR-20261122132055 §4).
			if c.VolumeBackupID == "" {
				// The pause could not clone its volume, so it never turns
				// remote; touched like the rest, it never blocks the batch.
				waiting = append(waiting, c.ID)
				continue
			}
			keys = append(keys, volbackup.ManifestKey(c.AccountID, c.SessionID, c.VolumeBackupID))
		}
		held, err := s.storeHoldsAll(ctx, keys)
		if err != nil {
			errs = append(errs, fmt.Errorf("check capture %s: %w", c.ID, err))
			waiting = append(waiting, c.ID)
			continue
		}
		if !held {
			waiting = append(waiting, c.ID)
			continue
		}
		if err := s.store.MarkSandboxCaptureRemote(ctx, c.SessionID, c.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		if c.VolumeBackupID != "" {
			if err := s.store.MarkSandboxVolumeBackupStored(ctx, c.VolumeBackupID); err != nil {
				errs = append(errs, err)
			}
		}
		s.log.Info("agentd: sandbox capture uploaded", "sandbox_id", c.SessionID, "capture_id", c.ID)
	}
	return errors.Join(errs...)
}

// storeHoldsAll reports whether the shared store holds every key.
func (s *Sandboxes) storeHoldsAll(ctx context.Context, keys []string) (bool, error) {
	for _, key := range keys {
		if key == "" {
			return false, nil
		}
		held, supported, err := storage.Exists(ctx, s.scfg.Workspaces, key)
		if !supported {
			rc, getErr := s.scfg.Workspaces.Get(ctx, key)
			if errors.Is(getErr, storage.ErrNotFound) {
				return false, nil
			}
			if getErr != nil {
				return false, getErr
			}
			held, err = true, rc.Close()
		}
		if err != nil || !held {
			return false, err
		}
	}
	return true, nil
}

func (s *Sandboxes) finish(ctx context.Context, claim agentstore.SandboxClaim, end *sessionEnd) {
	s.actions.remove(claim.ID)
	s.endOpenActions(ctx, claim, agentstore.SandboxActionPending, agentstore.SandboxActionRunning)
	if err := s.store.FinishSandbox(context.WithoutCancel(ctx), claim.ID, claim.LeaseToken, end.state, end.code, end.message); err != nil {
		s.log.Warn("agentd: finish sandbox failed", "sandbox_id", claim.ID, "err", err)
		return
	}
	s.log.Info("agentd: sandbox ended", "sandbox_id", claim.ID, "state", end.state, "outcome", end.code)
}

// detachableKind reports whether claim's VM outlives a lost stream for a
// reattach: a persistent session's, and with EphemeralDetach an ephemeral
// one's without a task (ADR-20261122132055 §7 and amendment "adoption
// across a vmmd restart", step 3).
func (s *Sandboxes) detachableKind(claim agentstore.SandboxClaim) bool {
	if claim.Kind == agentstore.SandboxPersistent {
		return true
	}
	return s.scfg.EphemeralDetach && claim.Task == nil
}

// reattachFinal reports a reattach failure no later claim gets past: no VM
// to take over, a session outside the plan, or a schedd or vmmd that booted
// afresh (Internal) or cannot reattach. Anything else (Unavailable,
// Canceled during a restart, a stream that ended cleanly) tries again.
func reattachFinal(code codes.Code) bool {
	switch code {
	case codes.NotFound, codes.Internal, codes.FailedPrecondition, codes.InvalidArgument,
		codes.Unimplemented, codes.DataLoss, codes.PermissionDenied:
		return true
	}
	return false
}

// pauseLost returns a persistent session whose VM ended unexpectedly to
// paused when its volume holds its files; it resumes cold
// (ADR-20261122132055 §4). It reports whether it did.
func (s *Sandboxes) pauseLost(ctx context.Context, claim agentstore.SandboxClaim) bool {
	if claim.Kind != api.SandboxKindPersistent || claim.VolumeGB == 0 {
		return false
	}
	s.actions.remove(claim.ID)
	s.endOpenActions(ctx, claim, agentstore.SandboxActionPending, agentstore.SandboxActionRunning)
	retention := time.Duration(api.SandboxPausedRetentionDays[api.Plan(claim.Plan).PlanIndex()]) * 24 * time.Hour
	paused, err := s.store.PauseLostSandbox(context.WithoutCancel(ctx), claim.ID, claim.LeaseToken, retention)
	if err != nil {
		s.log.Warn("agentd: pause a lost sandbox failed", "sandbox_id", claim.ID, "err", err)
		return false
	}
	if paused {
		s.log.Warn("agentd: sandbox VM lost; paused to resume cold from its volume", "sandbox_id", claim.ID)
	}
	return paused
}

// requeue returns a session that never booted, after a capacity refusal or
// a transport failure before placement.
func (s *Sandboxes) requeue(ctx context.Context, claim agentstore.SandboxClaim, cause error) {
	if claim.Reattach != nil {
		// The session stays ready; its lease lapses and the next claim tries
		// the reattach again (ADR-20261122132055 §7).
		s.log.Info("agentd: sandbox reattach not started", "sandbox_id", claim.ID, "cause", status.Code(cause).String())
		return
	}
	if claim.Resuming {
		s.returnResume(ctx, claim, true, cause, nil)
		return
	}
	if localFork(claim) {
		s.requeueForkElsewhere(ctx, claim, cause)
		return
	}
	if err := s.store.RequeueSandbox(context.WithoutCancel(ctx), claim.ID, claim.LeaseToken); err != nil {
		s.log.Warn("agentd: requeue sandbox failed", "sandbox_id", claim.ID, "err", err)
		return
	}
	s.log.Info("agentd: sandbox requeued", "sandbox_id", claim.ID, "cause", status.Code(cause).String())
}

// localFork reports a fork started before the shared store holds its
// capture: only the capture's node can restore it.
func localFork(claim agentstore.SandboxClaim) bool {
	return claim.ForkOf != "" && claim.Resume != nil && !claim.Resume.Remote && claim.Resume.NodeID != ""
}

// diskOnlyRestored reports a disk-only start that booted by restoring its
// capture's memory: a node that ignored disk_only. Only the first start,
// from the checkpoint's capture, is disk-only; a later resume of the
// session restores its own pause capture, as any resume does.
func diskOnlyRestored(claim agentstore.SandboxClaim, method string) bool {
	return claim.DiskOnly && claim.ForkOf != "" && !claim.Resuming && claim.Reattach == nil && method == vmmdWakeRestore
}

// checkpointWarmthStore reads the nodes that lately started a checkpoint;
// *agentstore.Store implements it.
type checkpointWarmthStore interface {
	SandboxCheckpointWarmth(ctx context.Context, checkpointID, sessionID string, window time.Duration, maxNodes int) (agentstore.SandboxCheckpointWarmth, error)
}

// checkpointWarmth is claim's checkpoint's warm nodes other than its
// capture's node. A failed read prefers the capture's node alone.
func (s *Sandboxes) checkpointWarmth(ctx context.Context, claim agentstore.SandboxClaim) agentstore.SandboxCheckpointWarmth {
	store, ok := s.store.(checkpointWarmthStore)
	if !ok {
		return agentstore.SandboxCheckpointWarmth{}
	}
	w, err := store.SandboxCheckpointWarmth(ctx, claim.CheckpointID, claim.ID,
		time.Duration(api.SandboxCheckpointWarmWindowSec)*time.Second, api.SandboxCheckpointWarmNodesMax+1)
	if err != nil {
		s.log.Warn("agentd: read checkpoint warm nodes", "sandbox_id", claim.ID, "checkpoint_id", claim.CheckpointID, "err", err)
		return agentstore.SandboxCheckpointWarmth{}
	}
	nodes := make([]string, 0, len(w.Nodes))
	for _, n := range w.Nodes {
		if (claim.Resume == nil || n != claim.Resume.NodeID) && len(nodes) < api.SandboxCheckpointWarmNodesMax {
			nodes = append(nodes, n)
		}
	}
	w.Nodes = nodes
	return w
}

// checkpointStartOutcome is how a session from a checkpoint started:
// restored on the capture's node, on a warm node, on another node from the
// shared store, booted from the disk alone because the start asked for that,
// or cold-booted because its memory did not restore.
func checkpointStartOutcome(claim agentstore.SandboxClaim, w agentstore.SandboxCheckpointWarmth, node, method string) string {
	switch outcome := forkStartOutcome(claim, node, method); {
	case outcome == forkRemote && slices.Contains(w.Nodes, node):
		return checkpointStartWarm
	case outcome == forkCold && claim.DiskOnly:
		return checkpointStartDiskOnly
	default:
		return outcome
	}
}

// forkStartOutcome is how a fork started: restored on its capture's node,
// on another from the shared store, or cold-booted.
func forkStartOutcome(claim agentstore.SandboxClaim, node, method string) string {
	switch {
	case method != vmmdWakeRestore || claim.Resume == nil:
		return forkCold
	case node == claim.Resume.NodeID:
		return forkNode
	default:
		return forkRemote
	}
}

// requeueForkElsewhere returns a fork the capture's node did not start to
// the queue, to start on any node once the capture is uploaded.
func (s *Sandboxes) requeueForkElsewhere(ctx context.Context, claim agentstore.SandboxClaim, cause error) {
	if err := s.store.RequeueSandboxForkElsewhere(context.WithoutCancel(ctx), claim.ID, claim.LeaseToken); err != nil {
		s.log.Warn("agentd: requeue sandbox fork failed", "sandbox_id", claim.ID, "err", err)
		return
	}
	s.metrics.forkOutcome(forkRefused, 1)
	s.log.Info("agentd: sandbox fork waits for its capture's upload", "sandbox_id", claim.ID,
		"node", claim.Resume.NodeID, "cause", status.Code(cause).String())
}

// returnResume puts a resume that never booted back to paused.
func (s *Sandboxes) returnResume(ctx context.Context, claim agentstore.SandboxClaim, retry bool, cause error, refused *agentstore.SandboxRefusal) {
	if !retry && claim.Kind != agentstore.SandboxPersistent {
		// An ephemeral session is never left paused (ADR-20270101161500).
		s.finish(ctx, claim, &sessionEnd{agentstore.SandboxFailed, sandboxOutcomeEvacuated, "the session's node stopped serving sessions and the session could not be moved"})
		return
	}
	if err := s.store.ReturnSandboxResume(context.WithoutCancel(ctx), claim.ID, claim.LeaseToken, retry, time.Duration(api.SandboxResumeRetrySec)*time.Second, refused); err != nil {
		s.log.Warn("agentd: return sandbox resume failed", "sandbox_id", claim.ID, "err", err)
		return
	}
	s.log.Info("agentd: sandbox resume returned to paused", "sandbox_id", claim.ID, "retry", retry, "cause", status.Code(cause).String())
}

// recordUsage keeps vmmd's cumulative usage of the session VM
// (ADR-20261027090013 step 11; not billed yet) and counts its growth. A
// failed write is logged: the next record carries the same totals.
func (s *Sandboxes) recordUsage(ctx context.Context, ss *session, u *scheddpb.AgentRunUsage) {
	usage := agentstore.SandboxUsage{Usage: agentstore.Usage{Method: int(u.GetMethod()), Samples: int(u.GetSamples()),
		ExpectedSamples: int(u.GetExpectedSamples()), MeasuredMillis: u.GetMeasuredMs(), PausedMillis: u.GetPausedMs(),
		PrivateMBMillis: u.GetPrivateMbMs(), UnpausedPrivateMBMillis: u.GetUnpausedPrivateMbMs(), BillableMBMillis: u.GetBillableMbMs(),
		PeakPrivateMB: u.GetPeakPrivateMb(), ColdBoot: u.GetColdBoot()}, FrozenMillis: u.GetFrozenMs(), Final: u.GetFinal(),
		Reattached: ss.claim.Reattach != nil}
	ss.mu.Lock()
	prev := ss.usage
	if usage.MeasuredMillis >= prev.MeasuredMillis {
		ss.usage = usage
	}
	ss.mu.Unlock()
	if usage.MeasuredMillis >= prev.MeasuredMillis {
		s.metrics.sandboxUsed(prev, usage)
	}
	if _, err := s.store.RecordSandboxUsage(ctx, ss.claim.ID, ss.claim.LeaseToken, usage); err != nil {
		s.log.Warn("agentd: record sandbox usage", "sandbox_id", ss.claim.ID, "err", err)
	}
	s.recordTelemetry(ctx, ss, u.GetReading())
}

// recordTelemetry queues the session's reading for the account's
// OpenTelemetry destinations, if it has any (ADR-20261226103000 §2). A
// failed write loses one minute's reading, never the session.
func (s *Sandboxes) recordTelemetry(ctx context.Context, ss *session, r *scheddpb.SandboxReading) {
	if r == nil {
		return
	}
	if _, err := s.store.RecordSandboxTelemetry(ctx, ss.claim.ID, ss.claim.LeaseToken, agentstore.SandboxReading{At: r.GetAt().AsTime(),
		StartedAt: r.GetStartedAt().AsTime(), CPUPercent: r.GetCpuPercent(), CPUPeakPercent: r.GetCpuPeakPercent(), VCPUs: int(r.GetVcpus()),
		MemoryBytes: r.GetMemoryBytes(), MemoryLimitBytes: r.GetMemoryLimitBytes(), DiskUsedBytes: r.GetDiskUsedBytes(),
		DiskTotalBytes: r.GetDiskTotalBytes(), ReceivedBytes: r.GetReceivedBytes(), SentBytes: r.GetSentBytes(),
		CPUMissing: r.GetCpuMissing(), MemoryMissing: r.GetMemoryMissing()}); err != nil {
		s.log.Warn("agentd: record sandbox telemetry", "sandbox_id", ss.claim.ID, "err", err)
	}
}

// recordDomains keeps vmmd's domain log for the session
// (ADR-20261117091026 §4). The log is best-effort: a failed write is
// logged, never fatal to the session.
func (s *Sandboxes) recordDomains(ctx context.Context, ss *session, f *scheddpb.SandboxRunWebDomains) {
	entries := make([]agentstore.SandboxDomain, 0, len(f.GetDomains()))
	for _, d := range f.GetDomains() {
		entries = append(entries, agentstore.SandboxDomain{Domain: d.GetDomain(), Refused: d.GetRefused(), FirstSeen: time.UnixMilli(d.GetAtUnixMs())})
	}
	if _, err := s.store.RecordSandboxDomains(ctx, ss.claim.ID, ss.claim.LeaseToken, api.Plan(ss.claim.Plan), entries); err != nil {
		s.log.Warn("agentd: record sandbox domains", "sandbox_id", ss.claim.ID, "err", err)
	}
}

// sandboxTaskTimeout is a task's command timeout on its plan.
func sandboxTaskTimeout(claim agentstore.SandboxClaim) time.Duration {
	plan := api.Plan(claim.Plan)
	if !plan.Valid() {
		return 0
	}
	return time.Duration(api.SandboxTaskTimeoutSec[plan.PlanIndex()]) * time.Second
}

// sandboxTaskToProto is a claim's task as vmmd runs it, or nil.
func sandboxTaskToProto(claim agentstore.SandboxClaim) *scheddpb.SandboxRunTask {
	if claim.Task == nil {
		return nil
	}
	return &scheddpb.SandboxRunTask{Kind: claim.Task.Kind, Url: claim.Task.URL, MaxChars: int32(claim.Task.MaxChars),
		TimeoutMs: sandboxTaskTimeout(claim).Milliseconds(), MaxOutputBytes: int64(api.SandboxTaskOutputMaxBytes)}
}

// finishTask records a sandbox task's end and closes its session
// (ADR-20261116182615 §3). A command that ran is task_done whatever its exit
// code, which the result carries; one that could not run is task_failed.
func (s *Sandboxes) finishTask(ctx context.Context, ss *session, d *scheddpb.SandboxRunTaskDone, send func(*scheddpb.SandboxRunRequest) error) error {
	if ss.claim.Task == nil {
		return nil
	}
	if err := s.store.RecordSandboxTaskResult(ctx, ss.claim.ID, ss.claim.LeaseToken, int(d.GetExitCode()), d.GetOutput()); err != nil {
		return err
	}
	state, code, message := agentstore.SandboxClosed, sandboxOutcomeTaskDone, ""
	switch {
	case d.GetError() != "":
		state, code, message = agentstore.SandboxFailed, sandboxOutcomeTaskFailed, "the task could not run"
	case d.GetTimedOut():
		state, code, message = agentstore.SandboxFailed, sandboxOutcomeTaskFailed, "the task's command timed out"
	}
	if ss.decide(state, code, message) {
		_ = send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_Close{Close: &scheddpb.SandboxRunClose{}}})
	}
	return nil
}
