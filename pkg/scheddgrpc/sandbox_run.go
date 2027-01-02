package scheddgrpc

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/google/uuid"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SandboxRunner is the sched.AgentRunner surface RunSandbox uses.
type SandboxRunner interface {
	RunSandbox(ctx context.Context, a sched.SandboxAdmission, placed func(sched.AgentRunPlacement) error, hooks sched.SandboxHooks, control <-chan sched.SandboxControl) error
	// DeleteSandboxVolume removes a session's volume from one node
	// (ADR-20261122132055 §4).
	DeleteSandboxVolume(ctx context.Context, nodeID, accountID, sandboxID string) (bool, error)
	// WriteSandboxVolumeFiles has a node write uploaded files into a new
	// version of a named volume (ADR-20261228053000 §3).
	WriteSandboxVolumeFiles(ctx context.Context, w sched.SandboxVolumeWrite) (nodeID string, resp *vmmdpb.WriteSandboxVolumeFilesResponse, err error)
	// PlaceSandboxVolumeWrite picks the nodes such a write may ask.
	PlaceSandboxVolumeWrite(ctx context.Context, preferred string) (nodeIDs []string, err error)
	// CopySandboxCapture has the other agent nodes fetch a session capture
	// (ADR-20261218142233 §8).
	CopySandboxCapture(ctx context.Context, c sched.SandboxCaptureCopy) (sched.SandboxCaptureCopied, error)
}

// WithSandboxRunner serves RunSandbox (ADR-20261027090013 §4). Without it,
// or with a nil runner, RunSandbox answers Unimplemented.
func (s *Server) WithSandboxRunner(runner SandboxRunner) *Server {
	s.sandboxRuns = runner
	return s
}

// RunSandbox admits one sandbox session and keeps its VM for the stream's
// life. A placed session boots only after agentd's proceed frame; an error
// before proceed means nothing booted, so agentd may queue it again.
func (s *Server) RunSandbox(stream scheddpb.Schedd_RunSandboxServer) error {
	const op = "RunSandbox"
	started := time.Now()
	var opErr error
	defer func() { s.ops.Observe(op, time.Since(started), opErr) }()
	if s.sandboxRuns == nil {
		opErr = status.Error(codes.Unimplemented, "schedd sandbox sessions are not enabled")
		return opErr
	}
	first, err := stream.Recv()
	if err != nil {
		opErr = err
		return err
	}
	start := first.GetStart()
	if start == nil {
		opErr = status.Error(codes.InvalidArgument, "the first frame must be start")
		return opErr
	}
	admission := sched.SandboxAdmission{SandboxID: start.GetSandboxId(), AccountID: start.GetAccountId(), Plan: api.Plan(start.GetPlan()),
		RAMMB: int(start.GetRamMb()), VCPU: int(start.GetVcpu()), CPUMillicores: int(start.GetCpuMillicores()),
		Network: start.GetNetworkMode(), WorkspaceKey: start.GetWorkspaceKey(), ImageKey: start.GetImageKey(),
		PinnedTemplateBuild: start.GetPinnedTemplateBuild(),
		StartCmd:            start.GetStartCmd(), ReadyCmd: start.GetReadyCmd(), ReadyTimeout: time.Duration(start.GetReadyTimeoutMs()) * time.Millisecond,
		Browser: start.GetBrowser(), BrowserProfile: browserProfileFromProto(start.GetBrowserProfile()),
		BrowserRecording: browserRecordingFromProto(start.GetBrowserRecording()), Task: sandboxTaskFromProto(start.GetTask()),
		EgressAllow: start.GetEgressAllow(), EgressDeny: start.GetEgressDeny(), WebDomainLog: start.GetWebDomainLog(), TrafficLog: start.GetTrafficLog(),
		UploadReport: start.GetUploadReport(), UploadLimitBytes: start.GetUploadLimitBytes(), UploadSentBytes: start.GetUploadSentBytes(),
		Persistent: start.GetPersistent(), Base: start.GetBase(),
		EgressProxyID: start.GetEgressProxyId(), EgressProxySealed: start.GetEgressProxySealed(), StaticEgress: start.GetStaticEgress(),
		CredentialsSealed: start.GetCredentialsSealed(), CredentialsSet: start.GetCredentialsSet(),
		Locale: sandboxLocaleFromProto(start.GetLocale()), Device: sandboxDeviceFromProto(start.GetDevice()),
		CaptureBodies: start.GetBrowserCaptureBodies(), PaymentFrames: start.GetBrowserPaymentFrames(), SignedRequests: start.GetBrowserSignedRequests(), Dialogs: start.GetBrowserDialogs(), RequestRules: start.GetBrowserRequestRules(), Docker: start.GetDocker(), PrivateDomains: start.GetPrivateDomains(),
		Volume: sched.SandboxVolume{GB: int(start.GetVolumeGb()), BackupID: start.GetVolumeBackupId(),
			BackupEvery: time.Duration(start.GetVolumeBackupIntervalMs()) * time.Millisecond,
			NodeID:      start.GetVolumeNodeId(), StoredBackupID: start.GetVolumeStoredBackupId(),
			SourceSandboxID: start.GetVolumeSourceSandboxId()},
		NamedVolumes: namedVolumesFromProto(start.GetNamedVolumes())}
	if r := start.GetReattach(); r != nil {
		admission.Reattach = &sched.SandboxReattach{NodeID: r.GetNodeId(), Instance: r.GetInstance()}
	}
	if r := start.GetResume(); r != nil {
		admission.Resume = &sched.SandboxResume{NodeID: r.GetNodeId(), RequireNode: r.GetRequireNode(), Fork: r.GetFork(),
			ForkedFrom: r.GetForkedFrom(), DiskOnly: r.GetDiskOnly(), WarmNodeIDs: r.GetWarmNodeIds(), Snapshot: sched.AgentRunSnapshot{StorageKey: r.GetStorageKey(),
				VMStateStorageKey: r.GetVmstateStorageKey(), FCVersion: r.GetFcVersion(), MemBytes: r.GetMemBytes()}}
	}
	ctx := stream.Context()
	var sendMu sync.Mutex
	send := func(ev *scheddpb.SandboxRunEvent) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		return stream.Send(ev)
	}
	frames := watchSandboxFrames(ctx, stream)
	placed := func(p sched.AgentRunPlacement) error {
		if err := send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Placed{Placed: &scheddpb.AgentRunPlaced{Instance: p.Instance, NodeId: p.NodeID}}}); err != nil {
			return err
		}
		// Nothing boots until agentd has recorded where the session runs.
		select {
		case <-frames.proceed:
			return nil
		case <-frames.ended:
			return errAgentRunNotProceeded
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	hooks := sched.SandboxHooks{
		Booted: func(_ context.Context, b sched.SandboxBooted) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Booted{Booted: &scheddpb.AgentRunBooted{Method: b.Method,
				BootMs: b.BootMs, Actions: b.Actions, EgressPolicy: b.EgressPolicy, EgressProxy: b.EgressProxy, Reattached: b.Reattached, Base: b.Base,
				CredentialBroker: b.CredentialBroker, NetworkUpdate: b.NetworkUpdate, CredentialsUpdate: b.CredentialsUpdate, Ipv6: b.IPv6, UploadLimit: b.UploadLimit}}})
		},
		Activity: func(_ context.Context, a sched.SandboxActivity) error {
			ev := &scheddpb.SandboxRunActivity{CallsInFlight: int32(a.CallsInFlight)}
			if !a.LastCallEnded.IsZero() {
				ev.LastCallEndedUnixMs = a.LastCallEnded.UnixMilli()
			}
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Activity{Activity: ev}})
		},
		Frozen: func(context.Context) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Frozen{Frozen: &scheddpb.SandboxRunFrozen{}}})
		},
		FreezeRefused: func(_ context.Context, reason string) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_FreezeRefused{FreezeRefused: &scheddpb.SandboxRunFreezeRefused{Reason: reason}}})
		},
		Thawed: func(context.Context) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Thawed{Thawed: &scheddpb.SandboxRunThawed{}}})
		},
		PersistRequested: func(_ context.Context, r sched.SandboxPersistRequest) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_PersistRequested{
				PersistRequested: persistRequestToProto(r)}})
		},
		PersistDone: func(_ context.Context, d sched.SandboxPersistDone) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_PersistDone{PersistDone: &scheddpb.SandboxRunPersistDone{
				RequestId: d.RequestID, SnapshotId: d.SnapshotID, Bytes: d.Bytes, Sha256: d.SHA256, Failed: d.Failed, SealedKey: d.SealedKey, UnpackedBytes: d.UnpackedBytes,
				Sealed: d.Sealed}}})
		},
		Usage: func(_ context.Context, u sched.AgentRunUsage) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Usage{Usage: agentRunUsageToProto(u)}})
		},
		ActionDone: func(_ context.Context, d sched.SandboxActionDone) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_ActionDone{ActionDone: &scheddpb.SandboxRunActionDone{
				ActionId: d.ActionID, ExitCode: int32(d.ExitCode), Output: d.Output, TimedOut: d.TimedOut, Truncated: d.Truncated,
				Error: d.Error, ScreenshotBytes: d.ScreenshotBytes, PdfBytes: d.PDFBytes}}})
		},
		TaskDone: func(_ context.Context, d sched.SandboxTaskDone) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_TaskDone{TaskDone: &scheddpb.SandboxRunTaskDone{
				ExitCode: int32(d.ExitCode), Output: d.Output, TimedOut: d.TimedOut, Truncated: d.Truncated, Error: d.Error}}})
		},
		Paused: func(_ context.Context, p sched.SandboxPaused) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Paused{Paused: &scheddpb.SandboxRunPaused{
				StorageKey: p.Snapshot.StorageKey, VmstateStorageKey: p.Snapshot.VMStateStorageKey, FcVersion: p.Snapshot.FCVersion,
				MemBytes: p.Snapshot.MemBytes, VmstateBytes: p.VMStateBytes, PauseMs: p.PauseMs, HasBacking: p.HasBacking,
				VolumeBackupId: p.VolumeBackupID, DeltaBaseKey: p.DeltaBaseKey, DiskOnly: p.DiskOnly}}})
		},
		VolumeBackup: func(_ context.Context, b sched.SandboxVolumeBackup) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_VolumeBackup{VolumeBackup: &scheddpb.SandboxRunVolumeBackup{
				BackupId: b.ID, SizeBytes: b.SizeBytes, DataChunks: int32(b.DataChunks), UploadedBytes: b.UploadedBytes, //nolint:gosec // G115: a volume's chunk count.
				BackupMs: b.BackupMs, Incremental: b.Incremental, NamedVolumeId: b.NamedVolumeID, Final: b.Final, Requested: b.Requested,
				Pause: b.Pause}}})
		},
		PauseRefused: func(_ context.Context, reason string) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_PauseRefused{PauseRefused: &scheddpb.SandboxRunPauseRefused{Reason: reason}}})
		},
		Forked: func(_ context.Context, f sched.SandboxForked) error {
			var named []*scheddpb.SandboxRunForkVolumeVersion
			for _, v := range f.NamedVersions {
				named = append(named, &scheddpb.SandboxRunForkVolumeVersion{VolumeId: v.VolumeID, VersionId: v.VersionID})
			}
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Forked{Forked: &scheddpb.SandboxRunForked{
				StorageKey: f.Snapshot.StorageKey, VmstateStorageKey: f.Snapshot.VMStateStorageKey, FcVersion: f.Snapshot.FCVersion,
				MemBytes: f.Snapshot.MemBytes, VmstateBytes: f.VMStateBytes, ForkMs: f.ForkMs, HasBacking: f.HasBacking,
				VolumeBackupId: f.VolumeBackupID, SessionEnvChecked: f.SessionEnvChecked, NamedVersions: named}}})
		},
		ForkRefused: func(_ context.Context, reason string) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_ForkRefused{ForkRefused: &scheddpb.SandboxRunForkRefused{Reason: reason}}})
		},
		Evacuate: func(_ context.Context, reason string) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Evacuate{Evacuate: &scheddpb.SandboxRunEvacuate{Reason: reason}}})
		},
		NetworkApplied: func(_ context.Context, a sched.SandboxNetworkApplied) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_NetworkApplied{NetworkApplied: &scheddpb.SandboxRunNetworkApplied{
				Revision: a.Revision, Error: a.Error}}})
		},
		Traffic: func(_ context.Context, t *vmmdpb.RunSandboxTraffic) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Traffic{Traffic: sandboxTrafficToProto(t)}})
		},
		Upload: func(_ context.Context, u *vmmdpb.RunSandboxUpload) error {
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_Upload{Upload: &scheddpb.SandboxRunUpload{
				SentBytes: u.GetSentBytes(), LimitReached: u.GetLimitReached()}}})
		},
		WebDomains: func(_ context.Context, d []sched.SandboxWebDomain) error {
			frame := &scheddpb.SandboxRunWebDomains{Domains: make([]*scheddpb.SandboxRunWebDomain, 0, len(d))}
			for _, x := range d {
				frame.Domains = append(frame.Domains, &scheddpb.SandboxRunWebDomain{Domain: x.Domain, Refused: x.Refused, AtUnixMs: x.At.UnixMilli()})
			}
			return send(&scheddpb.SandboxRunEvent{Frame: &scheddpb.SandboxRunEvent_WebDomains{WebDomains: frame}})
		},
	}
	opErr = s.sandboxRuns.RunSandbox(ctx, admission, placed, hooks, frames.control)
	if opErr != nil {
		return agentRunStatus(opErr)
	}
	return nil
}

type sandboxFrames struct {
	proceed <-chan struct{}
	// ended closes when agentd's side of the stream ends before close.
	ended   <-chan struct{}
	control <-chan sched.SandboxControl
}

// watchSandboxFrames reads agentd's frames after start: proceed lets the
// placed session boot; freeze and close go to the runner. A stream that
// ends, cleanly or not, closes the session.
func watchSandboxFrames(ctx context.Context, stream scheddpb.Schedd_RunSandboxServer) sandboxFrames {
	proceed, ended := make(chan struct{}), make(chan struct{})
	control := make(chan sched.SandboxControl, 4)
	var proceedOnce sync.Once
	go func() {
		defer close(ended)
		for {
			frame, err := stream.Recv()
			if err != nil {
				if errors.Is(err, io.EOF) {
					select {
					case control <- sched.SandboxClose:
					case <-ctx.Done():
					}
				}
				return
			}
			var req sched.SandboxControl
			switch {
			case frame.GetProceed() != nil:
				proceedOnce.Do(func() { close(proceed) })
				continue
			case frame.GetFreeze() != nil:
				req = sched.SandboxFreeze
			case frame.GetClose() != nil:
				req = sched.SandboxClose
			case frame.GetPersistGrant() != nil:
				g := frame.GetPersistGrant()
				req = sched.SandboxControl{Op: sched.SandboxOpPersistGrant, PersistGrant: &sched.SandboxPersistGrant{
					RequestID: g.GetRequestId(), SnapshotID: g.GetSnapshotId(), StorageKey: g.GetStorageKey(), MaxBytes: g.GetMaxBytes(),
					ExpiresAtUnixMs: g.GetExpiresAtUnixMs(), Refusal: g.GetRefusal(), SealRecipient: g.GetSealRecipient()}}
			case frame.GetPersistRecorded() != nil:
				r := frame.GetPersistRecorded()
				req = sched.SandboxControl{Op: sched.SandboxOpPersistRecorded, PersistRecorded: &sched.SandboxPersistRecorded{
					RequestID: r.GetRequestId(), Recorded: r.GetRecorded()}}
			case frame.GetAction() != nil:
				req = sched.SandboxControl{Op: sched.SandboxOpAction, Action: sandboxActionFromProto(frame.GetAction())}
			case frame.GetPause() != nil:
				req = sched.SandboxControl{Op: sched.SandboxOpPause, CaptureID: frame.GetPause().GetCaptureId(),
					DeltaBaseKey: frame.GetPause().GetDeltaBaseKey(), CutCalls: frame.GetPause().GetCutCalls(), DiskOnly: frame.GetPause().GetDiskOnly()}
			case frame.GetFork() != nil:
				req = sched.SandboxControl{Op: sched.SandboxOpFork, CaptureID: frame.GetFork().GetCaptureId(),
					RequireNoSessionEnv: frame.GetFork().GetRequireNoSessionEnv()}
			case frame.GetNetwork() != nil:
				n := frame.GetNetwork()
				req = sched.SandboxControl{Op: sched.SandboxOpNetwork, Network: &sched.SandboxNetworkUpdate{Revision: n.GetRevision(),
					EgressAllow: n.GetEgressAllow(), EgressDeny: n.GetEgressDeny(),
					CredentialsSealed: n.GetCredentialsSealed(), CredentialsSet: n.GetCredentialsSet(),
					UploadReport: n.GetUploadReport(), UploadLimitBytes: n.GetUploadLimitBytes()}}
			case frame.GetVolumeVersion() != nil:
				req = sched.SandboxControl{Op: sched.SandboxOpVolumeVersion}
			default:
				continue
			}
			select {
			case control <- req:
			case <-ctx.Done():
				return
			}
		}
	}()
	return sandboxFrames{proceed: proceed, ended: ended, control: control}
}

// sandboxTaskFromProto is agentd's task as schedd passes it to vmmd
// (ADR-20261116182615 §3); vmmd validates it.
func sandboxTaskFromProto(t *scheddpb.SandboxRunTask) *sched.SandboxTask {
	if t == nil {
		return nil
	}
	return &sched.SandboxTask{Kind: t.GetKind(), URL: t.GetUrl(), MaxChars: int(t.GetMaxChars()),
		Timeout: time.Duration(t.GetTimeoutMs()) * time.Millisecond, MaxOutputBytes: t.GetMaxOutputBytes()}
}

// sandboxActionFromProto is agentd's browser action as schedd relays it to
// vmmd (ADR-20261117065818 §2); vmmd validates it.
func sandboxActionFromProto(a *scheddpb.SandboxRunAction) *sched.SandboxAction {
	return &sched.SandboxAction{ID: a.GetActionId(), Kind: a.GetKind(), URL: a.GetUrl(), Ref: int(a.GetRef()), Text: a.GetText(),
		Submit: a.GetSubmit(), Key: a.GetKey(), Direction: a.GetDirection(), MaxChars: int(a.GetMaxChars()),
		Timeout: time.Duration(a.GetTimeoutMs()) * time.Millisecond, MaxOutputBytes: a.GetMaxOutputBytes(), Screenshot: a.GetScreenshot(),
		Values: a.GetValues(), WaitFor: a.GetWaitFor(), WaitMS: a.GetWaitMs(), Paths: a.GetPaths(), Tab: int(a.GetTab()),
		Desktop: desktopActionFromProto(a.GetDesktop()), MCPTool: a.GetMcpTool(), MCPArguments: a.GetMcpArguments(),
		Capture: sandboxCaptureFromProto(a.GetCapture()), Dialog: sandboxDialogFromProto(a.GetDialog()),
		StorageState: sandboxStorageStateFromProto(a.GetStorageState()), Exec: sandboxExecFromProto(a.GetExec()),
		FullPage: a.GetFullPage(), PDF: a.GetPdf(), ExtractSelector: a.GetExtractSelector(), RequestRules: a.GetRequestRules(), Button: a.GetButton(),
		Form: api.SandboxBrowserForm{Selector: a.GetSelector(), ClickCount: int(a.GetClickCount()), ToRef: int(a.GetToRef()),
			ToSelector: a.GetToSelector(), Checked: a.Checked}}
}

// sandboxStorageStateFromProto is a storage state action's workspace file
// (ADR-20261206194509 §2), nil when it carries none.
func sandboxStorageStateFromProto(s *scheddpb.SandboxRunStorageState) *api.SandboxBrowserStorageState {
	if s == nil {
		return nil
	}
	return &api.SandboxBrowserStorageState{Path: s.GetPath(), Remove: s.GetRemove()}
}

// sandboxExecFromProto is an exec session action's fields
// (ADR-20261207200000 §2), nil when the action is not one.
func sandboxExecFromProto(e *scheddpb.SandboxRunExecAction) *api.SandboxExecAction {
	if e == nil {
		return nil
	}
	return &api.SandboxExecAction{Argv: e.GetArgv(), Shell: e.GetShell(), Workdir: e.GetWorkdir(), Env: e.GetEnv(),
		TimeoutS: int(e.GetTimeoutS()), Path: e.GetPath(), Content: e.GetContent(), Mode: e.GetMode(), Depth: int(e.GetDepth())}
}

// sandboxDialogFromProto is an action's answer to a JavaScript dialog
// (ADR-20261206152828 §3), nil when it carries none.
func sandboxDialogFromProto(d *scheddpb.SandboxRunDialogAnswer) *api.SandboxBrowserDialogAnswer {
	if d == nil {
		return nil
	}
	return &api.SandboxBrowserDialogAnswer{Accept: d.GetAccept(), Text: d.GetText()}
}

// sandboxCaptureFromProto is a capture read's fields (ADR-20261206083500
// §4), nil when the action is not one.
func sandboxCaptureFromProto(c *scheddpb.SandboxRunCaptureRead) *api.SandboxBrowserCapture {
	if c == nil {
		return nil
	}
	return &api.SandboxBrowserCapture{Limit: int(c.GetLimit()), After: c.GetAfter(), URLContains: c.GetUrlContains(),
		ErrorsOnly: c.GetErrorsOnly(), Level: c.GetLevel(), Entry: c.GetEntry(), Path: c.GetPath()}
}

// desktopActionFromProto is a desktop action's fields (ADR-20261124075005
// amendment 4), or nil for a browser action.
func desktopActionFromProto(d *scheddpb.SandboxRunDesktopAction) *sched.SandboxDesktopAction {
	if d == nil {
		return nil
	}
	out := &sched.SandboxDesktopAction{X: int(d.GetX()), Y: int(d.GetY()), HasPoint: d.GetHasPoint(), ToX: int(d.GetToX()), ToY: int(d.GetToY()),
		Button: d.GetButton(), Double: d.GetDouble(), Triple: d.GetTriple(), Amount: int(d.GetAmount()), Keys: d.GetKeys(), App: d.GetApp(), AppArgs: d.GetAppArgs(),
		Target: d.GetTarget(), SettleMS: int(d.GetSettleMs()), Ref: int(d.GetRef()), ElementAction: d.GetElementAction(), Scope: d.GetScope(),
		UntilQuiet: d.GetUntilQuiet()}
	// A desktop_steps action's steps (ADR-20261124075005 amendment 23); a
	// step's own steps are dropped, as vmmd refuses them.
	for _, st := range d.GetSteps() {
		var fields *sched.SandboxDesktopAction
		if sd := st.GetDesktop(); sd != nil && len(sd.GetSteps()) == 0 {
			fields = desktopActionFromProto(sd)
		}
		out.Steps = append(out.Steps, sched.SandboxDesktopStep{Kind: st.GetKind(), Text: st.GetText(), Direction: st.GetDirection(), Desktop: fields})
	}
	return out
}

// DeleteSandboxVolume removes a persistent session's workspace volume from
// one node for agentd (ADR-20261122132055 §4).
func (s *Server) DeleteSandboxVolume(ctx context.Context, req *scheddpb.DeleteSandboxVolumeRequest) (*scheddpb.DeleteSandboxVolumeResponse, error) {
	if s.sandboxRuns == nil {
		return nil, status.Error(codes.Unimplemented, "schedd sandbox sessions are not enabled")
	}
	if req.GetNodeId() == "" || uuid.Validate(req.GetAccountId()) != nil || uuid.Validate(req.GetSandboxId()) != nil {
		return nil, status.Error(codes.InvalidArgument, "node_id, and account_id and sandbox_id as UUIDs, are required")
	}
	deleted, err := s.sandboxRuns.DeleteSandboxVolume(ctx, req.GetNodeId(), req.GetAccountId(), req.GetSandboxId())
	if err != nil {
		return nil, agentRunStatus(err)
	}
	return &scheddpb.DeleteSandboxVolumeResponse{Deleted: deleted}, nil
}

// PlaceSandboxVolumeWrite picks the nodes a volume write may ask, for agentd.
func (s *Server) PlaceSandboxVolumeWrite(ctx context.Context, req *scheddpb.PlaceSandboxVolumeWriteRequest) (*scheddpb.PlaceSandboxVolumeWriteResponse, error) {
	if s.sandboxRuns == nil {
		return nil, status.Error(codes.Unimplemented, "schedd sandbox sessions are not enabled")
	}
	nodes, err := s.sandboxRuns.PlaceSandboxVolumeWrite(ctx, req.GetPreferredNodeId())
	if errors.Is(err, sched.ErrNoVolumeWriteNode) {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	if err != nil {
		return nil, agentRunStatus(err)
	}
	return &scheddpb.PlaceSandboxVolumeWriteResponse{NodeIds: nodes}, nil
}

// WriteSandboxVolumeFiles has a node store a version of a named volume with
// uploaded files written into it, for agentd.
func (s *Server) WriteSandboxVolumeFiles(ctx context.Context, req *scheddpb.WriteSandboxVolumeFilesRequest) (*scheddpb.WriteSandboxVolumeFilesResponse, error) {
	if s.sandboxRuns == nil {
		return nil, status.Error(codes.Unimplemented, "schedd sandbox sessions are not enabled")
	}
	if uuid.Validate(req.GetAccountId()) != nil || uuid.Validate(req.GetVolumeId()) != nil || uuid.Validate(req.GetVersionId()) != nil {
		return nil, status.Error(codes.InvalidArgument, "account_id, volume_id and version_id must be UUIDs")
	}
	w := &vmmdpb.WriteSandboxVolumeFilesRequest{AccountId: req.GetAccountId(), VolumeId: req.GetVolumeId(), BaseVersionId: req.GetBaseVersionId(),
		VersionId: req.GetVersionId(), SizeGb: req.GetSizeGb()}
	for _, f := range req.GetFiles() {
		w.Files = append(w.Files, &vmmdpb.SandboxVolumeFile{UploadId: f.GetUploadId(), Path: f.GetPath(), Mode: f.GetMode(),
			SizeBytes: f.GetSizeBytes(), Sha256: f.GetSha256(), Operation: f.GetOperation(), ToPath: f.GetToPath(), Recursive: f.GetRecursive()})
	}
	node, resp, err := s.sandboxRuns.WriteSandboxVolumeFiles(ctx, sched.SandboxVolumeWrite{PreferredNodeID: req.GetPreferredNodeId(), NodeIDs: req.GetNodeIds(), Request: w})
	if errors.Is(err, sched.ErrNoVolumeWriteNode) {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	if err != nil {
		return nil, agentRunStatus(err)
	}
	out := &scheddpb.WriteSandboxVolumeFilesResponse{NodeId: node, Stored: resp.GetStored(), SizeBytes: resp.GetSizeBytes(),
		DataChunks: resp.GetDataChunks(), UploadedBytes: resp.GetUploadedBytes()}
	for _, f := range resp.GetFailures() {
		out.Failures = append(out.Failures, &scheddpb.SandboxVolumeFileFailure{UploadId: f.GetUploadId(), Message: f.GetMessage()})
	}
	return out, nil
}

func browserRecordingFromProto(r *scheddpb.SandboxBrowserRecording) *sched.SandboxBrowserRecording {
	if r == nil {
		return nil
	}
	return &sched.SandboxBrowserRecording{MaxBytes: r.GetMaxBytes(), FirstSegment: int(r.GetFirstSegment()), OffsetMS: r.GetOffsetMs()}
}

func persistRequestToProto(r sched.SandboxPersistRequest) *scheddpb.SandboxRunPersistRequested {
	out := &scheddpb.SandboxRunPersistRequested{RequestId: r.RequestID, Kind: r.Kind}
	if g := r.Segment; g != nil {
		out.Segment = &scheddpb.SandboxRecordingSegment{N: int32(g.N), StartMs: g.StartMS, EndMs: g.EndMS, Frames: int32(g.Frames),
			Bytes: g.Bytes, Truncated: g.Truncated}
	}
	return out
}

// sandboxLocaleFromProto is a browser session's locale settings
// (ADR-20261204171327 §3).
func sandboxLocaleFromProto(l *scheddpb.SandboxLocale) api.SandboxLocaleSettings {
	if l == nil {
		return api.SandboxLocaleSettings{}
	}
	out := api.SandboxLocaleSettings{Locale: l.GetLocale(), Timezone: l.GetTimezone()}
	if l.GetHasGeo() {
		out.Geo = &api.SandboxGeolocation{Latitude: l.GetLatitude(), Longitude: l.GetLongitude(), Accuracy: int(l.GetAccuracyM())}
	}
	return out
}

// sandboxDeviceFromProto is a browser session's device
// (ADR-20261205144118 §3).
func sandboxDeviceFromProto(d *scheddpb.SandboxDevice) api.SandboxDeviceSettings {
	if d == nil {
		return api.SandboxDeviceSettings{}
	}
	out := api.SandboxDeviceSettings{UserAgent: d.GetUserAgent()}
	if d.GetHasViewport() {
		out.Viewport = &api.SandboxViewport{Width: int(d.GetWidth()), Height: int(d.GetHeight()), Scale: d.GetScale(), Mobile: d.GetMobile()}
	}
	return out
}

func browserProfileFromProto(p *scheddpb.SandboxBrowserProfile) *sched.SandboxBrowserProfile {
	if p == nil {
		return nil
	}
	return &sched.SandboxBrowserProfile{ProfileID: p.GetProfileId(), Mode: p.GetMode(), StorageKey: p.GetStorageKey(),
		SealedKey: p.GetSealedKey(), MaxBytes: p.GetMaxBytes(), Kind: p.GetKind(), OwnerID: p.GetOwnerId()}
}

// namedVolumesFromProto reads a session's named volumes
// (ADR-20261209094558 §2.4).
func namedVolumesFromProto(vols []*scheddpb.SandboxRunNamedVolume) []sched.SandboxNamedVolume {
	if len(vols) == 0 {
		return nil
	}
	out := make([]sched.SandboxNamedVolume, 0, len(vols))
	for _, v := range vols {
		out = append(out, sched.SandboxNamedVolume{VolumeID: v.GetVolumeId(), ReadOnly: v.GetMode() == "ro", VersionID: v.GetVersionId(),
			MountPath: v.GetMountPath(), SizeGB: int(v.GetSizeGb()), LatestVersionID: v.GetLatestVersionId()})
	}
	return out
}

// sandboxTrafficToProto is vmmd's traffic frame as agentd reads it.
func sandboxTrafficToProto(t *vmmdpb.RunSandboxTraffic) *scheddpb.SandboxRunTraffic {
	out := &scheddpb.SandboxRunTraffic{RefusalsDropped: t.GetRefusalsDropped()}
	for _, g := range t.GetGroups() {
		out.Groups = append(out.Groups, &scheddpb.SandboxRunTrafficGroup{MinuteUnix: g.GetMinuteUnix(), Host: g.GetHost(), Port: g.GetPort(),
			Protocol: g.GetProtocol(), Result: g.GetResult(), Connections: g.GetConnections(), BytesUp: g.GetBytesUp(), BytesDown: g.GetBytesDown(), Addresses: g.GetAddresses()})
	}
	for _, r := range t.GetRefusals() {
		out.Refusals = append(out.Refusals, &scheddpb.SandboxRunTrafficRefusal{AtUnixMs: r.GetAtUnixMs(), Host: r.GetHost(), Port: r.GetPort(),
			Protocol: r.GetProtocol(), Reason: r.GetReason()})
	}
	return out
}
