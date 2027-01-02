package agents

// Sandbox session lifecycle (ADR-20261027090013 §1, ADR-20261027090014):
// the transitions agentd owns. A replica claims a queued session under a
// lease, as it claims runs, and the session counts against the account's
// agent concurrency from then until it ends.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxClaim is a session a replica holds.
type SandboxClaim struct {
	ID        string
	AccountID string
	// NetworkAppliedRevision is the network revision the session's VM last
	// applied (ADR-20261210094342 §3): what a reattached VM still runs. A
	// booted VM runs SandboxLease.NetworkRevision as of the claim.
	NetworkAppliedRevision int64
	// EgressProxyID and EgressProxySealed are a web session's customer
	// egress proxy, its URL sealed to the fleet recipient
	// (ADR-20261202083459 §1). An id without a sealed URL is a proxy
	// deleted since: the session must not start.
	EgressProxyID     string
	EgressProxySealed []byte
	// StaticEgress is the session's static egress, "shared" or "dedicated"
	// (ADR-20261220090000 §1); empty runs on any node.
	StaticEgress string
	// CredentialsSealed and CredentialsSet are the session's brokered
	// credentials, sealed by apid; vmmd opens them (ADR-20261208174206 §6).
	CredentialsSealed []byte
	CredentialsSet    string
	Plan              string
	RAMMB             int
	// Network is the session's network mode (ADR-20261027090013 §6).
	Network string
	// WorkspaceKey is the archive of the persisted workspace the session
	// starts from; WorkspaceMissing marks one whose snapshot is gone.
	WorkspaceKey     string
	WorkspaceMissing bool
	// ImageKey is the seller image's artifact (drive1) in the artifact
	// store; ImageMissing marks a session from an image that is no longer
	// ready. A preset session has neither.
	ImageKey        string
	ImageMissing    bool
	TemplateBuildID string
	// StartCmd, ReadyCmd and ReadyTimeout are a template session's
	// commands; empty for any other session.
	StartCmd     string
	ReadyCmd     string
	ReadyTimeout time.Duration
	// EgressAllow and EgressDeny are the session's web-mode domain policy
	// (ADR-20261117091026 §3); empty is none.
	EgressAllow []string
	EgressDeny  []string
	// Browser boots a preset session with the sandbox browser running
	// (ADR-20261116182615 §1).
	Browser bool
	// DesktopResolution is a desktop session's screen, WIDTHxHEIGHT:
	// agentd starts the desktop at it (ADR-20261124075005 §2).
	DesktopResolution string
	// Record records the session's browser (ADR-20261201081510 §2).
	Record bool
	// Exec marks a session gregale_sandbox opened: it takes exec and file
	// actions (ADR-20261207200000 §2).
	Exec bool
	// Locale is the session's locale, timezone and location
	// (ADR-20261204171327 §1): its start commands carry them.
	Locale SessionLocale
	// Device is the browser session's device (ADR-20261205144118 §1): its
	// start command carries it.
	Device SessionDevice
	// CaptureBodies keeps bodies in the browser's network capture
	// (ADR-20261206083500 §3); its start command carries it.
	CaptureBodies bool
	// PaymentFrames lets the browser's agents type into payment providers'
	// frames (ADR-20261128180713 §4); its start command carries it.
	PaymentFrames bool
	// SignedRequests has the browser sign its requests (ADR-20261226130000).
	SignedRequests bool
	// Dialogs is how the browser answers its pages' JavaScript dialogs
	// (ADR-20261206152828 §2), "" for auto; its start command carries it.
	Dialogs string
	// RequestRules is the browser's effective request rule list
	// (ADR-20261214102716 §3), nil for none; its start command carries it.
	RequestRules []api.SandboxBrowserRequestRule
	// RequestRulesRevision is RequestRules' revision; the guest starts at it,
	// so an older live change does not replace them.
	RequestRulesRevision int64
	// Docker starts a Docker Engine in the session before it is ready
	// (ADR-20261207161113 §3).
	Docker bool
	// Task is the session's sandbox task, if it is one
	// (ADR-20261116182615 §3).
	Task *SandboxTask
	// Kind is SandboxEphemeral or SandboxPersistent; VCPU is a persistent
	// session's vCPUs, 0 for the plan's default (ADR-20261122132055 §5).
	Kind string
	VCPU int
	// Resume is the capture a paused persistent session resumes from, when
	// the claim resumed one (ADR-20261122132055 §2). A resume without a live
	// capture has Resuming set and Resume nil: it cold-boots.
	Resuming bool
	Resume   *SandboxCapture
	// VolumeGB is a persistent session's workspace volume size (0: none)
	// and VolumeBackupID its newest backup (ADR-20261122132055 §4).
	VolumeGB       int
	VolumeBackupID string
	// VolumeNodeID holds the volume's newest copy; VolumeStoredBackupID is
	// its newest backup the shared store holds.
	VolumeNodeID         string
	VolumeStoredBackupID string
	// Reattach is the running VM a detached persistent session's claim takes
	// over (ADR-20261122132055 §7), nil for any other claim; Frozen marks
	// one that was frozen.
	Reattach *SandboxPlacement
	Frozen   bool
	// ForkOf is a fork's source session (ADR-20261122132055 §3): Resume is
	// the source's capture, which the shared store holds, and the volume
	// restores from the source's backup VolumeBackupID.
	ForkOf string
	// CheckpointID: the session starts from a checkpoint
	// (ADR-20261209094558 §1.4); it restores as a fork does.
	CheckpointID string
	// DiskOnly: the session boots its checkpoint's captured disk without
	// the memory (ADR-20261218142233 §5).
	DiskOnly   bool
	LeaseToken string
	// CreatedAt is when apid admitted the session: the start of its
	// sandbox_session_start_seconds queue stage (ADR-20261128180407).
	CreatedAt time.Time
	// Preset is the session's preset as apid admitted it: an agent preset,
	// "ubuntu" for the Ubuntu base, or "image"/"template".
	Preset string
	SandboxLease
}

// SandboxCapture is a persistent session's pause capture
// (ADR-20261122132055 §2): its objects, the Firecracker version and size,
// and the node it was taken on.
type SandboxCapture struct {
	ID                string
	NodeID            string
	StorageKey        string
	VMStateStorageKey string
	FCVersion         string
	MemBytes          int64
	VMStateBytes      int64
	// HasBacking: the capture's backing identity was written (ADR-510).
	HasBacking bool
	// DiskOnly: the capture holds the private drive alone
	// (ADR-20261224185300): it boots cold, and has no other object.
	DiskOnly bool
	// Remote: the shared store holds the whole capture (durability
	// remote), so any node can restore it; otherwise only NodeID can.
	Remote bool
	// SessionID and AccountID are the capture's session, in a durability
	// check.
	SessionID string
	AccountID string
	// CreatedAt is when the capture was recorded, in the consumed sweep.
	CreatedAt time.Time
	// VolumeBackupID is the session's volume backup as the capture left it;
	// HasVolume marks a session with a volume, whose capture is remote only
	// with that backup.
	VolumeBackupID string
	HasVolume      bool
	// NamedVersions are the versions a fork capture took of the named
	// volumes its session writes (ADR-20261227150000 §4).
	NamedVersions []SandboxNamedVolumeVersionRef
	// DeltaBase is the capture whose memory this one's went up as a delta
	// against, "" for a whole image; DeltaDepth is its place in the chain
	// and DeltaChainKeys the mem keys of every base, nearest first, the
	// shared store must hold too (ADR-20261122132055 memory delta
	// amendment).
	DeltaBase      string
	DeltaDepth     int
	DeltaChainKeys []string
	// Moved: a live move carried the capture to NodeID, so that node and the
	// one that took it may each still upload it (ADR-20270101161500).
	Moved bool
}

// SandboxLease is what a renewal reports: the fields apid may change while
// agentd holds the session.
type SandboxLease struct {
	CloseRequested bool
	// CloseCode and CloseMessage are the outcome a requested close records:
	// a revoked key's or exhausted budget's reason, "" for an ordinary close
	// (ADR-20261209153953 amendment 1).
	CloseCode, CloseMessage string
	// PauseRequested: apid asked to pause a persistent session.
	PauseRequested bool
	// PauseCutsCalls: the requested pause ends the calls in flight instead of
	// waiting for them, because the account is held for abuse, suspended or
	// waiting for deletion (ADR-20261224160500).
	PauseCutsCalls bool
	// PauseDiskOnly: that pause keeps the disk alone (ADR-20261224185300).
	PauseDiskOnly bool
	// ForkRequested: apid queued forks of the running session and waits for
	// its fork capture (ADR-20261122132055 §3).
	ForkRequested bool
	// CheckpointRequested: apid recorded checkpoints of the running session
	// and waits for their capture (ADR-20261209094558 §1.3).
	CheckpointRequested bool
	// VolumeVersionRequested: apid asked for a version of a named volume the
	// session writes (ADR-20261209094558 §2.3).
	VolumeVersionRequested bool
	IdleTimeout            time.Duration
	ExpiresAt              time.Time
	// RenewedAt is the database's clock at the renewal: a capture or
	// version asked for after it answers every request made by then, with
	// no skew between agentd's clock and apid's rows.
	RenewedAt time.Time
	// NetworkRevision is the session's network policy revision
	// (ADR-20261210094342 §3); agentd sends the VM a newer one.
	NetworkRevision int64
}

// ClaimSandbox moves the oldest claimable queued session to starting under
// token. A session is claimable when its account has fewer live runs and
// sessions than maxLive returns for its plan, the plan's memory has room for
// it (AgentRunMemoryMBPerAccount) and the account is not suspended, held for
// abuse or waiting for deletion (ADR-20261224160500).
func (s *Store) ClaimSandbox(ctx context.Context, owner, token string, ttl time.Duration, maxLive func(plan string) int) (claim SandboxClaim, found bool, err error) {
	var id string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		candidates, err := s.q.ListClaimableSandboxSessions(ctx, tx, claimWindow)
		if err != nil {
			return fmt.Errorf("list claimable sessions: %w", err)
		}
		for _, c := range candidates {
			blocked, err := s.q.SandboxAccountBlocked(ctx, tx, c.AccountID)
			if err != nil {
				return fmt.Errorf("read account status: %w", err)
			}
			if blocked {
				continue
			}
			room, err := s.claimable(ctx, tx, c.AccountID, maxLive, 0)
			if err != nil {
				return err
			}
			if !room.any {
				continue
			}
			// The list read no locks and may be stale: under the account's
			// lock, read its current head and start that one.
			head, err := s.q.ReadClaimableSandboxHead(ctx, tx, c.AccountID)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return fmt.Errorf("read account head: %w", err)
			}
			if !room.fits(int(head.RamMb)) {
				continue
			}
			n, err := s.q.StartSandboxSession(ctx, tx, sqlc.StartSandboxSessionParams{LeaseToken: token, LeaseOwner: owner,
				TtlSeconds: ttl.Seconds(), SessionID: head.ID})
			if err != nil {
				return fmt.Errorf("start session: %w", err)
			}
			if n == 1 {
				id = head.ID
				return s.q.RecordSandboxSessionTurn(ctx, tx, c.AccountID)
			}
		}
		return nil
	})
	if err != nil || id == "" {
		return SandboxClaim{}, false, err
	}
	claim, err = s.readClaim(ctx, id, token)
	return claim, err == nil, err
}

// SandboxPlacement is where a session's VM runs.
type SandboxPlacement struct {
	NodeID     string
	InstanceID string
}

// ClaimDetachedSandbox takes over a running persistent session whose
// replica stopped renewing, within grace of its lease (ADR-20261122132055
// §7): the claim reattaches to its VM. With WithSandboxEphemeralDetach, an
// ephemeral session without a task too.
func (s *Store) ClaimDetachedSandbox(ctx context.Context, owner, token string, ttl, grace time.Duration) (SandboxClaim, bool, error) {
	row, err := s.q.ClaimDetachedSandboxSession(ctx, s.pool, sqlc.ClaimDetachedSandboxSessionParams{LeaseToken: token, LeaseOwner: owner,
		TtlSeconds: ttl.Seconds(), EphemeralDetach: s.ephemeralDetach, GraceSeconds: grace.Seconds()})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxClaim{}, false, nil
	}
	if err != nil {
		return SandboxClaim{}, false, fmt.Errorf("claim detached session: %w", err)
	}
	claim, err := s.readClaim(ctx, row.ID, token)
	if err != nil {
		return SandboxClaim{}, false, err
	}
	claim.Reattach = &SandboxPlacement{NodeID: row.NodeID, InstanceID: row.InstanceID}
	claim.Frozen = row.State == SandboxFrozen
	return claim, true, nil
}

// readClaim reads a session this caller holds under token.
func (s *Store) readClaim(ctx context.Context, id, token string) (SandboxClaim, error) {
	row, err := s.q.GetSandboxSessionClaim(ctx, s.pool, id)
	if err != nil {
		return SandboxClaim{}, fmt.Errorf("read claimed session: %w", err)
	}
	var task *SandboxTask
	if row.TaskKind != "" {
		task = &SandboxTask{Kind: row.TaskKind, URL: row.TaskUrl, MaxChars: int(row.TaskMaxChars)}
	}
	var resume *SandboxCapture
	if row.State == SandboxResuming && row.CaptureID != "" {
		resume = &SandboxCapture{ID: row.CaptureID, NodeID: row.CaptureNodeID, StorageKey: row.CaptureStorageKey,
			VMStateStorageKey: row.CaptureVmstateStorageKey, FCVersion: row.CaptureFcVersion, MemBytes: row.CaptureMemBytes,
			Remote: row.Durability == "remote", DeltaDepth: int(row.CaptureDeltaDepth), DiskOnly: row.CaptureDiskOnly}
	}
	volumeBackup, forkOf := row.VolumeBackupID, ""
	if row.ForkCaptureID != "" {
		// Before the upload only the capture's node holds it (same-node
		// forks, ADR-20261122132055 §3).
		resume = &SandboxCapture{ID: row.CaptureID, NodeID: row.CaptureNodeID, StorageKey: row.CaptureStorageKey,
			VMStateStorageKey: row.CaptureVmstateStorageKey, FCVersion: row.CaptureFcVersion, MemBytes: row.CaptureMemBytes,
			Remote: row.CaptureUploaded, DiskOnly: row.CaptureDiskOnly}
		volumeBackup, forkOf = row.CaptureVolumeBackupID, row.CaptureSessionID
	}
	return SandboxClaim{EgressProxyID: row.EgressProxyID, EgressProxySealed: row.EgressProxySealed, StaticEgress: row.StaticEgress,
		CredentialsSealed: row.CredentialsSealed, CredentialsSet: row.CredentialsSet, ForkOf: forkOf,
		CheckpointID: row.CheckpointID, DiskOnly: row.CheckpointDiskOnly, Kind: row.Kind, VCPU: int(row.Vcpu), Resuming: row.State == SandboxResuming, Resume: resume,
		VolumeGB: int(row.VolumeGb), VolumeBackupID: volumeBackup, VolumeNodeID: row.VolumeNodeID,
		VolumeStoredBackupID: row.VolumeStoredBackupID, ID: row.ID, AccountID: row.AccountID, Plan: row.Plan, RAMMB: int(row.RamMb), Network: row.NetworkMode,
		WorkspaceKey: row.WorkspaceKey, WorkspaceMissing: row.WorkspaceMissing, ImageKey: row.ImageKey,
		ImageMissing: row.FromImage && row.ImageKey == "", TemplateBuildID: row.TemplateBuildID, StartCmd: row.StartCmd, ReadyCmd: row.ReadyCmd,
		ReadyTimeout: time.Duration(row.ReadyTimeoutS) * time.Second, Browser: row.Browser, DesktopResolution: row.DesktopResolution, Record: row.Record, Exec: api.IsSandboxExecActionKind(row.FirstActionKind), Task: task, EgressAllow: row.EgressAllow, EgressDeny: row.EgressDeny, LeaseToken: token,
		CreatedAt: row.CreatedAt.Time.UTC(), Preset: row.Preset,
		Locale:        localeFromRow(row.Locale, row.Timezone, row.GeoLatitude, row.GeoLongitude, row.GeoAccuracyM),
		Device:        deviceFromRow(row.Device, row.ViewportWidth, row.ViewportHeight, row.ViewportScale, row.ViewportMobile, row.UserAgent),
		CaptureBodies: row.BrowserCaptureBodies, PaymentFrames: row.BrowserPaymentFrames, SignedRequests: row.BrowserSignedRequests, Dialogs: row.BrowserDialogs, Docker: row.Docker,
		RequestRules:           claimRequestRules(row.BrowserRequestRules),
		RequestRulesRevision:   row.BrowserRequestRulesRevision,
		NetworkAppliedRevision: row.NetworkAppliedRevision,
		SandboxLease: SandboxLease{CloseRequested: row.CloseRequested, IdleTimeout: time.Duration(row.IdleTimeoutSec) * time.Second,
			ExpiresAt: row.ExpiresAt.Time.UTC(), NetworkRevision: row.NetworkRevision}}, nil
}

// MarkSandboxPlaced records the node schedd placed the session on, before
// it boots (ADR-20261117190000).
func (s *Store) MarkSandboxPlaced(ctx context.Context, id, token, nodeID, instanceID string) error {
	n, err := s.q.MarkSandboxSessionPlaced(ctx, s.pool, sqlc.MarkSandboxSessionPlacedParams{NodeID: nodeID, InstanceID: instanceID, SessionID: id, LeaseToken: token})
	return fenced(n, err, "mark session placed")
}

// MarkSandboxReady records where the session's VM runs and moves it to
// ready.
//
// A browser session restored from a fork's or checkpoint's capture gets a
// request_rules resync action with its stored rules, queued with the ready
// mark (ADR-20261214102716 §3): the restored browser holds the rules of the
// capture's time.
func (s *Store) MarkSandboxReady(ctx context.Context, id, token, nodeID, instanceID string) error {
	return s.markSandboxReady(ctx, id, sqlc.MarkSandboxSessionReadyParams{NodeID: nodeID, InstanceID: instanceID, SessionID: id, LeaseToken: token})
}

// MarkSandboxReadyWithNetwork is MarkSandboxReady that also records what
// SetSandboxNetworkLive and MarkSandboxNetworkApplied would, in the same
// write: a network change made as soon as the session is ready finds both.
func (s *Store) MarkSandboxReadyWithNetwork(ctx context.Context, id, token, nodeID, instanceID string, boot SandboxNetworkBoot, revision int64) error {
	return s.markSandboxReady(ctx, id, sqlc.MarkSandboxSessionReadyParams{NodeID: nodeID, InstanceID: instanceID, SessionID: id, LeaseToken: token,
		NetworkRecorded: true, NetworkLive: boot.Live, NetworkCredentials: boot.Live && boot.Credentials, NetworkIpv6: boot.IPv6,
		NetworkRevision: revision})
}

func (s *Store) markSandboxReady(ctx context.Context, id string, params sqlc.MarkSandboxSessionReadyParams) error {
	resynced := false
	try := func(tx pgx.Tx) error {
		row, err := s.q.MarkSandboxSessionReady(ctx, tx, params)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLeaseLost
		}
		if err != nil {
			return fmt.Errorf("mark session ready: %w", err)
		}
		if !row.Restored || !row.Browser || row.BrowserRequestRulesRevision == 0 {
			return nil
		}
		args := SandboxActionArgs{RequestRules: &api.SandboxBrowserRequestRulesAction{Revision: row.BrowserRequestRulesRevision,
			Rules: claimRequestRules(row.BrowserRequestRules), Resync: true}}
		raw, err := json.Marshal(args)
		if err != nil {
			return fmt.Errorf("encode request rules resync: %w", err)
		}
		if _, err := s.q.InsertSandboxRequestRulesResync(ctx, tx, sqlc.InsertSandboxRequestRulesResyncParams{SessionID: id,
			AccountID: row.AccountID, Args: raw, IdempotencyKey: "request-rules-resync"}); err != nil {
			return fmt.Errorf("queue request rules resync: %w", err)
		}
		resynced = true
		return nil
	}
	err := pgx.BeginFunc(ctx, s.pool, try)
	// An action queued at the same moment took the seq: try again.
	for attempt := 1; attempt < apiActionInsertAttempts && isUniqueViolation(err); attempt++ {
		err = pgx.BeginFunc(ctx, s.pool, try)
	}
	if err == nil && resynced {
		s.nudgeSandboxAction(ctx, db.NotifySandboxActionCreated, id)
	}
	return err
}

// RenewSandbox extends the lease and records the last call agentd has seen.
// ErrLeaseLost: the session is no longer this caller's.
func (s *Store) RenewSandbox(ctx context.Context, id, token string, ttl time.Duration, lastActivity time.Time) (SandboxLease, error) {
	row, err := s.q.RenewSandboxSessionLease(ctx, s.pool, sqlc.RenewSandboxSessionLeaseParams{TtlSeconds: ttl.Seconds(),
		LastActivityAt: pgtype.Timestamptz{Time: lastActivity, Valid: true}, SessionID: id, LeaseToken: token})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxLease{}, ErrLeaseLost
	}
	if err != nil {
		return SandboxLease{}, fmt.Errorf("renew session lease: %w", err)
	}
	return SandboxLease{CloseRequested: row.CloseRequested, CloseCode: row.CloseReasonCode, CloseMessage: row.CloseReasonMessage,
		PauseRequested: row.PauseRequested, PauseDiskOnly: row.PauseDiskOnly, PauseCutsCalls: row.PauseCutsCalls, ForkRequested: row.ForkRequested,
		CheckpointRequested: row.CheckpointRequested, VolumeVersionRequested: row.VolumeVersionRequested,
		IdleTimeout: time.Duration(row.IdleTimeoutSec) * time.Second, ExpiresAt: row.ExpiresAt.Time.UTC(),
		RenewedAt: row.RenewedAt.Time.UTC(), NetworkRevision: row.NetworkRevision}, nil
}

// MarkSandboxResumed moves a resumed session to ready on its new VM
// (ADR-20261122132055 §2), uses up its capture, and sets its next automatic
// pause run from now. cold reports a resume that could not restore the
// capture and cold-booted.
func (s *Store) MarkSandboxResumed(ctx context.Context, id, token, nodeID, instanceID string, cold bool, run time.Duration) error {
	n, err := s.q.MarkSandboxSessionResumed(ctx, s.pool, sqlc.MarkSandboxSessionResumedParams{SessionID: id, LeaseToken: token,
		NodeID: nodeID, InstanceID: instanceID, ResumedCold: cold, RunSeconds: run.Seconds()})
	return fenced(n, err, "mark session resumed")
}

// WarnSandboxExpiring records the end a held session is warned about, which
// publishes sandbox.expiring (ADR-20261224200000 §2). Warning again of the
// same end, or of a session closing or no longer held, publishes nothing.
func (s *Store) WarnSandboxExpiring(ctx context.Context, id, token, reason string, at time.Time) error {
	_, err := s.q.WarnSandboxSessionExpiring(ctx, s.pool, sqlc.WarnSandboxSessionExpiringParams{
		ExpiringAt: pgtype.Timestamptz{Time: at, Valid: true}, Reason: reason, SessionID: id, LeaseToken: token})
	if err != nil {
		return fmt.Errorf("warn sandbox session expiring: %w", err)
	}
	return nil
}

// BeginSandboxPause moves a running persistent session to pausing. moving
// pauses any kind: the session goes to another node (ADR-20270101161500).
func (s *Store) BeginSandboxPause(ctx context.Context, id, token string, moving bool) error {
	n, err := s.q.BeginSandboxSessionPause(ctx, s.pool, sqlc.BeginSandboxSessionPauseParams{SessionID: id, LeaseToken: token, Moving: moving})
	return fenced(n, err, "begin session pause")
}

// CancelSandboxPause returns a pausing session to ready, or frozen: vmmd
// refused the pause and the VM runs on.
func (s *Store) CancelSandboxPause(ctx context.Context, id, token string, frozen bool) error {
	n, err := s.q.CancelSandboxSessionPause(ctx, s.pool, sqlc.CancelSandboxSessionPauseParams{Frozen: frozen, SessionID: id, LeaseToken: token})
	return fenced(n, err, "cancel session pause")
}

// ReturnSandboxResume puts a resume that never booted back to paused, its
// capture kept. retry leaves the resume asked for.
func (s *Store) ReturnSandboxResume(ctx context.Context, id, token string, retry bool, after time.Duration, refused *SandboxRefusal) error {
	p := sqlc.ReturnSandboxSessionResumeParams{Retry: retry, RetrySeconds: after.Seconds(), SessionID: id, LeaseToken: token}
	if refused != nil {
		p.OutcomeCode = pgtype.Text{String: refused.Code, Valid: true}
		p.OutcomeMessage = pgtype.Text{String: refused.Message, Valid: true}
	}
	n, err := s.q.ReturnSandboxSessionResume(ctx, s.pool, p)
	return fenced(n, err, "return session resume")
}

// SandboxRefusal says why a resume did not start; the paused session shows
// it as its outcome until it resumes (ADR-20261207161113 §1).
type SandboxRefusal struct{ Code, Message string }

// TouchSandboxCaptures records that a sweep found these captures not yet
// uploaded, so the next sweeps look at others first.
func (s *Store) TouchSandboxCaptures(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	uuids := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		var u pgtype.UUID
		if err := u.Scan(id); err != nil {
			return fmt.Errorf("touch session captures: %w", err)
		}
		uuids = append(uuids, u)
	}
	if err := s.q.TouchSandboxSessionCaptures(ctx, s.pool, uuids); err != nil {
		return fmt.Errorf("touch session captures: %w", err)
	}
	return nil
}

// RecordAbandonedSandboxCapture records a pause agentd never saw answered
// as a used capture, so the sweep deletes whatever vmmd wrote under its key.
func (s *Store) RecordAbandonedSandboxCapture(ctx context.Context, sessionID string, c SandboxCapture) error {
	if err := s.q.RecordAbandonedSandboxSessionCapture(ctx, s.pool, sqlc.RecordAbandonedSandboxSessionCaptureParams{
		CaptureID: c.ID, SessionID: sessionID, NodeID: c.NodeID, StorageKey: c.StorageKey, VmstateStorageKey: c.VMStateStorageKey}); err != nil {
		return fmt.Errorf("record abandoned session capture: %w", err)
	}
	return nil
}

// MarkSandboxPaused records a pausing session's capture and moves it to
// paused: it holds no lease and no VM, and expires its own paused retention,
// or without one its plan's (retention), from now unless it resumes first. resume asks for its resume at once (an evacuation,
// ADR-20261122132055 §7).
func (s *Store) MarkSandboxPaused(ctx context.Context, id, token string, c SandboxCapture, retention time.Duration, resume bool) error {
	n, err := s.q.MarkSandboxSessionPaused(ctx, s.pool, sqlc.MarkSandboxSessionPausedParams{SessionID: id, LeaseToken: token, ResumeAfter: resume,
		CaptureID: c.ID, NodeID: c.NodeID, StorageKey: c.StorageKey, VmstateStorageKey: c.VMStateStorageKey, FcVersion: c.FCVersion,
		MemBytes: c.MemBytes, VmstateBytes: c.VMStateBytes, HasBacking: c.HasBacking, VolumeBackupID: c.VolumeBackupID, DeltaBase: c.DeltaBase, DiskOnly: c.DiskOnly, Moved: c.Moved,
		RetentionSeconds: retention.Seconds()})
	return fenced(n, err, "mark session paused")
}

// ConsumedSandboxCaptures lists at most limit captures whose objects the
// sweep deletes: used by a resume, or left by a session that ended paused.
func (s *Store) ConsumedSandboxCaptures(ctx context.Context, limit int) ([]SandboxCapture, error) {
	rows, err := s.q.ListConsumedSandboxSessionCaptures(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list consumed session captures: %w", err)
	}
	out := make([]SandboxCapture, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxCapture{ID: r.ID, StorageKey: r.StorageKey, VMStateStorageKey: r.VmstateStorageKey,
			HasBacking: r.HasBacking, DiskOnly: r.DiskOnly, Moved: r.Moved, CreatedAt: r.CreatedAt.Time.UTC()})
	}
	return out, nil
}

// NodeOnlySandboxCaptures lists at most limit live captures of paused
// sessions whose durability is still node.
func (s *Store) NodeOnlySandboxCaptures(ctx context.Context, limit int) ([]SandboxCapture, error) {
	rows, err := s.q.ListNodeOnlySandboxCaptures(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list node-only session captures: %w", err)
	}
	out := make([]SandboxCapture, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxCapture{ID: r.ID, SessionID: r.SessionID, AccountID: r.AccountID, StorageKey: r.StorageKey,
			VMStateStorageKey: r.VmstateStorageKey, HasBacking: r.HasBacking, VolumeBackupID: r.VolumeBackupID, HasVolume: r.HasVolume,
			DiskOnly: r.DiskOnly, DeltaChainKeys: r.DeltaChainKeys})
	}
	return out, nil
}

// MarkSandboxCaptureRemote records that the shared store holds a paused
// session's whole capture: its durability is remote, and any node resumes
// it. A session that resumed or ended meanwhile is left alone.
func (s *Store) MarkSandboxCaptureRemote(ctx context.Context, sessionID, captureID string) error {
	if _, err := s.q.MarkSandboxCaptureRemote(ctx, s.pool, sqlc.MarkSandboxCaptureRemoteParams{SessionID: sessionID, CaptureID: captureID}); err != nil {
		return fmt.Errorf("mark session capture remote: %w", err)
	}
	return nil
}

// DeleteSandboxCapture removes a consumed capture's row once its objects are
// gone.
func (s *Store) DeleteSandboxCapture(ctx context.Context, id string) error {
	if _, err := s.q.DeleteSandboxSessionCapture(ctx, s.pool, id); err != nil {
		return fmt.Errorf("delete session capture: %w", err)
	}
	return nil
}

// SetSandboxFrozen moves a live session between ready and frozen.
func (s *Store) SetSandboxFrozen(ctx context.Context, id, token string, frozen bool) error {
	n, err := s.q.SetSandboxSessionFrozen(ctx, s.pool, sqlc.SetSandboxSessionFrozenParams{Frozen: frozen, SessionID: id, LeaseToken: token})
	return fenced(n, err, "set session frozen")
}

// RequeueSandbox returns a starting session, which has no VM, to the queue.
func (s *Store) RequeueSandbox(ctx context.Context, id, token string) error {
	n, err := s.q.RequeueSandboxSession(ctx, s.pool, sqlc.RequeueSandboxSessionParams{SessionID: id, LeaseToken: token})
	return fenced(n, err, "requeue session")
}

// PauseLostSandbox returns a held persistent session whose VM ended
// unexpectedly to paused without a capture, kept for retention: its volume
// holds its files, so it resumes cold (ADR-20261122132055 §4). It reports
// false for a session with no volume, which FinishSandbox ends instead.
func (s *Store) PauseLostSandbox(ctx context.Context, id, token string, retention time.Duration) (bool, error) {
	n, err := s.q.PauseLostSandboxSession(ctx, s.pool, sqlc.PauseLostSandboxSessionParams{RetentionSeconds: retention.Seconds(),
		SessionID: id, LeaseToken: token})
	if err != nil {
		return false, fmt.Errorf("pause lost session: %w", err)
	}
	return n == 1, nil
}

// RequeueSandboxForkElsewhere puts a fork its capture's node refused back in
// the queue to start on any node once the shared store holds the capture.
func (s *Store) RequeueSandboxForkElsewhere(ctx context.Context, id, token string) error {
	n, err := s.q.RequeueSandboxForkElsewhere(ctx, s.pool, sqlc.RequeueSandboxForkElsewhereParams{SessionID: id, LeaseToken: token})
	return fenced(n, err, "requeue fork elsewhere")
}

// FinishSandbox ends a held session in state, one of SandboxClosed,
// SandboxExpired and SandboxFailed, with its outcome.
func (s *Store) FinishSandbox(ctx context.Context, id, token, state, code, message string) error {
	if !SandboxTerminal(state) {
		return fmt.Errorf("finish session: %q is not a terminal state", state)
	}
	n, err := s.q.FinishSandboxSession(ctx, s.pool, sqlc.FinishSandboxSessionParams{State: state, OutcomeCode: code,
		OutcomeMessage: optText(message), SessionID: id, LeaseToken: token})
	return fenced(n, err, "finish session")
}

// ExpireSandboxLeases queues expired starting sessions again, pauses
// expired persistent ones with a volume and fails the other expired live
// ones, whose VM ended with their replica's stream, and expires queued
// sessions past their end.
func (s *Store) ExpireSandboxLeases(ctx context.Context) (requeued, failed, expired int64, err error) {
	// Before anything pauses: a paused session no longer holds its image's
	// job (ADR-20261227171500 §6).
	if _, err := s.q.PinPersistentSandboxImages(ctx, s.pool); err != nil {
		return 0, 0, 0, fmt.Errorf("pin persistent sessions' images: %w", err)
	}
	if requeued, err = s.q.RequeueExpiredStartingSandboxSessions(ctx, s.pool); err != nil {
		return 0, 0, 0, fmt.Errorf("requeue expired sessions: %w", err)
	}
	// A lost resume goes back to paused and resumes on the next claim
	// (ADR-20261122132055 §2).
	returned, err := s.q.ReturnExpiredResumingSandboxSessions(ctx, s.pool)
	if err != nil {
		return requeued, 0, 0, fmt.Errorf("return expired resumes: %w", err)
	}
	requeued += returned
	// A persistent session with a volume lost its VM, not its files: once
	// the reattach grace is over it goes back to paused and resumes cold
	// (ADR-20261122132055 §4, §7).
	plans := make([]string, 0, len(api.SandboxPausedRetentionDays))
	days := make([]int32, 0, len(api.SandboxPausedRetentionDays))
	for _, p := range []api.Plan{api.PlanFree, api.PlanHobby, api.PlanPro, api.PlanScale} {
		plans = append(plans, string(p))
		days = append(days, int32(api.SandboxPausedRetentionDays[p.PlanIndex()])) //nolint:gosec // G115: days of retention.
	}
	grace := float64(api.SandboxReattachGraceSec)
	paused, err := s.q.PauseExpiredPersistentSandboxSessions(ctx, s.pool, sqlc.PauseExpiredPersistentSandboxSessionsParams{
		RetentionDays: days, Plans: plans, GraceSeconds: grace})
	if err != nil {
		return requeued, 0, 0, fmt.Errorf("pause expired persistent sessions: %w", err)
	}
	requeued += paused
	if failed, err = s.q.FailExpiredLiveSandboxSessions(ctx, s.pool, sqlc.FailExpiredLiveSandboxSessionsParams{
		EphemeralDetach: s.ephemeralDetach, GraceSeconds: grace}); err != nil {
		return requeued, 0, 0, fmt.Errorf("fail expired sessions: %w", err)
	}
	if expired, err = s.q.ExpireQueuedSandboxSessions(ctx, s.pool); err != nil {
		return requeued, failed, 0, fmt.Errorf("expire queued sessions: %w", err)
	}
	if _, err := s.q.CapUnpaidPausedSandboxSessions(ctx, s.pool, sqlc.CapUnpaidPausedSandboxSessionsParams{
		CapSeconds: float64(api.SandboxUnpaidPausedRetentionDays * 24 * 60 * 60), Plans: plansWithoutPersistent()}); err != nil {
		return requeued, failed, expired, fmt.Errorf("cap unpaid paused sessions: %w", err)
	}
	// A paused session ends without a VM: closed when asked, expired past its
	// retention; its capture is left for the capture sweep.
	ended, err := s.q.EndPausedSandboxSessions(ctx, s.pool)
	if err != nil {
		return requeued, failed, expired, fmt.Errorf("end paused sessions: %w", err)
	}
	expired += int64(len(ended))
	// A queued session whose seller image cannot be had fails instead of
	// waiting out its lifetime.
	unavailable, err := s.q.FailImageUnavailableSandboxSessions(ctx, s.pool)
	if err != nil {
		return requeued, failed, expired, fmt.Errorf("fail sessions without their image: %w", err)
	}
	failed += unavailable
	if err := s.endActionsOfEndedSessions(ctx); err != nil {
		return requeued, failed, expired, err
	}
	return requeued, failed, expired, nil
}

// plansWithoutPersistent are the plans that run no persistent sessions.
func plansWithoutPersistent() []string {
	var out []string
	for _, p := range []api.Plan{api.PlanFree, api.PlanHobby, api.PlanPro, api.PlanScale} {
		if api.SandboxPersistentMax[p.PlanIndex()] == 0 {
			out = append(out, string(p))
		}
	}
	return out
}

// claimRequestRules is a claimed session's effective request rule list. A
// stored list that does not decode boots without rules rather than not at
// all: apid checked it, so this is a store bug, and the session's reads
// still show the stored list.
func claimRequestRules(raw []byte) []api.SandboxBrowserRequestRule {
	var r api.SandboxBrowserRequestRules
	if len(raw) == 0 || json.Unmarshal(raw, &r) != nil {
		return nil
	}
	return r.Effective()
}
